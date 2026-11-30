// Package agent runs the bounded tool loop shared by every agent node.
//
// The loop calls one llm.Client, executes tools, and accepts the final result
// only through the submit_result tool. Builtin tools are read-only and limited
// to sandbox roots; no repository code is ever executed.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/LeXwDeX/tribunal/internal/llm"
)

const (
	// SubmitToolName is the tool every run must call to finish.
	SubmitToolName = "submit_result"
	// DefaultMaxTurns is zero: a run has no request-count limit by default.
	// It still ends at submit_result, repeated submit-only refusals, the
	// context window, the caller's token budget or the context deadline.
	DefaultMaxTurns = 0
	// DefaultMaxToolOutput bounds one tool result in characters.
	DefaultMaxToolOutput = 50000
	// maxSubmitRetries is the number of attempts after the first invalid
	// submit_result that still receive feedback from the model.
	maxSubmitRetries = 2
	// finalTurnReserve is how many of the slowest observed turns must still
	// fit before the context deadline; below that the loop asks for
	// submit_result on every request.
	finalTurnReserve = 2
	// budgetReserveTurns is how many of the largest observed turns must
	// still fit in the token budget. It covers the prompted submit turn, the
	// resubmits after rejected tool calls (#269) and the growth of the input.
	budgetReserveTurns = 4
	// maxInvalidRecoveries is how many prompted submit turns with corrupted
	// tool calls are answered with feedback before the run fails closed.
	maxInvalidRecoveries = 2
	// maxOrdinaryInvalidRecoveries is the same bound for ordinary exploration
	// turns (#605). It is a separate budget, so recovering from corrupted
	// exploration calls never takes away the retries of the submit turn.
	maxOrdinaryInvalidRecoveries = 2
	// maxGraceTurns is how many extra submit-only turns an explicit positive
	// max_turns grants after a turn ends without an accepted submit_result.
	maxGraceTurns = 2
	// maxSubmitOnlyRejections is how many consecutive submit-only turns may
	// be refused for calling other tools before a run without max_turns stops
	// with ErrNoSubmit. Each refusal appends a message that error compaction
	// keeps, so an unbounded tail would keep growing the context until the
	// provider's hard limit (#525).
	maxSubmitOnlyRejections = 2
	// finalTurnFloorDivisor sets the minimum reserve to this fraction of the
	// time left when the run started.
	finalTurnFloorDivisor = 8
	// compactThresholdPercent is the share of the context window at which
	// older tool outputs are compacted.
	compactThresholdPercent = 85
	// compactKeepToolTurns is how many of the latest tool turns keep their
	// full output during compaction.
	compactKeepToolTurns = 3
	// minToolOutputChars keeps the untrusted-data wrapper and its truncation
	// marker inside a tiny configured output limit.
	minToolOutputChars = 256
)

// Tool is one tool exposed to the model. Call input is untrusted model
// output; implementations must validate it. Run wraps non-submit results in
// an untrusted-data envelope, so direct callers of Call must do the same.
type Tool interface {
	Def() llm.ToolDef
	Call(ctx context.Context, input json.RawMessage) (Result, error)
}

// Result is the output of one tool call. Content is untrusted data: Run
// wraps successful output and replaces error output with safe feedback.
type Result struct {
	Content   string
	IsError   bool
	Truncated bool
	// EvidenceID names the reads this result delivered. The loop drops the
	// evidence when context compaction removes the result before the model
	// sees it.
	EvidenceID string
}

// SubmitSpec describes the structured final result.
//
// Decode must reject unknown fields and perform business validation when the
// node requires it. Feedback never includes the decoder's error text.
type SubmitSpec struct {
	Schema json.RawMessage
	Decode func(raw json.RawMessage) (any, error)
}

// RunSpec configures one agent run.
//
// MaxTokens is forwarded to llm.Request.MaxTokens when positive.
type RunSpec struct {
	Client llm.Client
	System []llm.Block
	Prompt string
	Tools  []Tool
	Submit SubmitSpec
	// MaxTurns bounds model requests when positive. Zero or negative means
	// no request-count limit.
	MaxTurns      int
	MaxToolOutput int
	MaxTokens     int
	Temperature   *float64
	Reasoning     *llm.ReasoningOpts
	// Outbound wraps each model and tool call in the execution's policy lease.
	// Nil is for callers without project-bound repository material.
	Outbound func(context.Context, func(context.Context) error) error
	// OnAttempt runs before every attempt, including transport retries. A
	// caller can discard per-conversation evidence that the new attempt will
	// not see.
	OnAttempt func()
	// OnEvidenceDropped receives evidence IDs whose tool results were replaced
	// by context compaction before the next request. Those reads must not
	// count as reviewed.
	OnEvidenceDropped func([]string)
	// BeforeTurn runs before every model request with the usage already
	// consumed by this run. A non-nil error stops the loop without another
	// Generate call.
	BeforeTurn func(context.Context, llm.Usage) error
	// BudgetRemaining reports the tokens left in the caller's budget after
	// the usage this run has consumed, and whether a budget applies.
	BudgetRemaining func(context.Context, llm.Usage) (int64, bool)
	// TurnEstimate seeds the slowest-turn estimate, for example with the
	// LongestTurn of a failed earlier attempt, so a retry near the deadline
	// asks for submit_result from its first request.
	TurnEstimate time.Duration
	// Now is the clock used to measure turns against the context deadline.
	// It must share the deadline's time source; nil uses time.Now.
	Now func() time.Time
}

// RunResult is the accepted output and the conversation that produced it.
// Transcript excludes System and stores the messages as last sent: provider
// messages are unchanged except tool outputs replaced by context compaction.
type RunResult struct {
	Output     any
	Usage      llm.Usage
	Turns      int
	Transcript []llm.Message
	// LongestTurn is the slowest completed turn, including TurnEstimate.
	LongestTurn time.Duration
	// Partial reports that the run stopped before an accepted submit_result.
	// Usage, Turns and Transcript still carry everything collected so far.
	Partial bool
}

var (
	// ErrNoSubmit reports a run that ended without a valid submit_result.
	ErrNoSubmit = errors.New("agent finished without submit_result")
	// ErrInvalidSubmit reports submit_result validation failures that
	// exhausted the retry budget (or the remaining turns).
	ErrInvalidSubmit = errors.New("agent submit_result failed validation")
	// ErrUnsafeResponse marks a model response that must not execute tools or
	// become a deterministic success fallback.
	ErrUnsafeResponse = unsafeResponseError{}
)

type unsafeResponseError struct{}

func (unsafeResponseError) Error() string     { return "agent rejected unsafe model response" }
func (unsafeResponseError) ErrorCode() string { return "unsafe_model_response" }

// maxRetryFeedbackRunes bounds the retry hint a tool error may carry.
const maxRetryFeedbackRunes = 400

// retryFeedback returns the fixed retry hint carried by err, or "" when err
// carries none. The hint reaches the model, so a method that panics, or text
// that is empty, oversized, multi-line or not valid UTF-8, is dropped and the
// caller keeps the generic feedback.
func retryFeedback(err error) (message string) {
	defer func() {
		if recover() != nil {
			message = ""
		}
	}()
	var feedback interface{ AgentRetryFeedback() string }
	if !errors.As(err, &feedback) {
		return ""
	}
	message = feedback.AgentRetryFeedback()
	if message == "" || !utf8.ValidString(message) || utf8.RuneCountInString(message) > maxRetryFeedbackRunes ||
		strings.ContainsFunc(message, unicode.IsControl) {
		return ""
	}
	return message
}

// validationFeedback accepts only fixed categories and known contract fields.
// Both the error and its optional feedback method may be untrusted.
func validationFeedback(err error) (message string) {
	message = "check the schema and review rules"
	defer func() {
		if recover() != nil {
			message = "check the schema and review rules"
		}
	}()
	var feedback interface{ AgentValidationFeedback() (string, string) }
	var field, category string
	if errors.As(err, &feedback) {
		field, category = feedback.AgentValidationFeedback()
	} else {
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			return message
		}
		field, category = jsonTypeField(typeErr.Field, typeErr.Type), "type"
	}
	switch category {
	case "required":
		message = "required; provide the field in the correct form"
	case "range":
		message = "outside the allowed range or length; check the schema"
	case "type":
		message = "incorrect JSON type; check the schema"
	case "null":
		message = "must not be null; provide the expected value"
	case "format":
		message = "invalid format; check the schema"
	case "value":
		message = "invalid value; check the schema and review rules"
	case "not_authorized":
		message = "not authorized by the review policy; use an allowed value"
	case "duplicate":
		message = "duplicate value; remove the duplicate"
	case "reference":
		message = "does not match an allowed reference"
	case "conflict":
		message = "inconsistent with other fields or review rules"
	case "verdict":
		message = "PASS is not allowed while severe findings are published"
	case "decision":
		message = "a judge group requires an explicit decision"
	case "root":
		message = "unknown root; choose one of the listed roots"
	case "unsafe_path":
		message = "path is outside the sandbox or is not allowed; choose a safe relative path"
	case "ignored":
		message = "path is excluded by repository policy; choose an allowed path"
	case "unavailable":
		message = "path is not accessible; choose an accessible path"
	case "line_range":
		message = "line range must satisfy 1 <= start_line <= end_line"
	case "line_limit":
		message = fmt.Sprintf("line range must cover at most %d lines", maxGitBlameLines)
	}
	if field = safeFeedbackField(field); field != "" {
		message = field + ": " + message
	}
	return message
}

func jsonTypeField(field string, typ reflect.Type) string {
	if len(field) > 128 {
		return ""
	}
	parts := strings.Split(field, ".")
	var out []string
	for _, part := range parts {
		if len(out) > 0 && len(part) > 0 && strings.Trim(part, "0123456789") == "" {
			out[len(out)-1] += "[" + part + "]"
		} else {
			if len(out) > 0 && jsonArrayField(out[len(out)-1], len(out) == 1) {
				out[len(out)-1] += "[0]"
			}
			out = append(out, part)
		}
	}
	if last := len(out) - 1; last >= 0 && jsonArrayField(out[last], last == 0) && typ != nil &&
		typ.Kind() != reflect.Slice && typ.Kind() != reflect.Array && (out[last] != "evidence" || typ.Kind() == reflect.Struct) {
		out[last] += "[0]"
	}
	return strings.Join(out, ".")
}

// The review contracts define these arrays; error fields alone omit their indices on some Go versions.
func jsonArrayField(name string, root bool) bool {
	switch name {
	case "risk_reasons", "packages", "blocks", "files", "challenge_only", "findings", "evidence_gaps", "unverifiable_gaps", "accepted", "rebutted",
		"assumptions", "decisions", "new_findings", "extend_requests", "modules", "conventions", "build_and_test", "risk_hotspots", "review_focus":
		return true
	case "evidence":
		return root
	default:
		return false
	}
}

// safeFeedbackField allows only code-owned names and removes untrusted indices.
func safeFeedbackField(field string) string {
	if len(field) == 0 || len(field) > 128 {
		return ""
	}
	parts := strings.Split(field, ".")
	if len(parts) > 4 {
		return ""
	}
	for i, part := range parts {
		name := part
		indexed := false
		if bracket := strings.IndexByte(part, '['); bracket >= 0 {
			name = part[:bracket]
			index := part[bracket+1:]
			if len(index) < 2 || len(index) > 4 || index[len(index)-1] != ']' {
				return ""
			}
			index = index[:len(index)-1]
			if len(index) > 1 && index[0] == '0' {
				return ""
			}
			for _, digit := range index {
				if digit < '0' || digit > '9' {
					return ""
				}
			}
			indexed = true
		}
		switch name {
		case "risk", "risk_reasons", "packages", "id", "blocks", "files", "focus", "provider", "run_reasoner", "challenge_only",
			"summary", "findings", "verdict", "evidence_status", "evidence_gaps", "unverifiable_gaps", "accepted", "rebutted", "node", "index", "reason",
			"result_type", "severity", "dimension", "finding", "where", "why", "assumptions", "confidence", "path", "line", "side",
			"category", "title", "body", "suggestion", "evidence", "start_line", "end_line", "root", "note", "status", "suggested_severity",
			"decisions", "finding_id", "action", "new_findings", "extend_requests", "kind", "new_finding_index", "overview", "architecture",
			"modules", "purpose", "conventions", "build_and_test", "risk_hotspots", "review_focus", "pattern", "glob", "max_results", "max":
		default:
			return ""
		}
		parts[i] = name
		if indexed {
			parts[i] += "[]"
		}
	}
	return strings.Join(parts, ".")
}
