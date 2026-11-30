package review

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/LeXwDeX/tribunal/pkg/dag"
)

// Gaps the review sandbox structurally cannot close (executing CI, reaching an
// upstream or another environment) are warnings; gaps from unfinished reading
// stay blocking evidence gaps (#670).

const (
	sandboxGap  = "需要执行 CI 模拟才能确认流水线行为"
	unreadGap   = "a.go 的第 2 个 hunk 未读"
	sandboxWarn = "rv.std.p1: 评审沙箱无法验证：" + sandboxGap
)

func sandboxReview(status string, gaps, unverifiable []string) ReviewOut {
	return ReviewOut{
		Verdict:          "PASS",
		EvidenceStatus:   status,
		Findings:         []FindingOut{},
		EvidenceGaps:     gaps,
		UnverifiableGaps: unverifiable,
		Summary:          "reviewed the change",
	}
}

func passGate() dag.NodeView {
	return evidenceGateNode("rv.gate.p1", ReviewGateOut{
		Verdict: "PASS", Accepted: []Ref{}, Rebutted: []Rebut{}, Summary: "no findings",
	})
}

// runSandboxSynthesis runs gather, adjudicate and code synthesis over one
// standards channel and its gate.
func runSandboxSynthesis(t *testing.T, review ReviewOut) (GatherOut, SynthesisResult) {
	t.Helper()
	wf := evidenceWorkflow(evidenceReviewNode("rv.std.p1", review), passGate())
	executor := evidenceExecutor(t, wf)
	gathered := runEvidenceGather(t, executor, wf)
	adjudicated := runEvidenceAdjudicate(t, executor, wf, gathered)
	return gathered, runEvidenceSynthesis(t, executor, wf, adjudicated)
}

func TestInsufficientWithOnlyUnverifiableGapsPassesWithWarning(t *testing.T) {
	gathered, result := runSandboxSynthesis(t, sandboxReview("insufficient", []string{}, []string{sandboxGap}))
	if len(gathered.Unresolved) != 0 {
		t.Fatalf("unverifiable gaps must not be unresolved: %+v", gathered.Unresolved)
	}
	if result.Verdict != VerdictPass {
		t.Fatalf("verdict = %q, want PASS", result.Verdict)
	}
	if !slices.Contains(result.Warnings, sandboxWarn) {
		t.Fatalf("warnings = %q, want %q", result.Warnings, sandboxWarn)
	}
}

func TestUnreadGapStillMakesTheReviewIncomplete(t *testing.T) {
	_, result := runSandboxSynthesis(t, sandboxReview("insufficient", []string{unreadGap}, nil))
	if result.Verdict != VerdictIncomplete {
		t.Fatalf("verdict = %q, want INCOMPLETE", result.Verdict)
	}
	if !strings.Contains(result.Summary, unreadGap) {
		t.Fatalf("summary does not state the unread gap: %q", result.Summary)
	}
}

func TestMixedGapsAreIncompleteAndKeepTheSandboxWarning(t *testing.T) {
	_, result := runSandboxSynthesis(t, sandboxReview("insufficient", []string{unreadGap}, []string{sandboxGap}))
	if result.Verdict != VerdictIncomplete {
		t.Fatalf("verdict = %q, want INCOMPLETE", result.Verdict)
	}
	for _, signal := range result.Unresolved {
		if strings.Contains(signal.Message, sandboxGap) {
			t.Fatalf("an unverifiable gap became unresolved: %+v", signal)
		}
	}
	if len(result.Unresolved) != 1 || result.Unresolved[0].Message != unreadGap {
		t.Fatalf("unresolved = %+v, want only the unread gap", result.Unresolved)
	}
	if !slices.Contains(result.Warnings, sandboxWarn) {
		t.Fatalf("warnings = %q, want %q", result.Warnings, sandboxWarn)
	}
}

func TestInsufficientWithoutAnyGapKeepsTheGenericSignal(t *testing.T) {
	for _, unverifiable := range [][]string{nil, {}, {"  "}} {
		proposal := ProposalFromReview("rv.std.p1", KindReviewStd, "local", "m", 1,
			sandboxReview("insufficient", []string{}, unverifiable))
		signals := proposalUnresolved(proposal)
		if len(signals) != 1 || signals[0].Kind != UnresolvedEvidence || signals[0].Message != "evidence is insufficient" {
			t.Fatalf("unverifiable=%q: signals = %+v, want the generic signal", unverifiable, signals)
		}
	}
}

func TestInsufficientWithOnlyUnverifiableGapsHasNoUnresolved(t *testing.T) {
	proposal := ProposalFromReview("rv.std.p1", KindReviewStd, "local", "m", 1,
		sandboxReview("insufficient", []string{}, []string{sandboxGap}))
	if signals := proposalUnresolved(proposal); len(signals) != 0 {
		t.Fatalf("signals = %+v, want none", signals)
	}
	if !slices.Equal(proposal.UnverifiableGaps, []string{sandboxGap}) {
		t.Fatalf("proposal unverifiable gaps = %q", proposal.UnverifiableGaps)
	}
}

func TestSufficientWithUnverifiableGapsWarnsWithoutBlocking(t *testing.T) {
	gathered, result := runSandboxSynthesis(t, sandboxReview("sufficient", []string{}, []string{sandboxGap}))
	if len(gathered.Unresolved) != 0 {
		t.Fatalf("unresolved = %+v", gathered.Unresolved)
	}
	if result.Verdict != VerdictPass {
		t.Fatalf("verdict = %q, want PASS", result.Verdict)
	}
	if !slices.Contains(result.Warnings, sandboxWarn) {
		t.Fatalf("warnings = %q, want %q", result.Warnings, sandboxWarn)
	}
}

func TestLegacyReviewOutWithoutUnverifiableGapsBehavesAsBefore(t *testing.T) {
	raw := []byte(`{"verdict":"PASS","evidence_status":"insufficient","findings":[],"evidence_gaps":["pipeline log unavailable"],"summary":"cannot verify"}`)
	out, err := DecodeStrict[*ReviewOut](raw)
	if err != nil {
		t.Fatalf("decode legacy output: %v", err)
	}
	if out.UnverifiableGaps != nil {
		t.Fatalf("unverifiable gaps = %q, want nil", out.UnverifiableGaps)
	}
	signals := proposalUnresolved(ProposalFromReview("rv.std.p1", KindReviewStd, "local", "m", 1, *out))
	if len(signals) != 1 || signals[0].Message != "pipeline log unavailable" {
		t.Fatalf("signals = %+v", signals)
	}
	encoded, _ := json.Marshal(out)
	if strings.Contains(string(encoded), "unverifiable_gaps") {
		t.Fatalf("an absent field must stay absent: %s", encoded)
	}
}

func TestUnverifiableGapsValidation(t *testing.T) {
	base := `{"verdict":"PASS","evidence_status":"insufficient","findings":[],"evidence_gaps":[],"summary":"s","unverifiable_gaps":%s}`
	tooMany := make([]string, 101)
	for i := range tooMany {
		tooMany[i] = "gap"
	}
	cases := map[string]any{
		"null":      nil,
		"too many":  tooMany,
		"too long":  []string{strings.Repeat("x", 2001)},
		"empty":     []string{""},
		"not array": "gap",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			encoded, _ := json.Marshal(value)
			raw := strings.Replace(base, "%s", string(encoded), 1)
			if _, err := DecodeContract(ContractReview, []byte(raw)); err == nil {
				t.Fatalf("unverifiable_gaps=%s must be rejected", encoded)
			}
		})
	}
	for _, accepted := range []string{`[]`, `["` + sandboxGap + `"]`} {
		raw := strings.Replace(base, "%s", accepted, 1)
		if _, err := DecodeContract(ContractReview, []byte(raw)); err != nil {
			t.Fatalf("unverifiable_gaps=%s: %v", accepted, err)
		}
	}
}

func TestReviewSchemaListsUnverifiableGapsAsOptional(t *testing.T) {
	raw, err := ContractSchema(ContractReview)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	property, ok := schema["properties"].(map[string]any)["unverifiable_gaps"].(map[string]any)
	if !ok {
		t.Fatalf("schema has no unverifiable_gaps property: %s", raw)
	}
	if property["type"] != "array" || property["maxItems"] != float64(100) {
		t.Fatalf("unverifiable_gaps schema = %v", property)
	}
	required := stringSlice(schema["required"])
	if contains(required, "unverifiable_gaps") {
		t.Fatalf("unverifiable_gaps must be optional: required = %v", required)
	}
	if !contains(required, "evidence_gaps") {
		t.Fatalf("evidence_gaps must stay required: required = %v", required)
	}
}

func TestUnverifiableWarningsAreDeduplicated(t *testing.T) {
	gathered, result := runSandboxSynthesis(t, sandboxReview("insufficient", []string{}, []string{sandboxGap, sandboxGap}))
	for name, warnings := range map[string][]string{"gather": gathered.Warnings, "synthesis": result.Warnings} {
		count := 0
		for _, warning := range warnings {
			if warning == sandboxWarn {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("%s warnings = %q, want the sandbox warning once", name, warnings)
		}
	}
}

func TestBlockingReviewKeepsTheSandboxWarning(t *testing.T) {
	review := ReviewOut{
		Verdict:          "BLOCKING",
		EvidenceStatus:   "insufficient",
		Findings:         []FindingOut{finding("a.go", 10, SeverityP1, "real defect")},
		EvidenceGaps:     []string{unreadGap},
		UnverifiableGaps: []string{sandboxGap},
		Summary:          "one blocking finding",
	}
	wf := evidenceWorkflow(
		evidenceReviewNode("rv.std.p1", review),
		evidenceGateNode("rv.gate.p1", ReviewGateOut{
			Verdict: "BLOCKING", Accepted: []Ref{{Node: "rv.std.p1", Index: 0}}, Rebutted: []Rebut{}, Summary: "accepted",
		}),
	)
	gathered := runEvidenceGather(t, evidenceExecutor(t, wf), wf)
	if len(gathered.Groups) != 1 {
		t.Fatalf("groups = %+v", gathered.Groups)
	}
	groupID := gathered.Groups[0].ID
	verify := completedNode("verify.1", KindVerify, verifyParams{GroupID: groupID, Provider: "claude"}, VerifyResult{
		GroupID: groupID, Provider: "claude",
		Result: VerifyOut{Status: "CONFIRMED", Reason: "reproduced", Evidence: []CodeRef{{
			Path: "a.go", StartLine: 9, EndLine: 10, Root: "head", Note: "unchecked use",
		}}},
	})
	wf.Nodes[NodeGather] = completedNode(NodeGather, KindGather, gatherParams{}, gathered)
	wf.Nodes[verify.ID] = verify
	wf.Order = append(wf.Order, NodeGather, verify.ID)
	executor := evidenceExecutor(t, wf)
	adjudicated := runEvidenceAdjudicate(t, executor, wf, gathered)
	result := runEvidenceSynthesis(t, executor, wf, adjudicated)
	if result.Verdict != VerdictBlocking {
		t.Fatalf("verdict = %q, want BLOCKING", result.Verdict)
	}
	if !slices.Contains(result.Warnings, sandboxWarn) {
		t.Fatalf("warnings = %q, want %q", result.Warnings, sandboxWarn)
	}
	if !slices.Contains(result.Warnings, "rv.std.p1: "+unreadGap) {
		t.Fatalf("warnings = %q, want the unread gap disclosed", result.Warnings)
	}
}

func TestSandboxWarningIsShownInTheConsoleAndThePublishedSummary(t *testing.T) {
	lines := ConsoleWarnings([]string{sandboxWarn}, nil, []string{"rv.std.p1"})
	want := "评审沙箱无法验证：" + sandboxGap + "（rv.std.p1）"
	if !slices.Equal(lines, []string{want}) {
		t.Fatalf("console warnings = %q, want %q", lines, want)
	}
	out, err := RenderSummary(SummaryInput{Verdict: VerdictPass, Summary: "No findings.", Fingerprint: "abc", Warnings: []string{sandboxWarn}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "### 评审提示（1）") || !strings.Contains(out, "评审沙箱无法验证：") {
		t.Fatalf("published summary does not show the sandbox warning:\n%s", out)
	}
}
