package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LeXwDeX/tribunal/internal/agent"
	"github.com/LeXwDeX/tribunal/internal/store"
	"github.com/LeXwDeX/tribunal/pkg/dag"
)

// A review that completes while the merge request moves on is skipped as
// stale, but it still has its own outcome. The workflow keeps the verdict of
// its synthesize node so lists and filters never show a completed review with
// no conclusion (#680).
func TestStaleCompletedReviewKeepsSynthesisVerdict(t *testing.T) {
	f := newReviewFixture(t, reviewTestHead)
	moved := strings.Repeat("9", 40)
	f.service.agentRun = func(ctx context.Context, spec agent.RunSpec) (*agent.RunResult, error) {
		result, err := f.runner.Run(ctx, spec)
		setReviewHeadForTest(f, moved)
		return result, err
	}
	job := f.seedReview(t, "job-stale-verdict")
	err := f.service.RunReview(context.Background(), job)
	if err != nil && !errors.Is(err, ErrStalePublication) {
		t.Fatalf("RunReview: %v", err)
	}
	workflow, err := f.db.GetWorkflowByJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("GetWorkflowByJob: %v", err)
	}
	if workflow.Status != string(dag.WorkflowCompleted) {
		t.Fatalf("workflow status = %q, want completed", workflow.Status)
	}
	if workflow.PublicationState != store.WorkflowPublicationSkipped ||
		workflow.PublicationError != "stale: merge request head changed" {
		t.Fatalf("publication = %q/%q, want skipped stale head", workflow.PublicationState, workflow.PublicationError)
	}
	snapshot, err := f.engine.Snapshot(context.Background(), workflow.ID)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	synthesis, err := synthesisResult(snapshot)
	if err != nil {
		t.Fatalf("synthesisResult: %v", err)
	}
	if synthesis.Verdict == "" {
		t.Fatal("synthesize node has no verdict")
	}
	if workflow.Verdict != synthesis.Verdict {
		t.Fatalf("stale workflow verdict = %q, want synthesize verdict %q", workflow.Verdict, synthesis.Verdict)
	}
	listed, _, err := f.db.ListWorkflows(context.Background(),
		store.WorkflowFilter{Kind: "review", Verdict: synthesis.Verdict}, "", 10)
	if err != nil {
		t.Fatalf("ListWorkflows: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != workflow.ID {
		t.Fatalf("verdict filter = %+v, want the stale workflow", listed)
	}
	if f.gitlab.noteCount() != 0 {
		t.Fatalf("stale review wrote %d notes", f.gitlab.noteCount())
	}
}

// Reasons that question the result itself, not the merge request position,
// still record no verdict: the review is not trusted to describe the code.
func TestStaleForChangedPromptRecordsNoVerdict(t *testing.T) {
	f := newReviewFixture(t, reviewTestHead)
	f.service.agentRun = func(ctx context.Context, spec agent.RunSpec) (*agent.RunResult, error) {
		result, err := f.runner.Run(ctx, spec)
		f.publisher.promptsHash = "changed-prompt-bundle"
		return result, err
	}
	job := f.seedReview(t, "job-stale-prompt")
	err := f.service.RunReview(context.Background(), job)
	if err != nil && !errors.Is(err, ErrStalePublication) {
		t.Fatalf("RunReview: %v", err)
	}
	workflow, err := f.db.GetWorkflowByJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("GetWorkflowByJob: %v", err)
	}
	if workflow.PublicationState != store.WorkflowPublicationSkipped ||
		workflow.PublicationError != "stale: prompt bundle changed" {
		t.Fatalf("publication = %q/%q, want skipped prompt change", workflow.PublicationState, workflow.PublicationError)
	}
	if workflow.Verdict != "" {
		t.Fatalf("prompt-stale verdict = %q, want empty", workflow.Verdict)
	}
}
