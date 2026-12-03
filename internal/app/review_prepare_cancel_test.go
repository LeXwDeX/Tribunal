package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/LeXwDeX/tribunal/internal/jobs"
)

const prepareMismatchHead = "cccccccccccccccccccccccccccccccccccccccc"

// prepareFailureFixture makes the checkout preparation fail the way a merged
// merge request does: the mirror no longer resolves the job head. The hook
// runs inside the fetch, so a cancel can land while the run is preparing.
func prepareFailureFixture(t *testing.T, cancelDuringPrepare bool) (*reviewFixture, *jobs.Job, *bytes.Buffer) {
	t.Helper()
	f := newReviewFixture(t, reviewTestHead)
	var buf bytes.Buffer
	f.service.logger = slog.New(slog.NewTextHandler(&buf, nil))
	job := f.seedReview(t, "job-prepare-failure")
	// The last attempt: the failure is terminal instead of retried.
	job.Attempts = job.MaxAttempts
	f.git.onFetch = func() error {
		f.git.mu.Lock()
		f.git.head = prepareMismatchHead
		f.git.mu.Unlock()
		if cancelDuringPrepare {
			f.seedCancel(t, "cancel-during-prepare")
		}
		return nil
	}
	return f, job, &buf
}

// A merge request merged right after it opened cancels the generation while
// its run is still preparing. The prepare failure that follows is a
// consequence of the cancel, not an internal error (#679).
func TestRunReviewPrepareFailureAfterCancelIsNotAWarning(t *testing.T) {
	f, job, buf := prepareFailureFixture(t, true)

	if err := f.service.RunReview(context.Background(), job); err == nil {
		t.Fatal("RunReview succeeded despite the prepare failure")
	}
	out := buf.String()
	if strings.Contains(out, "level=WARN") {
		t.Fatalf("a cancelled run logged a warning:\n%s", out)
	}
	for _, want := range []string{"level=INFO", "review run no longer current", "stage=prepare", "error_class=prepare_head_mismatch"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log lacks %q:\n%s", want, out)
		}
	}
	row, err := f.db.GetReviewStatus(context.Background(), 42, 7)
	if err == nil && row.State == reviewStatusFailed {
		t.Fatalf("cancelled run settled as %q, want cancelled or no row of its own", row.State)
	}
}

// While the generation is still current, the same prepare failure keeps its
// warning, and the class tells which step failed instead of only "internal".
func TestRunReviewPrepareFailureWithCurrentGenerationKeepsWarningWithClass(t *testing.T) {
	f, job, buf := prepareFailureFixture(t, false)

	if err := f.service.RunReview(context.Background(), job); err == nil {
		t.Fatal("RunReview succeeded despite the prepare failure")
	}
	out := buf.String()
	for _, want := range []string{
		"level=WARN", "review run exhausted its retry budget", "stage=prepare", "error_class=prepare_head_mismatch",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "error_class=internal") {
		t.Fatalf("prepare failure is still reported as internal:\n%s", out)
	}
	if strings.Contains(out, prepareMismatchHead) {
		t.Fatalf("log leaks the raw error:\n%s", out)
	}
}

// A run that reaches its permanent-failure path because a newer generation or
// a cancel already owns the merge request is not a failure to warn about.
func TestRunReviewSupersededRunDoesNotLogPermanentFailure(t *testing.T) {
	f := newReviewFixture(t, reviewTestHead)
	var buf bytes.Buffer
	f.service.logger = slog.New(slog.NewTextHandler(&buf, nil))
	job := f.seedReview(t, "job-superseded-before-run")
	f.seedCancel(t, "cancel-before-run")

	err := f.service.RunReview(context.Background(), job)
	if !IsPermanentJob(err) {
		t.Fatalf("RunReview error = %v, want a permanent settle", err)
	}
	out := buf.String()
	if strings.Contains(out, "level=WARN") || strings.Contains(out, "failed permanently") {
		t.Fatalf("a superseded run logged a failure:\n%s", out)
	}
	if !strings.Contains(out, "review run no longer current") {
		t.Fatalf("log lacks the no-longer-current line:\n%s", out)
	}
}

// The permanent-failure path (not only the exhausted-retry path) must treat a
// prepare failure after a cancel the same way.
func TestRunReviewPermanentPrepareFailureAfterCancelIsNotAWarning(t *testing.T) {
	f, job, buf := prepareFailureFixture(t, true)
	job.Attempts = 1
	f.git.onFetch = func() error {
		f.seedCancel(t, "cancel-during-prepare")
		return PermanentJob(errors.New("fetch rejected"))
	}

	err := f.service.RunReview(context.Background(), job)
	if !IsPermanentJob(err) {
		t.Fatalf("RunReview error = %v, want permanent", err)
	}
	out := buf.String()
	if strings.Contains(out, "level=WARN") || strings.Contains(out, "failed permanently") {
		t.Fatalf("a cancelled run logged a failure:\n%s", out)
	}
	for _, want := range []string{"review run no longer current", "reason=cancelled", "stage=prepare"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log lacks %q:\n%s", want, out)
		}
	}
	if row, err := f.db.GetReviewStatus(context.Background(), 42, 7); err == nil && row.State == reviewStatusFailed {
		t.Fatalf("cancelled run settled as %q", row.State)
	}
}

// With the generation still current, a permanent prepare failure keeps its
// warning and settles as failed.
func TestRunReviewPermanentPrepareFailureWithCurrentGenerationStillWarns(t *testing.T) {
	f, job, buf := prepareFailureFixture(t, false)
	job.Attempts = 1
	f.git.onFetch = func() error { return PermanentJob(errors.New("fetch rejected")) }

	if err := f.service.RunReview(context.Background(), job); !IsPermanentJob(err) {
		t.Fatalf("RunReview error = %v, want permanent", err)
	}
	out := buf.String()
	for _, want := range []string{"level=WARN", "review run failed permanently", "stage=prepare"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log lacks %q:\n%s", want, out)
		}
	}
	row, err := f.db.GetReviewStatus(context.Background(), 42, 7)
	if err != nil || row.State != reviewStatusFailed {
		t.Fatalf("status = %+v, %v; want failed", row, err)
	}
}
