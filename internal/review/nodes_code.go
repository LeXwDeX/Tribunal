package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/LeXwDeX/tribunal/pkg/dag"
)

// maxOutOfScopeSevereSignals bounds the evidence gaps recorded for severe
// findings dropped by an incremental scope filter.
const maxOutOfScopeSevereSignals = 12

// GatherOut is the code node output for gather.
type GatherOut struct {
	Groups      []Group            `json:"groups"`
	Dropped     []Finding          `json:"dropped,omitempty"`
	ToChallenge []ChallengeTarget  `json:"to_challenge"`
	Warnings    []string           `json:"warnings,omitempty"`
	Unresolved  []UnresolvedSignal `json:"unresolved,omitempty"`
}

// Validate checks the gather contract invariants used by the expander.
func (g GatherOut) Validate() error {
	if g.Groups == nil {
		return invalid("groups", "is required")
	}
	if g.ToChallenge == nil {
		return invalid("to_challenge", "is required")
	}
	if err := validateUnresolved(g.Unresolved); err != nil {
		return wrapField("unresolved", err)
	}
	byID := make(map[string]Group, len(g.Groups))
	for i, group := range g.Groups {
		if err := validateGroup(group); err != nil {
			return wrapField(fmt.Sprintf("groups[%d]", i), err)
		}
		if _, ok := byID[group.ID]; ok {
			return invalid(fmt.Sprintf("groups[%d].id", i), "duplicate group id")
		}
		byID[group.ID] = group
	}
	seenSeq := make(map[int]struct{}, len(g.ToChallenge))
	for i, target := range g.ToChallenge {
		if _, ok := byID[target.GroupID]; !ok {
			return invalid(fmt.Sprintf("to_challenge[%d].group_id", i), "does not map to a group")
		}
		if target.Sequence <= 0 {
			return invalid(fmt.Sprintf("to_challenge[%d].sequence", i), "must be positive")
		}
		if _, ok := seenSeq[target.Sequence]; ok {
			return invalid(fmt.Sprintf("to_challenge[%d].sequence", i), "duplicate sequence")
		}
		seenSeq[target.Sequence] = struct{}{}
		if strings.TrimSpace(target.Provider) == "" {
			return invalid(fmt.Sprintf("to_challenge[%d].provider", i), "must not be empty")
		}
	}
	return nil
}

// AdjudicateOut is the code node output for adjudicate.
type AdjudicateOut struct {
	Groups     []Group            `json:"groups"`
	Warnings   []string           `json:"warnings,omitempty"`
	Unresolved []UnresolvedSignal `json:"unresolved,omitempty"`
}

// Validate checks the adjudicate contract invariants.
func (a AdjudicateOut) Validate() error {
	if a.Groups == nil {
		return invalid("groups", "is required")
	}
	if err := validateUnresolved(a.Unresolved); err != nil {
		return wrapField("unresolved", err)
	}
	seen := make(map[string]struct{}, len(a.Groups))
	for i, group := range a.Groups {
		if err := validateGroup(group); err != nil {
			return wrapField(fmt.Sprintf("groups[%d]", i), err)
		}
		if _, ok := seen[group.ID]; ok {
			return invalid(fmt.Sprintf("groups[%d].id", i), "duplicate group id")
		}
		seen[group.ID] = struct{}{}
		if group.Decision == nil {
			return invalid(fmt.Sprintf("groups[%d].decision", i), "rule decision is required")
		}
	}
	return nil
}

// VerifyResult is one verify node output envelope.
type VerifyResult struct {
	GroupID   string    `json:"group_id"`
	Provider  string    `json:"provider"`
	Model     string    `json:"model,omitempty"`
	SameModel bool      `json:"same_model,omitempty"`
	Result    VerifyOut `json:"result"`
	ToolGaps  []string  `json:"tool_gaps,omitempty"`
}

// Validate checks the verify envelope and the embedded contract.
func (v VerifyResult) Validate() error {
	if strings.TrimSpace(v.GroupID) == "" {
		return invalid("group_id", "must not be empty")
	}
	if strings.TrimSpace(v.Provider) == "" {
		return invalid("provider", "must not be empty")
	}
	return v.Result.Validate()
}

// ReviewScope is the structured coverage statement of one review. Full means
// every changed file was in scope; otherwise Files lists the incremental
// files. FileCount is the total incremental file count; Files is capped so a
// very large push cannot bloat the snapshot. Unlocated counts published
// findings without a path. Renderers own the wording; this type is the stable
// source for summaries and status notes.
type ReviewScope struct {
	Full      bool     `json:"full"`
	Reason    string   `json:"reason,omitempty"`
	Head      string   `json:"head,omitempty"`
	LastHead  string   `json:"last_head,omitempty"`
	Files     []string `json:"files,omitempty"`
	FileCount int      `json:"file_count,omitempty"`
	Unlocated int      `json:"unlocated,omitempty"`
}

// maxScopeFiles bounds the persisted incremental file list.
const maxScopeFiles = 200

// Validate checks the code-owned scope fields.
func (s ReviewScope) Validate() error {
	if s.Head != "" && !validObjectID(s.Head) {
		return invalid("head", "must be a 40 or 64 character object ID")
	}
	if s.LastHead != "" && !validObjectID(s.LastHead) {
		return invalid("last_head", "must be a 40 or 64 character object ID")
	}
	if err := checkOneLine("reason", s.Reason, 256, false); err != nil {
		return err
	}
	if len(s.Files) > maxScopeFiles {
		return invalid("files", "must contain at most %d entries", maxScopeFiles)
	}
	if s.FileCount != 0 && s.FileCount < len(s.Files) {
		return invalid("file_count", "must cover the listed files")
	}
	seen := make(map[string]struct{}, len(s.Files))
	for i, file := range s.Files {
		if err := checkRepoPath(fmt.Sprintf("files[%d]", i), file, true); err != nil {
			return err
		}
		if _, ok := seen[file]; ok {
			return invalid(fmt.Sprintf("files[%d]", i), "duplicate file")
		}
		seen[file] = struct{}{}
	}
	if s.Unlocated < 0 || s.Unlocated > MaxFindings {
		return invalid("unlocated", "must be between 0 and %d", MaxFindings)
	}
	if !s.Full && len(s.Files) == 0 {
		return invalid("files", "is required for an incremental scope")
	}
	return nil
}

// reviewScopeFor builds the structured coverage statement from the dossier.
// A nil dossier (onboarding or synthetic workflows) has no review scope.
func reviewScopeFor(d *Dossier, groups []Group) *ReviewScope {
	if d == nil {
		return nil
	}
	scope := &ReviewScope{
		Full:      true,
		Head:      d.DiffVersion.HeadSHA,
		Unlocated: unlocatedPublished(groups),
	}
	if d.Incremental != nil {
		scope.LastHead = d.Incremental.LastHead
		scope.Reason = d.Incremental.Reason
		if d.Incremental.Head != "" {
			scope.Head = d.Incremental.Head
		}
		if !d.Incremental.Full && len(d.Incremental.Files) > 0 {
			scope.Full = false
			scope.FileCount = len(d.Incremental.Files)
			files := d.Incremental.Files
			if len(files) > maxScopeFiles {
				files = files[:maxScopeFiles]
			}
			scope.Files = append([]string(nil), files...)
		}
	}
	return scope
}

// unlocatedPublished counts findings that were published without a path.
func unlocatedPublished(groups []Group) int {
	count := 0
	for _, group := range groups {
		if group.Published() && strings.TrimSpace(group.Path) == "" {
			count++
		}
	}
	return count
}

// SynthesisResult is the synthesize node output. Output preserves the model
// contract; Groups is the code-owned final state used by rendering/publishing.
type SynthesisResult struct {
	Verdict    string             `json:"verdict"`
	Summary    string             `json:"summary"`
	Groups     []Group            `json:"groups"`
	Warnings   []string           `json:"warnings,omitempty"`
	Unresolved []UnresolvedSignal `json:"unresolved,omitempty"`
	Output     SynthesizeOut      `json:"output"`
	Fallback   bool               `json:"fallback,omitempty"`
	// Scope records the structured review coverage. Older snapshots have none.
	Scope *ReviewScope `json:"scope,omitempty"`
	// RuleSummary marks Summary as the deterministic rule-mode text.
	RuleSummary bool `json:"rule_summary,omitempty"`
}

// Validate checks the final synthesis envelope.
func (s SynthesisResult) Validate() error {
	switch s.Verdict {
	case VerdictPass, VerdictBlocking, VerdictIncomplete:
	default:
		return invalid("verdict", "must be PASS, BLOCKING, or INCOMPLETE")
	}
	if err := checkText("summary", s.Summary, MaxSummaryRunes, true); err != nil {
		return err
	}
	if s.Groups == nil {
		return invalid("groups", "is required")
	}
	for i, group := range s.Groups {
		if err := validateGroup(group); err != nil {
			return wrapField(fmt.Sprintf("groups[%d]", i), err)
		}
	}
	if err := validateUnresolved(s.Unresolved); err != nil {
		return wrapField("unresolved", err)
	}
	if s.Scope != nil {
		if err := s.Scope.Validate(); err != nil {
			return wrapField("scope", err)
		}
	}
	if s.Verdict == VerdictIncomplete {
		if len(s.Unresolved) == 0 {
			return invalid("unresolved", "is required when verdict is INCOMPLETE")
		}
	} else if len(s.Unresolved) != 0 {
		return invalid("unresolved", "must be empty unless verdict is INCOMPLETE")
	}
	if err := s.Output.Validate(); err != nil {
		return wrapField("output", err)
	}
	if s.Output.Verdict != s.Verdict && s.Verdict != VerdictIncomplete {
		return invalid("verdict", "must match output.verdict")
	}
	return nil
}

func validateGroup(group Group) error {
	if strings.TrimSpace(group.ID) == "" {
		return invalid("id", "must not be empty")
	}
	if !group.Severity.Valid() {
		return invalid("severity", "must be P0, P1, P2, or info")
	}
	if err := checkRepoPath("path", group.Path, false); err != nil {
		return err
	}
	if group.Line < 0 {
		return invalid("line", "must be zero or positive")
	}
	if err := checkText("title", group.Title, MaxTitleRunes, true); err != nil {
		return err
	}
	if err := checkText("body", group.Body, MaxBodyRunes, true); err != nil {
		return err
	}
	if group.Side != "" && group.Side != SideNew && group.Side != SideOld {
		return invalid("side", "must be new or old")
	}
	if group.Challenge != nil {
		switch group.Challenge.Status {
		case ChallengePending, ChallengeConfirmed, ChallengeRefuted, ChallengeUncertain, ChallengeFailed, ChallengeSkipped:
		default:
			return invalid("challenge.status", "unknown challenge status")
		}
	}
	if group.Decision != nil && group.Decision.Action == "" {
		return invalid("decision.action", "must not be empty")
	}
	return nil
}

func decodeStrictJSON[T any](raw []byte, validate func(*T) error) (T, error) {
	var zero T
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return zero, errors.New("review: contract must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var out T
	if err := dec.Decode(&out); err != nil {
		return zero, fmt.Errorf("review: decode contract: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return zero, errors.New("review: trailing JSON value")
		}
		return zero, fmt.Errorf("review: decode trailing JSON: %w", err)
	}
	if validate != nil {
		if err := validate(&out); err != nil {
			return zero, err
		}
	}
	return out, nil
}

func decodeGatherOut(raw []byte) (GatherOut, error) {
	out, err := decodeStrictJSON(raw, func(out *GatherOut) error { return out.Validate() })
	if err != nil {
		return GatherOut{}, err
	}
	if out.Groups == nil {
		out.Groups = []Group{}
	}
	if out.ToChallenge == nil {
		out.ToChallenge = []ChallengeTarget{}
	}
	return out, nil
}

func decodeAdjudicateOut(raw []byte) (AdjudicateOut, error) {
	out, err := decodeStrictJSON(raw, func(out *AdjudicateOut) error { return out.Validate() })
	if err != nil {
		return AdjudicateOut{}, err
	}
	if out.Groups == nil {
		out.Groups = []Group{}
	}
	return out, nil
}

func decodeSynthesisResult(raw []byte) (SynthesisResult, error) {
	return decodeStrictJSON(raw, func(out *SynthesisResult) error { return out.Validate() })
}

func decodeVerifyResult(raw []byte) (VerifyResult, error) {
	return decodeStrictJSON(raw, func(out *VerifyResult) error { return out.Validate() })
}

func decodeAdjudicateNodeOutput(wf dag.WorkflowView, nodeID string) (AdjudicateOut, error) {
	node, ok := wf.Nodes[nodeID]
	if !ok {
		return AdjudicateOut{}, fmt.Errorf("review: node %q is missing", nodeID)
	}
	if node.Status != dag.NodeCompleted {
		return AdjudicateOut{}, fmt.Errorf("review: node %q is %s", nodeID, node.Status)
	}
	return decodeAdjudicateOut(node.Output)
}

// marshalNodeOutput validates JSON and converts it into a dag result.
func marshalNodeOutput(value any, usage dag.Usage) (dag.NodeOutput, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return dag.NodeOutput{}, fmt.Errorf("review: marshal node output: %w", err)
	}
	return dag.NodeOutput{Data: raw, Usage: usage}, nil
}

func (e *Executor) snapshot(ctx context.Context, workflowID string) (dag.WorkflowView, error) {
	if e.deps.Snapshot == nil {
		return dag.WorkflowView{}, errors.New("review: workflow snapshot is not configured")
	}
	return e.deps.Snapshot(ctx, workflowID)
}

// providerIdentities resolves endpoint+model identity for every provider the
// gather can vote on or choose as a challenger. A client lookup failure keeps
// the provider in the map with an empty identity, which makes voting and
// cross-model selection conservative instead of inventing independence.
func (e *Executor) providerIdentities(proposals []Proposal, params gatherParams) map[string]string {
	if e == nil || e.deps.Clients == nil {
		return nil
	}
	names := make(map[string]struct{})
	for _, proposal := range proposals {
		if proposal.Provider != "" {
			names[proposal.Provider] = struct{}{}
		}
	}
	for _, name := range params.AllowedProviders {
		if name != "" {
			names[name] = struct{}{}
		}
	}
	if params.FallbackProvider != "" {
		names[params.FallbackProvider] = struct{}{}
	}
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]string, len(names))
	for name := range names {
		client, err := e.deps.Clients.Client(name)
		if err != nil {
			out[name] = ""
			continue
		}
		out[name] = client.Info().ModelIdentity()
	}
	return out
}

// executeGather collects completed proposals, applies gate rebuttals, and
// deduplicates findings. It never calls an LLM.
func (e *Executor) executeGather(ctx context.Context, in dag.NodeInput) (dag.NodeOutput, error) {
	params, err := decodeParams[gatherParams](in.Node.Params)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	wf, err := e.snapshot(ctx, in.WorkflowID)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	proposals, dropped, signals, warnings, err := e.collectProposals(wf)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	coverageSignals, coverageWarnings := e.coverageUnresolved(wf)
	signals = append(signals, coverageSignals...)
	warnings = mergeWarnings(warnings, coverageWarnings)
	scope := scopeWithUnlocated(e.incrementalFiles())
	dossier := e.deps.Dossier
	if scope != nil {
		filtered := make([]Proposal, 0, len(proposals))
		allowed := make(map[Ref]struct{})
		removed := false
		var outOfScope []UnresolvedSignal
		var severeDropped outOfScopeSevere
		// Keep each original slice so gate refs and finding IDs retain their indices.
		for _, proposal := range proposals {
			matched := false
			for i, finding := range proposal.Findings {
				if findingInScope(finding.Path, Side(finding.Side), scope, dossier) {
					matched = true
					allowed[Ref{Node: proposal.Node, Index: i}] = struct{}{}
				} else {
					removed = true
					// A severe finding in a file this incremental review did not
					// recheck must not vanish. Record it as an evidence gap so the
					// verdict cannot claim the narrow scope is clean.
					if finding.Severity == SeverityP0 || finding.Severity == SeverityP1 {
						// The signal says that something was dropped; the warnings
						// say what, so a reader can judge it (#682).
						severeDropped.add(finding)
						if len(outOfScope) < maxOutOfScopeSevereSignals {
							outOfScope = append(outOfScope, UnresolvedSignal{
								Node: proposal.Node, Kind: UnresolvedEvidence,
								Message: fmt.Sprintf("incremental review ignored a %s finding outside the reviewed file set: %s",
									finding.Severity, oneLine(finding.Path, 200)),
							})
						}
					}
				}
			}
			if !matched {
				continue
			}
			filtered = append(filtered, proposal)
		}
		if removed {
			warnings = appendUnique(warnings, "incremental review: findings outside the incremental file set were ignored")
		}
		signals = append(signals, outOfScope...)
		warnings = mergeWarnings(warnings, severeDropped.warnings())
		proposals = filtered
		filteredDropped := dropped[:0]
		for _, drop := range dropped {
			if _, ok := allowed[drop.Ref]; ok {
				filteredDropped = append(filteredDropped, drop)
			}
		}
		dropped = filteredDropped
	}
	// After incremental filtering: a FAIL validation needs a P0/P1/P2 finding
	// that is still in scope; a P2-only explanation is disclosed as a warning.
	failSignals, failWarnings := validateFailSignals(wf, proposals, scope, dossier)
	signals = append(signals, failSignals...)
	warnings = mergeWarnings(warnings, failWarnings)
	budgetExhausted := false
	if max := wf.Spec.Budget.MaxTokens; max > 0 {
		used := wf.Usage.TotalTokens()
		budgetExhausted = used >= max
	}
	gathered, err := gather(GatherInput{
		WorkflowID: in.WorkflowID,
		Proposals:  proposals,
		Dropped:    dropped,
		Dossier:    dossier,
		Unresolved: signals,
	}, GatherOptions{
		ChallengeOnly:     params.ChallengeOnly,
		MinVotes:          params.MinVotes,
		SameModelWeight:   params.SameModelWeight,
		ChallengeProvider: params.ChallengeProvider,
		FallbackProvider:  params.FallbackProvider,
		AllowedProviders:  params.AllowedProviders,
		Identities:        e.providerIdentities(proposals, params),
		BudgetExhausted:   budgetExhausted,
	}, scope)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	warnings = mergeWarnings(warnings, gathered.Warnings)
	out := GatherOut{
		Groups:      gathered.Groups,
		Dropped:     gathered.Dropped,
		ToChallenge: gathered.ToChallenge,
		Warnings:    warnings,
		Unresolved:  gathered.Unresolved,
	}
	applyChallengeLimit(&out, wf)
	if out.Groups == nil {
		out.Groups = []Group{}
	}
	if out.ToChallenge == nil {
		out.ToChallenge = []ChallengeTarget{}
	}
	if err := out.Validate(); err != nil {
		return dag.NodeOutput{}, err
	}
	return marshalNodeOutput(out, dag.Usage{})
}

func (e *Executor) collectProposals(wf dag.WorkflowView) ([]Proposal, []DroppedFinding, []UnresolvedSignal, []string, error) {
	order := append([]string(nil), wf.Order...)
	if len(order) == 0 {
		for id := range wf.Nodes {
			order = append(order, id)
		}
		sort.Strings(order)
	}
	proposals := make([]Proposal, 0)
	dropped := make([]DroppedFinding, 0)
	signals := make([]UnresolvedSignal, 0)
	warnings := make([]string, 0)
	for _, id := range order {
		node, ok := wf.Nodes[id]
		if !ok {
			continue
		}
		provider := nodeProvider(node)
		model := node.Model
		lanes := isLanesFlow(e.profile.Config)
		// A degraded lane completes with a code-owned partial envelope so its
		// findings survive; it still contributes an evidence gap, never a clean
		// PASS (#466). Failed nodes keep their empty output.
		if node.Status == dag.NodeCompleted {
			if partial, ok := decodePartialLaneOut(node.Output); ok {
				switch node.Spec.Kind {
				case KindExplore:
					warnings = appendUnique(warnings, fmt.Sprintf(
						"node %s (%s) was partial; its exploration digest may be incomplete",
						node.ID, node.Spec.Kind))
				default:
					if proposal, ok := partialLaneProposal(node, partial); ok {
						if len(proposal.Findings) > 0 {
							proposals = append(proposals, proposal)
						}
						if lanes && isLaneKind(node.Spec.Kind) {
							signals = append(signals, partialLaneSignal(node.ID, node.Spec.Kind, partial.Partial, len(proposal.Findings)))
						}
						warnings = appendUnique(warnings, fmt.Sprintf(
							"lane %s (%s) stopped before submit_result; %d recovered finding(s) were kept",
							node.ID, node.Spec.Kind, len(proposal.Findings)))
					}
				}
				continue
			}
		}
		switch node.Spec.Kind {
		case KindCodeReview, KindReviewStd, KindReviewInt, KindReasoner, KindReviewGate, KindReview, KindValidate:
		case KindExplore:
			if node.Status == dag.NodeFailed || node.Status == dag.NodeAborted || node.Status == dag.NodeSkipped {
				warnings = appendUnique(warnings, fmt.Sprintf("node %s (%s) was %s; the lanes ran without the exploration digest", node.ID, node.Spec.Kind, node.Status))
			}
			continue
		default:
			continue
		}
		if node.Status != dag.NodeCompleted {
			if node.Status == dag.NodeFailed || node.Status == dag.NodeAborted || node.Status == dag.NodeSkipped {
				warnings = appendUnique(warnings, fmt.Sprintf("node %s (%s) was %s and its findings are unavailable", node.ID, node.Spec.Kind, node.Status))
				// A missing lane makes a lanes-flow review incomplete: the
				// other lanes still publish, but the verdict cannot be PASS.
				// The fixed class, detail (which carries the turn count) and
				// usage stay attached so the gap is attributable (#466).
				if lanes && isLaneKind(node.Spec.Kind) {
					signals = append(signals, UnresolvedSignal{
						Node: node.ID, Kind: UnresolvedEvidence,
						Message: failedLaneMessage(node),
					})
				}
			}
			continue
		}
		switch node.Spec.Kind {
		case KindCodeReview:
			out, err := DecodeStrict[*CodeReviewOut](node.Output)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("review: decode %s: %w", node.ID, err)
			}
			proposals = append(proposals, ProposalFromCodeReview(node.ID, provider, model, node.Attempt, *out))
		case KindReviewStd, KindReviewInt, KindReview:
			out, err := DecodeStrict[*ReviewOut](node.Output)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("review: decode %s: %w", node.ID, err)
			}
			proposal := ProposalFromReview(node.ID, node.Spec.Kind, provider, model, node.Attempt, *out)
			proposals = append(proposals, proposal)
			// Collect evidence signals before incremental filtering: a filtered
			// finding must not hide a missing-evidence declaration.
			signals = append(signals, proposalUnresolved(proposal)...)
			warnings = mergeWarnings(warnings, unverifiableWarnings(proposal))
		case KindReasoner:
			out, err := DecodeStrict[*ReasonerOut](node.Output)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("review: decode %s: %w", node.ID, err)
			}
			proposals = append(proposals, ProposalFromReasoner(node.ID, provider, model, node.Attempt, *out))
		case KindValidate:
			out, err := DecodeStrict[*ValidateOut](node.Output)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("review: decode %s: %w", node.ID, err)
			}
			proposals = append(proposals, ProposalFromValidate(node.ID, provider, model, node.Attempt, *out))
			warnings = mergeWarnings(warnings, validateWarnings(*out))
		case KindReviewGate:
			out, err := DecodeStrict[*ReviewGateOut](node.Output)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("review: decode %s: %w", node.ID, err)
			}
			for _, rebut := range out.Rebutted {
				dropped = append(dropped, DroppedFinding{Ref: rebut.Ref, Reason: rebut.Reason})
			}
			signals = append(signals, gateUnresolved(node.ID, *out)...)
		}
	}
	return proposals, dropped, signals, warnings, nil
}

// partialLaneProposal maps a degraded lane envelope back to the shared
// proposal shape. Only the recovered findings enter the vote; the verdict and
// evidence status of a rejected submit stay diagnostic because the contract
// itself did not validate.
func partialLaneProposal(node dag.NodeView, partial *PartialLaneOut) (Proposal, bool) {
	if partial == nil {
		return Proposal{}, false
	}
	kind := ""
	switch node.Spec.Kind {
	case KindCodeReview:
		kind = ContractCodeReview
	case KindReviewStd, KindReviewInt, KindReview:
		kind = ContractReview
	case KindReasoner:
		kind = ContractReasoner
	case KindValidate:
		kind = ContractValidate
	default:
		return Proposal{}, false
	}
	return Proposal{
		Node:     node.ID,
		Kind:     kind,
		Provider: nodeProvider(node),
		Model:    node.Model,
		Attempt:  node.Attempt,
		Findings: append([]FindingOut(nil), partial.Findings...),
	}, true
}

// partialLaneSignal is the evidence gap of a degraded lane. It carries the
// fixed failure class, the turn count and the recorded usage, so a review can
// never claim PASS while the lane is missing from the vote (#466).
func partialLaneSignal(nodeID, kind string, info PartialLaneInfo, recovered int) UnresolvedSignal {
	return UnresolvedSignal{
		Node: nodeID, Kind: UnresolvedEvidence,
		Message: fmt.Sprintf("lane %s (%s) stopped before submit_result: error_kind=%s turns=%d input_tokens=%d output_tokens=%d recovered_findings=%d",
			nodeID, kind, info.ErrorKind, info.Turns, info.Usage.InputTokens, info.Usage.OutputTokens, recovered),
	}
}

// laneTurnsRE recognizes the fixed turn suffix of a submit failure. It is the
// only part of a stored node error that may enter an evidence gap.
var laneTurnsRE = regexp.MustCompile(`^(?:submit_result missing|submit_result rejected) after ([0-9]{1,6}) turns$`)

// failedLaneMessage keeps the fixed failure class, the turn count when known
// and the recorded usage on a lane that failed without a recoverable output.
func failedLaneMessage(node dag.NodeView) string {
	message := fmt.Sprintf("lane %s (%s) did not complete: %s", node.ID, node.Spec.Kind, node.Status)
	extra := make([]string, 0, 4)
	if node.Reason != "" {
		extra = append(extra, "error_kind="+oneLine(node.Reason, 64))
	}
	// Only the code-owned turn suffix is read from the sanitized detail; a
	// legacy event may still hold arbitrary provider text that must not be
	// copied into a summary.
	if match := laneTurnsRE.FindStringSubmatch(strings.TrimSpace(node.Error)); match != nil {
		extra = append(extra, "turns="+match[1])
	}
	extra = append(extra,
		fmt.Sprintf("input_tokens=%d", node.Usage.InputTokens),
		fmt.Sprintf("output_tokens=%d", node.Usage.OutputTokens))
	return oneLine(message+" ("+strings.Join(extra, " ")+")", maxUnresolvedMessage)
}

func nodeProvider(node dag.NodeView) string {
	if node.Provider != "" {
		return node.Provider
	}
	var params struct {
		Provider string `json:"provider"`
	}
	if len(node.Spec.Params) > 0 {
		_ = json.Unmarshal(node.Spec.Params, &params)
	}
	return params.Provider
}

func (e *Executor) incrementalFiles() map[string]struct{} {
	return incrementalFileSet(e.deps.Dossier)
}

// incrementalFileSet returns the incremental review file set, or nil when the
// review covers every file.
func incrementalFileSet(d *Dossier) map[string]struct{} {
	if d == nil || d.Incremental == nil || d.Incremental.Full {
		return nil
	}
	files := d.Incremental.Files
	if files == nil {
		return nil
	}
	out := make(map[string]struct{}, len(files))
	for _, file := range files {
		out[file] = struct{}{}
	}
	return out
}

// executeAdjudicate applies the deterministic decision table. It reads verify
// node outputs from the snapshot and never consults a model transcript.
func (e *Executor) executeAdjudicate(ctx context.Context, in dag.NodeInput) (dag.NodeOutput, error) {
	params, err := decodeParams[adjudicateParams](in.Node.Params)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	gathered, err := e.gatherInput(ctx, in)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	wf, err := e.snapshot(ctx, in.WorkflowID)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	results, failed, err := collectVerifyResults(wf)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	groups := cloneGroups(gathered.Groups)
	warnings := append([]string(nil), gathered.Warnings...)
	for i := range groups {
		group := &groups[i]
		if group.Challenge == nil || group.Challenge.Status != ChallengePending {
			continue
		}
		if result, ok := results[group.ID]; ok {
			challenge := &Challenge{
				Status:            verifyStatus(result.Result.Status),
				Node:              result.Node,
				Provider:          result.Provider,
				Model:             result.Model,
				Reason:            result.Result.Reason,
				Evidence:          append([]CodeRef(nil), result.Result.Evidence...),
				SuggestedSeverity: result.Result.SuggestedSeverity,
				SameModel:         result.SameModel,
			}
			group.Challenge = challenge
			continue
		}
		if reason, ok := failed[group.ID]; ok {
			group.Challenge = &Challenge{Status: ChallengeFailed, Reason: reason}
			warnings = appendUnique(warnings, "verify failed for group "+group.ID+": "+reason)
			continue
		}
		group.Challenge = &Challenge{Status: ChallengeFailed, Reason: "verify result missing"}
		warnings = appendUnique(warnings, "verify result missing for group "+group.ID)
	}
	result, err := Adjudicate(groups, AdjudicateInput{
		MinVotes:      params.MinVotes,
		ChallengeOnly: params.ChallengeOnly,
		OnUncertain:   params.OnUncertain,
		Locator:       e.deps.Locate,
		CodeEvidence:  e.validateCodeRef,
		Warnings:      warnings,
		Unresolved:    gathered.Unresolved,
	})
	if err != nil {
		return dag.NodeOutput{}, err
	}
	out := AdjudicateOut(result)
	if out.Groups == nil {
		out.Groups = []Group{}
	}
	if err := out.Validate(); err != nil {
		return dag.NodeOutput{}, err
	}
	return marshalNodeOutput(out, dag.Usage{})
}

func (e *Executor) gatherInput(ctx context.Context, in dag.NodeInput) (GatherOut, error) {
	if raw, ok := in.Inputs["gather"]; ok && !isUnavailable(raw) {
		return decodeGatherOut(raw)
	}
	wf, err := e.snapshot(ctx, in.WorkflowID)
	if err != nil {
		return GatherOut{}, err
	}
	node, ok := wf.Nodes[NodeGather]
	if !ok || node.Status != dag.NodeCompleted {
		return GatherOut{}, errors.New("review: gather output is unavailable")
	}
	return decodeGatherOut(node.Output)
}

func isUnavailable(raw json.RawMessage) bool {
	var probe struct {
		Unavailable bool `json:"_unavailable"`
	}
	return json.Unmarshal(raw, &probe) == nil && probe.Unavailable
}

type verifyApplication struct {
	Node      string
	Provider  string
	Model     string
	SameModel bool
	Result    VerifyOut
}

func collectVerifyResults(wf dag.WorkflowView) (map[string]verifyApplication, map[string]string, error) {
	order := append([]string(nil), wf.Order...)
	if len(order) == 0 {
		for id := range wf.Nodes {
			order = append(order, id)
		}
		sort.Strings(order)
	}
	results := make(map[string]verifyApplication)
	failed := make(map[string]string)
	for _, id := range order {
		node, ok := wf.Nodes[id]
		if !ok || node.Spec.Kind != KindVerify {
			continue
		}
		params, _ := decodeParams[verifyParams](node.Spec.Params)
		switch node.Status {
		case dag.NodeCompleted:
			decoded, err := decodeVerifyResult(node.Output)
			if err != nil {
				return nil, nil, fmt.Errorf("review: decode %s: %w", id, err)
			}
			current, exists := results[decoded.GroupID]
			if !exists || verifyPriority(decoded.Result.Status) > verifyPriority(current.Result.Status) {
				results[decoded.GroupID] = verifyApplication{
					Node:      id,
					Provider:  decoded.Provider,
					Model:     decoded.Model,
					SameModel: decoded.SameModel,
					Result:    NormalizeVerify(decoded.Result),
				}
			}
		case dag.NodeFailed, dag.NodeAborted, dag.NodeSkipped:
			reason := node.Error
			if node.Status == dag.NodeFailed {
				reason = "node failed"
			}
			if reason == "" {
				reason = node.Reason
			}
			if reason == "" {
				reason = string(node.Status)
			}
			failed[params.GroupID] = reason
		}
	}
	return results, failed, nil
}

func verifyPriority(status string) int {
	switch status {
	case "CONFIRMED":
		return 4
	case "REFUTED":
		return 3
	case "UNCERTAIN":
		return 2
	default:
		return 0
	}
}

func verifyStatus(status string) ChallengeStatus {
	switch status {
	case "CONFIRMED":
		return ChallengeConfirmed
	case "REFUTED":
		return ChallengeRefuted
	default:
		return ChallengeUncertain
	}
}

func mergeWarnings(groups ...[]string) []string {
	out := make([]string, 0)
	for _, values := range groups {
		for _, value := range values {
			if strings.TrimSpace(value) != "" {
				out = appendUnique(out, value)
			}
		}
	}
	return out
}

// executePlanCode builds a deterministic PlanOut without an LLM.
func (e *Executor) executePlanCode(ctx context.Context, in dag.NodeInput) (dag.NodeOutput, error) {
	params, err := decodeParams[planParams](in.Node.Params)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	if e.deps.Dossier == nil {
		return dag.NodeOutput{}, errors.New("review: dossier is required for planning")
	}
	plan, err := buildCodePlan(params, e.deps.Dossier)
	if err != nil {
		return dag.NodeOutput{}, err
	}
	policy := PlanPolicy{
		AllowedBlocks:      planAllowedBlocks(params.Propose),
		AllowedProviders:   planAllowedProviders(params.Propose),
		ChangedFiles:       dossierPaths(e.deps.Dossier),
		MaxPackages:        params.MaxPackages,
		MaxFilesPerPackage: MaxFilesPerPackage,
		AllowReasoner:      params.AllowReasoner,
	}
	if err := ValidatePlan(plan, policy); err != nil {
		return dag.NodeOutput{}, err
	}
	return marshalNodeOutput(plan, dag.Usage{})
}

func buildCodePlan(params planParams, dossier *Dossier) (PlanOut, error) {
	files := make([]FileChange, 0, len(dossier.Files))
	for _, file := range dossier.Files {
		if file.Generated {
			continue
		}
		files = append(files, file)
	}
	if len(files) == 0 {
		return PlanOut{}, errors.New("review: plan has no reviewable changed files")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	maxPackages := params.MaxPackages
	if maxPackages <= 0 {
		maxPackages = DefaultMaxPackages
	}
	packageTokens := params.PackageTokens
	if packageTokens <= 0 {
		packageTokens = DefaultPackageTokens
	}
	blocks := planAllowedBlocks(params.Propose)
	if len(blocks) == 0 {
		return PlanOut{}, errors.New("review: plan has no authorized review blocks")
	}
	type bucket struct {
		files  []FileChange
		dirs   map[string]struct{}
		tokens int
	}
	buckets := make([]bucket, 0, maxPackages)
	for _, file := range files {
		tokens := estimateFileTokens(file)
		if len(buckets) == 0 {
			buckets = append(buckets, bucket{dirs: map[string]struct{}{}})
		}
		current := &buckets[len(buckets)-1]
		// Split on both dimensions: a package may not exceed the per-package
		// file limit even when its diffs are small, and the token budget still
		// bounds prompt size. When no bucket is available and the current one
		// is already full, fail with a diagnosable error instead of silently
		// overflowing a package (which ValidatePlan would reject and degrade
		// the whole review).
		if len(current.files) >= MaxFilesPerPackage || (current.tokens > 0 && current.tokens+tokens > packageTokens) {
			if len(buckets) >= maxPackages {
				return PlanOut{}, fmt.Errorf("review: plan needs more than %d packages for %d changed files", maxPackages, len(files))
			}
			buckets = append(buckets, bucket{dirs: map[string]struct{}{}})
			current = &buckets[len(buckets)-1]
		}
		current.files = append(current.files, file)
		current.dirs[path.Dir(file.Path)] = struct{}{}
		current.tokens += tokens
	}
	packages := make([]Package, 0, len(buckets))
	for i, bucket := range buckets {
		dirs := make([]string, 0, len(bucket.dirs))
		for dir := range bucket.dirs {
			dirs = append(dirs, dir)
		}
		sort.Strings(dirs)
		paths := make([]string, 0, len(bucket.files))
		for _, file := range bucket.files {
			paths = append(paths, file.Path)
		}
		focus := fmt.Sprintf("Review %d file(s) in %s", len(paths), strings.Join(dirs, ", "))
		focus = truncateRunes(focus, 2000)
		packages = append(packages, Package{
			ID:     fmt.Sprintf("p%d", i+1),
			Blocks: append([]string(nil), blocks...),
			Files:  paths,
			Focus:  focus,
		})
	}
	additions, deletions := 0, 0
	for _, file := range files {
		additions += file.Additions
		deletions += file.Deletions
	}
	risk := "low"
	reasons := []string{}
	switch {
	case len(files) > 20 || additions+deletions > 400:
		risk = "high"
		reasons = append(reasons, fmt.Sprintf("%d files and %d changed lines", len(files), additions+deletions))
	case len(files) > 5 || additions+deletions > 100:
		risk = "medium"
		reasons = append(reasons, fmt.Sprintf("%d files and %d changed lines", len(files), additions+deletions))
	default:
		reasons = append(reasons, "small change set")
	}
	if dossier.Pipeline != nil && dossier.Pipeline.Status == "failed" {
		reasons = append(reasons, "the latest pipeline failed")
	}
	runReasoner := params.AllowReasoner && (params.ReasonerWhen == "always" || (params.ReasonerWhen == "auto" && risk != "low"))
	challengeOnly := params.ChallengeOnly
	if len(challengeOnly) == 0 {
		challengeOnly = []Severity{SeverityP0, SeverityP1}
	}
	return PlanOut{
		Risk:          risk,
		RiskReasons:   reasons,
		Packages:      packages,
		RunReasoner:   runReasoner,
		ChallengeOnly: challengeOnly,
	}, nil
}

func estimateFileTokens(file FileChange) int {
	runes := len([]rune(file.Diff))
	return runes/4 + 200
}
