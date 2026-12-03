package review

import (
	"fmt"
	"slices"
	"strings"
)

// UnresolvedSignal records upstream evidence that findings cannot resolve.
// It is code-owned data: model prose never decides whether a review can pass.
type UnresolvedSignal struct {
	Node    string `json:"node"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

const (
	// UnresolvedEvidence marks an explicit evidence gap, for example a
	// missing pipeline log. A missing CI result is a gap, not a code defect.
	UnresolvedEvidence = "evidence_gap"
	// UnresolvedBlocking marks review-level blocking that no finding explains,
	// such as a gate verdict with no accepted finding.
	UnresolvedBlocking = "review_blocking"

	// 2000 covers the default six-package fan-out with 100 gaps per channel;
	// the cap keeps a malformed output from growing a workflow snapshot.
	maxUnresolvedSignals      = 2000
	maxUnresolvedSummaryItems = 8
	maxUnresolvedNode         = 128
	maxUnresolvedMessage      = 2000
	unresolvedSummaryPrefix   = "评审未完成：上游评审存在未解决的证据不足或阻断，不能给出 PASS。具体缺口："
)

// Validate checks one unresolved signal.
func (s UnresolvedSignal) Validate() error {
	if err := checkOneLine("node", s.Node, maxUnresolvedNode, true); err != nil {
		return err
	}
	switch s.Kind {
	case UnresolvedEvidence, UnresolvedBlocking:
	default:
		return invalid("kind", "must be %s or %s", UnresolvedEvidence, UnresolvedBlocking)
	}
	return checkOneLine("message", s.Message, maxUnresolvedMessage, true)
}

// normalizeUnresolved trims, validates, and deduplicates signals while keeping
// their first-seen order. No signal means a nil slice, which keeps omitempty
// output compatible with older snapshots.
func normalizeUnresolved(values []UnresolvedSignal) ([]UnresolvedSignal, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make([]UnresolvedSignal, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for i, value := range values {
		value.Node = strings.TrimSpace(value.Node)
		value.Message = oneLine(value.Message, maxUnresolvedMessage)
		if err := value.Validate(); err != nil {
			return nil, wrapField(fmt.Sprintf("unresolved[%d]", i), err)
		}
		key := unresolvedKey(value)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, value)
	}
	if len(out) > maxUnresolvedSignals {
		return nil, invalid("unresolved", "must contain at most %d entries", maxUnresolvedSignals)
	}
	return out, nil
}

// validateUnresolved checks a persisted list without changing it.
func validateUnresolved(values []UnresolvedSignal) error {
	if len(values) == 0 {
		return nil
	}
	if len(values) > maxUnresolvedSignals {
		return invalid("unresolved", "must contain at most %d entries", maxUnresolvedSignals)
	}
	seen := make(map[string]struct{}, len(values))
	for i, value := range values {
		if err := value.Validate(); err != nil {
			return wrapField(fmt.Sprintf("unresolved[%d]", i), err)
		}
		key := unresolvedKey(value)
		if _, ok := seen[key]; ok {
			return invalid(fmt.Sprintf("unresolved[%d]", i), "duplicate signal")
		}
		seen[key] = struct{}{}
	}
	return nil
}

func unresolvedKey(signal UnresolvedSignal) string {
	return signal.Node + "\x00" + signal.Kind + "\x00" + signal.Message
}

// mergeUnresolved concatenates already-normalized signals and drops duplicates.
func mergeUnresolved(values ...[]UnresolvedSignal) []UnresolvedSignal {
	out := make([]UnresolvedSignal, 0)
	seen := make(map[string]struct{})
	for _, list := range values {
		for _, signal := range list {
			key := unresolvedKey(signal)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, signal)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// proposalUnresolved derives signals that the proposal's findings cannot
// explain. A BLOCKING verdict with findings is explained by those findings and
// is therefore resolved later by gate, adjudication, and synthesis. Only
// evidence_gaps block; an insufficient status explained solely by
// unverifiable_gaps is disclosed as a warning instead (#670).
func proposalUnresolved(p Proposal) []UnresolvedSignal {
	var out []UnresolvedSignal
	if p.EvidenceStatus == "insufficient" {
		gaps := make([]string, 0, len(p.EvidenceGaps))
		for _, gap := range p.EvidenceGaps {
			if strings.TrimSpace(gap) != "" {
				gaps = append(gaps, oneLine(gap, maxUnresolvedMessage))
			}
		}
		if len(gaps) == 0 && len(unverifiableWarnings(p)) == 0 {
			out = append(out, UnresolvedSignal{
				Node: p.Node, Kind: UnresolvedEvidence, Message: "evidence is insufficient",
			})
		}
		for _, gap := range gaps {
			out = append(out, UnresolvedSignal{Node: p.Node, Kind: UnresolvedEvidence, Message: gap})
		}
	}
	if p.Verdict == "BLOCKING" && len(p.Findings) == 0 {
		out = append(out, UnresolvedSignal{
			Node: p.Node, Kind: UnresolvedBlocking, Message: "review channel reported BLOCKING with no findings",
		})
	}
	return out
}

// unverifiableGapLabel marks a gap the review sandbox structurally cannot
// verify. The warning keeps the "<node>: " prefix of the other node warnings.
const unverifiableGapLabel = "评审沙箱无法验证："

// unverifiableWarnings renders the proposal's unverifiable gaps as warnings,
// whatever the evidence status. They never become unresolved signals.
func unverifiableWarnings(p Proposal) []string {
	var out []string
	for _, gap := range p.UnverifiableGaps {
		if strings.TrimSpace(gap) == "" {
			continue
		}
		out = appendUnique(out, oneLine(p.Node, maxUnresolvedNode)+": "+unverifiableGapLabel+oneLine(gap, maxUnresolvedMessage))
	}
	return out
}

// gateUnresolved reports a gate-level blocking that has no accepted finding to
// explain it. Accepted findings already flow through gather and adjudication.
func gateUnresolved(node string, out ReviewGateOut) []UnresolvedSignal {
	if out.Verdict == "BLOCKING" && len(out.Accepted) == 0 {
		return []UnresolvedSignal{{
			Node: node, Kind: UnresolvedBlocking, Message: "review gate reported BLOCKING with no accepted findings",
		}}
	}
	return nil
}

// incompleteSummary states the actual gaps so the published note is useful.
// Signals that share one known cause take one slot before the item cap is
// applied, so the same cause reported by many nodes cannot push other gaps out.
func incompleteSummary(unresolved []UnresolvedSignal) string {
	var b strings.Builder
	b.WriteString(unresolvedSummaryPrefix)
	items := summaryItems(unresolved)
	shown := items
	extra := 0
	if len(shown) > maxUnresolvedSummaryItems {
		shown = shown[:maxUnresolvedSummaryItems]
		extra = len(items) - maxUnresolvedSummaryItems
	}
	for i, item := range shown {
		if i > 0 {
			b.WriteString("；")
		}
		b.WriteString(item.label())
		b.WriteString(": ")
		b.WriteString(item.message)
	}
	if extra > 0 {
		fmt.Fprintf(&b, "；另有 %d 项", extra)
	}
	return truncateRunes(b.String(), MaxSummaryRunes)
}

// summaryItem is one entry of the stored incomplete summary: the first signal
// of a cause and every node that reported it.
type summaryItem struct {
	nodes   []string
	message string
}

// label names the first node; when several nodes share the cause it also gives
// their count as "<first> 等 <n> 个节点". The summary reader strips that suffix.
func (item summaryItem) label() string {
	if len(item.nodes) <= 1 {
		return item.nodes[0]
	}
	return fmt.Sprintf("%s 等 %d 个节点", item.nodes[0], len(item.nodes))
}

// summaryItems builds the summary entries in first-seen order. Signals form one
// entry when they have the same console category and the same Chinese cause, the
// pair the console groups by, so an evidence gap and a blocking signal never
// merge. The cause is read from the whole message and only the shown text is
// clipped. A message without a known template says nothing about a shared cause
// and is never merged.
func summaryItems(unresolved []UnresolvedSignal) []summaryItem {
	items := make([]summaryItem, 0, len(unresolved))
	byCause := make(map[string]int, len(unresolved))
	for _, signal := range unresolved {
		node := oneLine(signal.Node, 64)
		message := oneLine(signal.Message, 200)
		cause, known := localizeMachineMessage(strings.Join(strings.Fields(signal.Message), " "))
		if known {
			key := UnresolvedCategory(signal) + "\x00" + cause
			if at, ok := byCause[key]; ok {
				if !slices.Contains(items[at].nodes, node) {
					items[at].nodes = append(items[at].nodes, node)
				}
				continue
			}
			byCause[key] = len(items)
		}
		items = append(items, summaryItem{nodes: []string{node}, message: message})
	}
	return items
}

// applyUnresolved makes unresolved evidence incomplete unless the review is
// already BLOCKING. Published P0/P1 findings outrank a coverage or evidence
// gap, so a BLOCKING verdict stays blocking and the gaps are disclosed as
// warnings. The contract only carries Unresolved with INCOMPLETE.
func applyUnresolved(result *SynthesisResult, unresolved []UnresolvedSignal) {
	if result == nil || len(unresolved) == 0 {
		return
	}
	if result.Verdict == VerdictBlocking {
		for _, signal := range unresolved {
			result.Warnings = appendUnique(result.Warnings,
				oneLine(signal.Node, maxUnresolvedNode)+": "+oneLine(signal.Message, maxUnresolvedMessage))
		}
		return
	}
	result.Unresolved = append([]UnresolvedSignal(nil), unresolved...)
	result.Verdict = VerdictIncomplete
	result.Summary = incompleteSummary(unresolved)
	result.Warnings = appendUnique(result.Warnings, "unresolved evidence or review-level blocking cannot be settled as PASS")
}
