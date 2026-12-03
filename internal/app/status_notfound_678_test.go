package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LeXwDeX/tribunal/internal/gitlab"
	"github.com/LeXwDeX/tribunal/internal/repo"
	"github.com/LeXwDeX/tribunal/internal/store"
)

// failingNotesGitLab makes the status note lookup fail with a fixed upstream
// error and counts how often GitLab is reached for it (#678).
type failingNotesGitLab struct {
	*reviewGitLab
	mu      sync.Mutex
	err     error
	lookups int
}

func (g *failingNotesGitLab) ListMRNotes(ctx context.Context, token string, projectID, iid int64) ([]gitlab.Note, error) {
	g.mu.Lock()
	g.lookups++
	err := g.err
	g.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return g.reviewGitLab.ListMRNotes(ctx, token, projectID, iid)
}

func (g *failingNotesGitLab) lookupCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lookups
}

func countWarns(logs *bytes.Buffer) int {
	n := 0
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "level=WARN") {
			n++
		}
	}
	return n
}

// TestSelfHealConvergesOnPermanentNotFound: a terminal row whose merge request
// is gone upstream must settle on the first failed self-heal visit. Later scans
// neither reach GitLab again nor repeat the warning (#678).
func TestSelfHealConvergesOnPermanentNotFound(t *testing.T) {
	ctx := context.Background()
	f := newReviewFixture(t, reviewTestHead)
	f.service.status = testStatusReporter(f.gitlab)
	base := time.Now().UTC()
	f.service.now = func() time.Time { return base }
	appliedTerminalStatus(t, f, 7)

	var logs bytes.Buffer
	f.service.logger = slog.New(slog.NewTextHandler(&logs, nil))
	failing := &failingNotesGitLab{reviewGitLab: f.gitlab, err: &gitlab.Error{Op: "list_notes", Status: 404}}
	f.service.status = newStatusReporter(failing, nil)

	// Three days of hourly scans, the production cadence.
	base = base.Add(reviewStatusSelfHealInterval + time.Minute)
	for i := 0; i < 72; i++ {
		base = base.Add(time.Hour)
		if err := f.service.ReconcileAppliedStatuses(ctx); err != nil {
			t.Fatalf("ReconcileAppliedStatuses: %v", err)
		}
		drainReviewJobs(t, f, "review.status")
	}
	if got := failing.lookupCount(); got != 1 {
		t.Fatalf("GitLab note lookups across 72 hourly scans = %d, want 1", got)
	}
	if got := countWarns(&logs); got != 1 {
		t.Fatalf("warnings across 72 hourly scans = %d, want 1:\n%s", got, logs.String())
	}
	if strings.Contains(logs.String(), "list_notes") {
		t.Fatalf("warning leaked raw upstream detail: %s", logs.String())
	}
	row, err := f.db.GetReviewStatus(ctx, 42, 7)
	if err != nil {
		t.Fatal(err)
	}
	if row.LastError == "" || row.AppliedVersion != row.Version {
		t.Fatalf("row was not settled with a reason: %+v", row)
	}
}

// TestSelfHealKeepsRetryingTransientFailure pins the unchanged retry class: a
// rate limit or server error is returned to the job queue and never settles
// the row (#678).
func TestSelfHealKeepsRetryingTransientFailure(t *testing.T) {
	for _, status := range []int{429, 500, 503} {
		ctx := context.Background()
		f := newReviewFixture(t, reviewTestHead)
		f.service.status = testStatusReporter(f.gitlab)
		base := time.Now().UTC()
		f.service.now = func() time.Time { return base }
		appliedTerminalStatus(t, f, 7)

		failing := &failingNotesGitLab{reviewGitLab: f.gitlab, err: &gitlab.Error{Op: "list_notes", Status: status}}
		f.service.status = newStatusReporter(failing, nil)
		base = base.Add(reviewStatusSelfHealInterval + time.Minute)
		for i := 0; i < 3; i++ {
			if err := f.service.ReconcileAppliedStatuses(ctx); err != nil {
				t.Fatalf("status %d: ReconcileAppliedStatuses: %v", status, err)
			}
			job := claimStatusJob(t, f)
			if job == nil {
				t.Fatalf("status %d: pass %d did not enqueue a self-heal job", status, i)
			}
			if err := f.service.RunStatusJob(ctx, job); err == nil {
				t.Fatalf("status %d: transient failure was swallowed", status)
			}
			if err := f.db.Complete(ctx, *job); err != nil {
				t.Fatal(err)
			}
		}
		if got := failing.lookupCount(); got != 3 {
			t.Fatalf("status %d: lookups = %d, want 3", status, got)
		}
		row, err := f.db.GetReviewStatus(ctx, 42, 7)
		if err != nil {
			t.Fatal(err)
		}
		if row.LastError != "" {
			t.Fatalf("status %d: transient failure settled the row: %+v", status, row)
		}
	}
}

// TestSelfHealNotFoundRowReopensOnNewVersion: a settled row is not a tombstone;
// the next desired state for the same merge request is written normally.
func TestSelfHealNotFoundRowReopensOnNewVersion(t *testing.T) {
	ctx := context.Background()
	f := newReviewFixture(t, reviewTestHead)
	f.service.status = testStatusReporter(f.gitlab)
	base := time.Now().UTC()
	f.service.now = func() time.Time { return base }
	applied := appliedTerminalStatus(t, f, 7)

	failing := &failingNotesGitLab{reviewGitLab: f.gitlab, err: &gitlab.Error{Op: "list_notes", Status: 404}}
	f.service.status = newStatusReporter(failing, nil)
	base = base.Add(reviewStatusSelfHealInterval + time.Minute)
	if err := f.service.ReconcileAppliedStatuses(ctx); err != nil {
		t.Fatal(err)
	}
	drainReviewJobs(t, f, "review.status")
	if row, err := f.db.GetReviewStatus(ctx, 42, 7); err != nil || row.LastError == "" {
		t.Fatalf("row not settled: %+v, %v", row, err)
	}

	failing.mu.Lock()
	failing.err = nil
	failing.mu.Unlock()
	if ok, err := f.db.SetReviewStatus(ctx, store.ReviewStatusGoal{
		ProjectID: 42, MRIID: 7, Generation: applied.Generation,
		Attempt: applied.Attempt + 1, HeadSHA: f.head, State: reviewStatusRunning,
	}); err != nil || !ok {
		t.Fatalf("SetReviewStatus(running): %v %v", ok, err)
	}
	drainReviewJobs(t, f, "review.status")
	row, err := f.db.GetReviewStatus(ctx, 42, 7)
	if err != nil {
		t.Fatal(err)
	}
	if row.LastError != "" || row.AppliedVersion != row.Version {
		t.Fatalf("new version was not applied cleanly: %+v", row)
	}
}

// TestFeedbackSkipsPermanentNotFoundMergeRequest: a merge request that is gone
// upstream warns once; later passes skip it instead of repeating the request
// and the warning for every historical review (#678).
func TestFeedbackSkipsPermanentNotFoundMergeRequest(t *testing.T) {
	ctx := context.Background()
	f := newReviewFixture(t, reviewTestHead)
	job := f.seedReview(t, "job-feedback-not-found")
	if err := f.service.Handle(ctx, job); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	service := newFeedbackService(t, f, &repo.Git{}, f.manager)
	var logs bytes.Buffer
	service.logger = slog.New(slog.NewTextHandler(&logs, nil))
	base := time.Now().UTC()
	service.now = func() time.Time { return base }

	f.gitlab.mu.Lock()
	f.gitlab.mrErr = &gitlab.Error{Op: "get_merge_request", Status: 404}
	f.gitlab.mu.Unlock()
	for i := 0; i < 8; i++ {
		service.RunOnce(ctx)
		base = base.Add(6 * time.Hour)
	}
	if got := countWarns(&logs); got != 1 {
		t.Fatalf("not_found warnings across 8 passes = %d, want 1:\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "error_class=not_found") {
		t.Fatalf("warning missing class: %s", logs.String())
	}
}

// TestFeedbackKeepsRetryingTransientFailure pins the unchanged retry class.
func TestFeedbackKeepsRetryingTransientFailure(t *testing.T) {
	ctx := context.Background()
	f := newReviewFixture(t, reviewTestHead)
	job := f.seedReview(t, "job-feedback-transient")
	if err := f.service.Handle(ctx, job); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	service := newFeedbackService(t, f, &repo.Git{}, f.manager)
	var logs bytes.Buffer
	service.logger = slog.New(slog.NewTextHandler(&logs, nil))
	base := time.Now().UTC()
	service.now = func() time.Time { return base }

	f.gitlab.mu.Lock()
	f.gitlab.mrErr = &gitlab.Error{Op: "get_merge_request", Status: 429}
	f.gitlab.mu.Unlock()
	for i := 0; i < 4; i++ {
		service.RunOnce(ctx)
		base = base.Add(6 * time.Hour)
	}
	if got := countWarns(&logs); got != 4 {
		t.Fatalf("rate-limit warnings across 4 passes = %d, want 4:\n%s", got, logs.String())
	}
}

// TestFeedbackNotFoundSkipExpiresWithScanWindow: the skip never outlives the
// window in which a workflow is scanned, so a restored merge request is looked
// up again.
func TestFeedbackNotFoundSkipExpiresWithScanWindow(t *testing.T) {
	service := &FeedbackService{}
	base := time.Now().UTC()
	service.now = func() time.Time { return base }
	service.markMergeRequestGone(42, 7)
	if !service.mergeRequestGone(42, 7) || service.mergeRequestGone(42, 8) || service.mergeRequestGone(43, 7) {
		t.Fatal("skip must apply to exactly the recorded project and merge request")
	}
	base = base.Add(feedbackWindow - time.Hour)
	if !service.mergeRequestGone(42, 7) {
		t.Fatal("skip ended inside the scan window")
	}
	base = base.Add(2 * time.Hour)
	if service.mergeRequestGone(42, 7) {
		t.Fatal("skip outlived the scan window")
	}
}
