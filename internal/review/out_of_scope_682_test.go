package review

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/LeXwDeX/tribunal/pkg/dag"
)

// outOfScopeGather runs the gather node of an incremental review that covers
// only a.go, with the review lane reporting the given findings.
func outOfScopeGather(t *testing.T, findings ...FindingOut) GatherOut {
	t.Helper()
	rv := completedNode("rv.p1", KindReview, reviewNodeParams{Package: "p1", Files: []string{"a.go"}, Focus: "f", Provider: "local"}, ReviewOut{
		Verdict: "BLOCKING", EvidenceStatus: "sufficient", EvidenceGaps: []string{}, Summary: "rv", Findings: findings,
	})
	wf := lanesGatherWorkflow(t, passingValidate(), rv)
	dossier := validDossier(t)
	dossier.Incremental = &IncrementalRange{Files: []string{"a.go"}}
	executor := newTestExecutor(t, ExecutorDeps{
		Profile: lanesProfile(), Dossier: dossier,
		Snapshot: func(context.Context, string) (dag.WorkflowView, error) { return wf, nil },
		Locate:   func(string, int, Side) bool { return true },
	})
	return runEvidenceGather(t, executor, wf)
}

// #682: a severe finding outside the incremental file set is still dropped and
// still makes the review INCOMPLETE, but the review notes must say what it was.
func TestOutOfScopeSevereFindingIsDisclosedInWarnings(t *testing.T) {
	severe := finding("b.go", 9, SeverityP1, "Cache eviction race loses entries")
	severe.Body = "Two writers evict the same slot.\nThe second write is lost."
	gathered := outOfScopeGather(t, severe, finding("c.go", 4, SeverityP2, "minor style issue"))

	if !hasUnresolved(gathered.Unresolved, "rv.p1", UnresolvedEvidence) {
		t.Fatalf("the out-of-scope P1 must keep its evidence_gap signal: %+v", gathered.Unresolved)
	}
	for _, group := range gathered.Groups {
		if group.Path == "b.go" {
			t.Fatalf("the out-of-scope finding must stay dropped: %+v", group)
		}
	}
	var line string
	for _, warning := range gathered.Warnings {
		if strings.Contains(warning, "Cache eviction race") {
			line = warning
		}
	}
	if line == "" {
		t.Fatalf("no warning names the out-of-scope finding: %v", gathered.Warnings)
	}
	for _, want := range []string{"P1", "b.go:9", "loses entries", "Two writers evict the same slot."} {
		if !strings.Contains(line, want) {
			t.Fatalf("warning %q misses %q", line, want)
		}
	}
	if strings.ContainsAny(line, "\r\n") {
		t.Fatalf("warning must be one line: %q", line)
	}
	if containsSubstring(gathered.Warnings, "minor style issue") {
		t.Fatalf("a P2 outside the scope is not disclosed: %v", gathered.Warnings)
	}

	result := SynthesisResult{Verdict: VerdictPass}
	applyUnresolved(&result, gathered.Unresolved)
	if result.Verdict != VerdictIncomplete {
		t.Fatalf("verdict = %s, want %s", result.Verdict, VerdictIncomplete)
	}
	note, err := RenderSummary(SummaryInput{
		Verdict: result.Verdict, Summary: result.Summary, Fingerprint: "fp", Groups: []Group{}, Warnings: gathered.Warnings,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Cache eviction race", "b.go", "评审提示"} {
		if !strings.Contains(note, want) {
			t.Fatalf("published note misses %q:\n%s", want, note)
		}
	}
}

func TestOutOfScopeSevereWarningsAreBounded(t *testing.T) {
	findings := make([]FindingOut, 0, 8)
	for i := 0; i < 8; i++ {
		findings = append(findings, finding(fmt.Sprintf("x%d.go", i), 1, SeverityP1, fmt.Sprintf("problem number %d", i)))
	}
	findings = append(findings, findings[0]) // the same finding reported twice counts once
	gathered := outOfScopeGather(t, findings...)

	listed := 0
	for _, warning := range gathered.Warnings {
		if strings.Contains(warning, "problem number") {
			listed++
		}
	}
	if listed != maxOutOfScopeFindingWarnings {
		t.Fatalf("listed %d findings, want %d: %v", listed, maxOutOfScopeFindingWarnings, gathered.Warnings)
	}
	want := fmt.Sprintf("另有 %d 项", 8-maxOutOfScopeFindingWarnings)
	if !containsSubstring(gathered.Warnings, want) {
		t.Fatalf("no overflow warning %q: %v", want, gathered.Warnings)
	}
}
