package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LeXwDeX/tribunal/internal/errclass"
	"github.com/LeXwDeX/tribunal/internal/gitlab"
	"github.com/LeXwDeX/tribunal/internal/jobs"
	"github.com/LeXwDeX/tribunal/internal/review"
	"github.com/LeXwDeX/tribunal/internal/store"
	"github.com/LeXwDeX/tribunal/internal/store/sqlite"
	"github.com/LeXwDeX/tribunal/internal/workspace"
	"github.com/LeXwDeX/tribunal/pkg/dag"
)

// setReviewStatus records the desired status note. A failure here never
// changes the review verdict; the durable row and reconciliation retry it.
func (s *ReviewService) setReviewStatus(ctx context.Context, projectID, mrIID, generation int64, attempt int, head, profile, state, detail string) {
	if generation <= 0 {
		return
	}
	if _, err := s.store.SetReviewStatus(ctx, store.ReviewStatusGoal{
		ProjectID:  projectID,
		MRIID:      mrIID,
		Generation: generation,
		Attempt:    attempt,
		HeadSHA:    head,
		Profile:    profile,
		State:      state,
		Detail:     detail,
	}); err != nil && !errors.Is(err, store.ErrSuperseded) {
		s.logger.Warn("review status goal write failed", "project_id", projectID,
			"mr_iid", mrIID, "generation", generation, "error_class", errclass.Of(err))
	}
}

// setReviewReaction records the desired reaction for one source note.
func (s *ReviewService) setReviewReaction(ctx context.Context, projectID, mrIID, noteID, generation int64, desired string) {
	if noteID <= 0 || generation <= 0 {
		return
	}
	if _, err := s.store.SetReviewReaction(ctx, store.ReviewReactionGoal{
		ProjectID:  projectID,
		MRIID:      mrIID,
		NoteID:     noteID,
		Generation: generation,
		Desired:    desired,
	}); err != nil && !errors.Is(err, store.ErrSuperseded) {
		s.logger.Warn("review reaction goal write failed", "project_id", projectID,
			"mr_iid", mrIID, "note_id", noteID, "error_class", errclass.Of(err))
	}
}

func (s *ReviewService) settleReviewStatus(ctx context.Context, projectID, mrIID, generation int64, attempt int, head, profile, state, detail string, noteID int64, reaction string) {
	s.setReviewStatus(ctx, projectID, mrIID, generation, attempt, head, profile, state, detail)
	if noteID > 0 {
		if reaction == "" {
			reaction = reviewAwardNone
		}
		s.setReviewReaction(ctx, projectID, mrIID, noteID, generation, reaction)
	}
}

// estimateReviewMinutes returns a coarse product estimate. A query failure
// keeps the default; it never fails a review or a status job.
func (s *ReviewService) estimateReviewMinutes(ctx context.Context, projectID int64, profile string) int {
	const (
		defaultMinutes = 5
		minMinutes     = 1
		maxMinutes     = 30
	)
	profile = strings.TrimSpace(profile)
	if profile == "" {
		profile = "default"
	}
	durations, err := s.store.RecentReviewDurations(ctx, projectID, profile, s.now().UTC().Add(-30*24*time.Hour), 20)
	if err != nil {
		s.logger.Warn("review estimate query failed", "project_id", projectID, "error_class", errclass.Of(err))
		return defaultMinutes
	}
	if len(durations) == 0 {
		return defaultMinutes
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	median := durations[len(durations)/2]
	if len(durations)%2 == 0 {
		median = (durations[len(durations)/2-1] + durations[len(durations)/2]) / 2
	}
	minutes := int((median + time.Minute - 1) / time.Minute)
	if minutes < minMinutes {
		minutes = minMinutes
	}
	if minutes > maxMinutes {
		minutes = maxMinutes
	}
	return minutes
}

type reviewSideEffectPayload struct {
	ProjectID int64 `json:"project_id"`
	MRIID     int64 `json:"mr_iid"`
	NoteID    int64 `json:"note_id,omitempty"`
}

func decodeReviewSideEffectPayload(raw json.RawMessage, wantNote bool) (reviewSideEffectPayload, error) {
	var payload reviewSideEffectPayload
	if err := decodeReviewPayload(raw, &payload); err != nil {
		return payload, err
	}
	if payload.ProjectID <= 0 || payload.MRIID <= 0 {
		return payload, PermanentJob(fmt.Errorf("invalid review side-effect payload"))
	}
	if wantNote && payload.NoteID <= 0 {
		return payload, PermanentJob(fmt.Errorf("invalid review.reaction payload"))
	}
	return payload, nil
}

// RunStatusJob publishes one durable status row. The row version is a CAS: a
// newer desired state written while GitLab was called stays pending for its
// own job and reconciliation.
func (s *ReviewService) RunStatusJob(ctx context.Context, job *jobs.Job) error {
	payload, err := decodeReviewSideEffectPayload(job.Payload, false)
	if err != nil {
		return err
	}
	ws := s.workspace.Get(payload.ProjectID)
	if ws == nil {
		return PermanentJob(fmt.Errorf("workspace is unavailable"))
	}
	unlock, err := ws.RLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	mrLocks := mrLockRegistry(s.mrLocks)
	statusUnlock, err := mrLocks.lock(ctx, reviewMRLockKey(payload.ProjectID, payload.MRIID))
	if err != nil {
		return err
	}
	defer statusUnlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, err = bindOutbound(ctx, ws)
	if err != nil {
		return err
	}
	if err := consumerJobExists(ctx, s.store, job, "review.status", payload.ProjectID); err != nil {
		return err
	}
	row, err := s.store.GetReviewStatus(ctx, payload.ProjectID, payload.MRIID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	selfHeal := false
	if row.AppliedVersion >= row.Version {
		if row.LastError != "" {
			return nil
		}
		// Cancelled merge requests stop status re-verification (#459).
		if row.State == reviewStatusCancelled {
			return nil
		}
		// Only terminal rows are self-healed. An applied active row is stable;
		// the unfinished-row reconciliation owns a stalled review.
		if !terminalReviewStatus(row.State) {
			return nil
		}
		// A successful applied row is only revisited by the low-frequency
		// self-heal scan. Short-circuit locally so a duplicate or stale queue
		// row cannot decrypt a token or call GitLab.
		if !row.LastVerifiedAt.IsZero() && s.now().UTC().Sub(row.LastVerifiedAt) < reviewStatusSelfHealInterval {
			return nil
		}
		selfHeal = true
	}
	project, token, err := s.projectToken(ctx, row.ProjectID)
	if err != nil {
		// A disabled project keeps the row pending; reconciliation resumes it
		// after the project is enabled again.
		return err
	}
	control, err := s.store.GetReviewControl(ctx, row.ProjectID, row.MRIID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// No successor generation exists to settle this note; leaving the
			// visible phase at running would strand it forever (#475).
			return s.settleTerminalStatusVisit(ctx, ws, row, project.ID, token, "review control is missing", selfHeal)
		}
		return err
	}
	if control.Generation != row.Generation {
		// A newer generation owns the merge request and writes its own note.
		return s.settleStatusVisit(ctx, row, selfHeal, 0, "", "review superseded")
	}
	if row.HeadSHA != "" && !strings.EqualFold(control.HeadSHA, row.HeadSHA) {
		// Same generation but a moved head can never publish; terminate the
		// note rather than retrying a doomed write (#475).
		return s.settleTerminalStatusVisit(ctx, ws, row, project.ID, token, "review superseded", selfHeal)
	}
	if control.Cancelled && row.State != reviewStatusCancelled && row.State != reviewStatusStale {
		return s.settleCancelledStatusVisit(ctx, ws, row, project.ID, token, selfHeal)
	}
	if s.status == nil {
		return errors.New("app: status reporter is not configured")
	}
	update := reviewStatusUpdate{
		State:      row.State,
		Detail:     row.Detail,
		HeadSHA:    row.HeadSHA,
		Generation: row.Generation,
		// Rows written before the merged note (#451) have no final body and
		// keep updating their legacy status note; their published summary is a
		// different note this writer must never take over (#453).
		LegacyMarker: !row.FinalBodyReady,
		// Once the merged note carries the published body, remove the bot's
		// legacy status note so the MR keeps exactly one review note (#475).
		CleanupLegacy: row.FinalBodyReady,
	}
	if row.FinalBodyReady {
		update.FinalBody = row.FinalBody
	}
	switch row.State {
	case reviewStatusQueued, reviewStatusRunning, reviewStatusPublishing:
		update.EstimateMinutes = s.estimateReviewMinutes(ctx, row.ProjectID, row.Profile)
	}
	reporter := *s.status
	reporter.outbound = outboundSender(ws)
	reporter.durable = true
	noteID, hash, legacy, err := reporter.writeStatus(ctx, project.ID, row.MRIID, token, update)
	if err != nil {
		if errors.Is(err, workspace.ErrOutboundInvalidated) {
			return err
		}
		if reviewSideEffectRetryable(err) {
			return err
		}
		s.noteSideEffectFailure(ctx, row.ProjectID, row.MRIID, row.Generation, err)
		return s.settleStatusFailure(ctx, row, selfHeal, err)
	}
	return s.settleStatusWrite(ctx, ws, row, project.ID, token, noteID, hash, legacy, "", selfHeal)
}

// settleTerminalStatusVisit writes a terminal note for a row whose control is
// unusable (missing or moved head) and records the visit as applied. When the
// row is already terminal its own state is preserved; otherwise the note shows
// a superseded/stale terminal phase (#475).
func (s *ReviewService) settleTerminalStatusVisit(ctx context.Context, ws *workspace.Workspace, row *store.ReviewStatus, projectID int64, token, reason string, selfHeal bool) error {
	state, detail := reviewStatusStale, reason
	if terminalReviewStatus(row.State) {
		state, detail = row.State, row.Detail
	}
	return s.writeTerminalStatusVisit(ctx, ws, row, projectID, token, state, detail, reason, selfHeal)
}

// settleCancelledStatusVisit persists the cancelled state for the current
// generation and writes its terminal note. A newer generation keeps ownership
// and skips the write (#475).
func (s *ReviewService) settleCancelledStatusVisit(ctx context.Context, ws *workspace.Workspace, row *store.ReviewStatus, projectID int64, token string, selfHeal bool) error {
	written, err := s.store.SetReviewStatus(ctx, store.ReviewStatusGoal{
		ProjectID: row.ProjectID, MRIID: row.MRIID, Generation: row.Generation,
		Attempt: row.Attempt, HeadSHA: row.HeadSHA, Profile: row.Profile,
		State: reviewStatusCancelled, Detail: "review cancelled", PreserveFinalBody: true,
	})
	if errors.Is(err, store.ErrSuperseded) || (err == nil && !written) {
		return s.settleStatusVisit(ctx, row, selfHeal, 0, "", "review cancelled")
	}
	if err != nil {
		return err
	}
	// Re-read only to pick up the version this write created and the body that
	// PreserveFinalBody kept. A generation bump can land between the write and
	// this read (webhook ingress no longer holds the MR lock), so adopt the row
	// only when it still belongs to this generation. Otherwise the original row
	// stays the settlement target: the successor's queued row must never be
	// written as cancelled or marked applied by an older generation (#475).
	if current, err := s.store.GetReviewStatus(ctx, row.ProjectID, row.MRIID); err == nil && current != nil &&
		current.Generation == row.Generation && strings.EqualFold(current.HeadSHA, row.HeadSHA) {
		row = current
	}
	return s.writeTerminalStatusVisit(ctx, ws, row, projectID, token, reviewStatusCancelled, "review cancelled", "", selfHeal)
}

// settleFailedStatusVisit persists the terminal failed state and writes its
// note. The durable goal is written before GitLab is called, so a transient
// note failure leaves the row pending for its queued status job instead of
// keeping the MR at running (#485).
func (s *ReviewService) settleFailedStatusVisit(ctx context.Context, ws *workspace.Workspace, row *store.ReviewStatus, projectID int64, token, detail string) error {
	written, err := s.store.SetReviewStatus(ctx, store.ReviewStatusGoal{
		ProjectID: row.ProjectID, MRIID: row.MRIID, Generation: row.Generation,
		Attempt: row.Attempt, HeadSHA: row.HeadSHA, Profile: row.Profile,
		State: reviewStatusFailed, Detail: detail,
	})
	if errors.Is(err, store.ErrSuperseded) {
		return nil
	}
	if err != nil {
		return err
	}
	if !written {
		// A terminal state or a higher attempt already owns this row.
		return nil
	}
	// Re-read only to pick up the version this write created. The real fence
	// is the control check inside the write transaction plus the applied
	// version CAS; webhook ingress can advance the generation without the
	// shared per-MR lock (for example when repo config is disabled).
	current, err := s.store.GetReviewStatus(ctx, row.ProjectID, row.MRIID)
	if err != nil {
		return err
	}
	if current.Generation != row.Generation || !strings.EqualFold(current.HeadSHA, row.HeadSHA) ||
		current.State != reviewStatusFailed {
		return nil
	}
	if ws == nil || token == "" || s.status == nil {
		// The queued status job writes the note once the credential is usable.
		return nil
	}
	return s.writeTerminalStatusVisit(ctx, ws, current, projectID, token, reviewStatusFailed, detail, "", false)
}

// writeTerminalStatusVisit renders and writes one terminal note, then records
// the visit. Transient upstream errors stay retryable; terminal ones settle the
// row with a bounded reason.
func (s *ReviewService) writeTerminalStatusVisit(ctx context.Context, ws *workspace.Workspace, row *store.ReviewStatus, projectID int64, token, state, detail, reason string, selfHeal bool) error {
	if s.status == nil {
		return errors.New("app: status reporter is not configured")
	}
	// The row is the durable display record: a terminal row that already
	// carries a detail keeps it, so the note and the recovery/reconcile writes
	// agree (#497).
	detail = terminalStatusDetail(row, state, detail)
	update := reviewStatusUpdate{
		State:      state,
		Detail:     detail,
		HeadSHA:    row.HeadSHA,
		Generation: row.Generation,
		// A row without a final body predates the merged note (#451): its
		// published summary is a separate note and its lifecycle lives in the
		// legacy status note this writer must keep updating (#453, #475).
		LegacyMarker: !row.FinalBodyReady,
		// Only a row that owns the merged note may remove the legacy note.
		CleanupLegacy: row.FinalBodyReady,
	}
	if row.FinalBodyReady {
		update.FinalBody = row.FinalBody
	}
	reporter := *s.status
	reporter.outbound = outboundSender(ws)
	reporter.durable = true
	noteID, hash, legacy, err := reporter.writeStatus(ctx, projectID, row.MRIID, token, update)
	if err != nil {
		if errors.Is(err, workspace.ErrOutboundInvalidated) {
			return err
		}
		if reviewSideEffectRetryable(err) {
			return err
		}
		s.noteSideEffectFailure(ctx, row.ProjectID, row.MRIID, row.Generation, err)
		return s.settleStatusFailure(ctx, row, selfHeal, err)
	}
	return s.settleStatusWrite(ctx, ws, row, projectID, token, noteID, hash, legacy, reason, selfHeal)
}

// settleStatusWrite records the merged note id before removing the legacy note
// and only then settles the visit. The order closes the permalink window: the
// durable note id never names a deleted legacy note (#497). A failed delete
// keeps the legacy note and leaves the applied version behind, so the next
// visit retries the cleanup.
func (s *ReviewService) settleStatusWrite(ctx context.Context, ws *workspace.Workspace, row *store.ReviewStatus, projectID int64, token string, noteID int64, bodyHash string, legacyNoteIDs []int64, reason string, selfHeal bool) error {
	if len(legacyNoteIDs) == 0 {
		return s.settleStatusVisit(ctx, row, selfHeal, noteID, bodyHash, reason)
	}
	if selfHeal {
		if err := s.markStatusVerified(ctx, row, noteID, bodyHash, reason); err != nil {
			return err
		}
	} else if err := s.recordStatusNoteID(ctx, row, noteID, bodyHash); err != nil {
		return err
	}
	reporter := *s.status
	reporter.outbound = outboundSender(ws)
	if err := reporter.deleteLegacyStatusNotes(ctx, projectID, row.MRIID, token, legacyNoteIDs); err != nil {
		if errors.Is(err, workspace.ErrOutboundInvalidated) || reviewSideEffectRetryable(err) {
			return err
		}
		// A permanent delete failure keeps the legacy note and settles the
		// receipt path with the bounded reason; note_id is already recorded.
		s.noteSideEffectFailure(ctx, row.ProjectID, row.MRIID, row.Generation, err)
		return s.settleStatusFailure(ctx, row, selfHeal, err)
	}
	if selfHeal {
		return nil
	}
	return s.markStatusApplied(ctx, row, noteID, bodyHash, reason)
}

// terminalStatusDetail keeps the row's own detail when the row already holds
// the state being rendered; otherwise the caller's reason is the only source.
func terminalStatusDetail(row *store.ReviewStatus, state, detail string) string {
	if row != nil && row.State == state && strings.TrimSpace(row.Detail) != "" {
		return row.Detail
	}
	return detail
}

// settleStatusVisit records the outcome of one status write. The normal path
// fences the applied version; a self-heal visit only advances the verification
// clock, because the desired version was already applied and a newer version
// must never be stamped by an older check (#459).
func (s *ReviewService) settleStatusVisit(ctx context.Context, row *store.ReviewStatus, selfHeal bool, noteID int64, bodyHash, reason string) error {
	if selfHeal {
		return s.markStatusVerified(ctx, row, noteID, bodyHash, reason)
	}
	return s.markStatusApplied(ctx, row, noteID, bodyHash, reason)
}

// settleStatusFailure records a terminal upstream failure of one status visit.
// A self-heal visit normally only advances the verification clock, so the next
// attempt happens after the interval. A missing target (404) never recovers on
// its own, so the row is settled with the bounded reason instead: it leaves the
// self-heal set and warns once. A new desired version reopens it (#678).
func (s *ReviewService) settleStatusFailure(ctx context.Context, row *store.ReviewStatus, selfHeal bool, err error) error {
	reason := reviewSideEffectReason(err)
	if selfHeal && gitlab.IsNotFound(err) {
		if s.logger != nil {
			s.logger.Warn("review status self-heal target not found", "project_id", row.ProjectID,
				"mr_iid", row.MRIID, "generation", row.Generation, "error_class", "not_found")
		}
		return s.markStatusApplied(ctx, row, 0, "", reason)
	}
	return s.settleStatusVisit(ctx, row, selfHeal, 0, "", reason)
}

func (s *ReviewService) markStatusVerified(ctx context.Context, row *store.ReviewStatus, noteID int64, bodyHash, reason string) error {
	store, ok := s.store.(reviewStatusSelfHealStore)
	if !ok {
		return nil
	}
	if reason != "" && s.logger != nil {
		s.logger.Warn("review status self-heal failed", "project_id", row.ProjectID,
			"mr_iid", row.MRIID, "generation", row.Generation)
	}
	if err := store.MarkReviewStatusVerified(ctx, row.ProjectID, row.MRIID, int64(row.Version), noteID, bodyHash, s.now().UTC()); err != nil {
		return fmt.Errorf("app: mark review status verified: %w", err)
	}
	return nil
}

// recordStatusNoteID writes the remote note id without advancing the applied
// version. It runs before the legacy note is deleted so the receipt never
// points at a deleted note; a test double without the surface falls back to
// the applied write, which records the same id (#497).
func (s *ReviewService) recordStatusNoteID(ctx context.Context, row *store.ReviewStatus, noteID int64, bodyHash string) error {
	writer, ok := s.store.(reviewStatusNoteIDStore)
	if !ok {
		return nil
	}
	if err := writer.RecordReviewStatusNoteID(ctx, row.ProjectID, row.MRIID, int64(row.Version), noteID, bodyHash); err != nil {
		return fmt.Errorf("app: record review status note id: %w", err)
	}
	return nil
}

func (s *ReviewService) markStatusApplied(ctx context.Context, row *store.ReviewStatus, noteID int64, bodyHash, reason string) error {
	err := s.store.MarkReviewStatusApplied(ctx, row.ProjectID, row.MRIID, int64(row.Version), noteID, bodyHash, reason)
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("app: mark review status applied: %w", err)
	}
	return nil
}

// RunReactionJob publishes one durable reaction row. Only the bot's own awards
// are changed; a stale generation may remove its own eyes but never publishes
// a success or failure over a newer review.
func (s *ReviewService) RunReactionJob(ctx context.Context, job *jobs.Job) error {
	payload, err := decodeReviewSideEffectPayload(job.Payload, true)
	if err != nil {
		return err
	}
	ws := s.workspace.Get(payload.ProjectID)
	if ws == nil {
		return PermanentJob(fmt.Errorf("workspace is unavailable"))
	}
	unlock, err := ws.RLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	ctx, err = bindOutbound(ctx, ws)
	if err != nil {
		return err
	}
	if err := consumerJobExists(ctx, s.store, job, "review.reaction", payload.ProjectID); err != nil {
		return err
	}
	row, err := s.store.GetReviewReaction(ctx, payload.ProjectID, payload.MRIID, payload.NoteID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	if row.AppliedVersion >= row.Version {
		return nil
	}
	project, token, err := s.projectToken(ctx, row.ProjectID)
	if err != nil {
		return err
	}
	control, err := s.store.GetReviewControl(ctx, row.ProjectID, row.MRIID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return s.markReactionApplied(ctx, row, "review control is missing")
		}
		return err
	}
	if row.Desired != reviewAwardNone {
		if control.Generation != row.Generation {
			return s.markReactionApplied(ctx, row, "generation superseded")
		}
		if control.Cancelled {
			return s.markReactionApplied(ctx, row, "review cancelled")
		}
	}
	if s.status == nil {
		return errors.New("app: status reporter is not configured")
	}
	reporter := *s.status
	reporter.outbound = outboundSender(ws)
	err = reporter.applyReaction(ctx, project.ID, row.MRIID, token, row.NoteID, row.Desired)
	if err != nil {
		if errors.Is(err, workspace.ErrOutboundInvalidated) {
			return err
		}
		if errors.Is(err, errReactionNoteGone) {
			return s.markReactionApplied(ctx, row, "note not found")
		}
		if reviewSideEffectRetryable(err) {
			return err
		}
		s.noteSideEffectFailure(ctx, row.ProjectID, row.MRIID, row.Generation, err)
		return s.markReactionApplied(ctx, row, reviewSideEffectReason(err))
	}
	return s.markReactionApplied(ctx, row, "")
}

func (s *ReviewService) markReactionApplied(ctx context.Context, row *store.ReviewReaction, reason string) error {
	err := s.store.MarkReviewReactionApplied(ctx, row.ProjectID, row.MRIID, row.NoteID, int64(row.Version), reason)
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("app: mark review reaction applied: %w", err)
	}
	return nil
}

// reviewSideEffectRetryable separates a transient upstream failure from a
// terminal one. Transport, timeout, 5xx and 429 retry; authentication,
// permission, missing resource and validation errors settle the row.
func reviewSideEffectRetryable(err error) bool {
	if err == nil || errors.Is(err, errReactionNoteGone) {
		return false
	}
	switch gitlab.StatusOf(err) {
	case 401, 403, 404, 422:
		return false
	}
	return true
}

// reviewSideEffectReason separates the stored reason from the sanitized text.
// A rejected credential keeps the store's marker prefix so the status row can
// be reopened once the credential works again; every other terminal failure
// stays settled (#459).
func reviewSideEffectReason(err error) string {
	if err == nil {
		return ""
	}
	detail := truncateRunes(sanitizeStatusDetail(err.Error()), 300)
	if tokenRejected(err) {
		detail = store.ReviewStatusCredentialError + ": " + truncateRunes(sanitizeStatusDetail(err.Error()), 260)
	}
	return detail
}

// noteSideEffectFailure records a terminal side-effect failure. A rejected
// credential is logged as a warning and recorded in the credential health
// snapshot: the row is settled because retrying the same token cannot help,
// but the rejection must not stay silent, and the console must show which
// credential is unusable before the next review.
func (s *ReviewService) noteSideEffectFailure(ctx context.Context, projectID, mrIID, generation int64, err error) {
	if err == nil || !tokenRejected(err) {
		return
	}
	shared := s.usesSharedCredential(ctx, projectID)
	status := gitlab.StatusOf(err)
	if s.logger != nil {
		s.logger.Warn("gitlab credential rejected during review side effect",
			"project_id", projectID, "mr_iid", mrIID, "generation", generation,
			"credential_source", credentialRecordSource(projectID, shared),
			"http_status", status, "error_class", errclass.Of(err))
	}
	if s.credentials != nil {
		s.credentials.RecordRejection(projectID, shared, tokenRejectedHealthMessage(status, shared))
	}
	// The project console health is the durable per-project flag; a shared
	// rejection is platform-wide and stays out of it.
	if !shared {
		s.markProjectTokenRejected(ctx, projectID, status)
	}
}

// usesSharedCredential reports whether the project's credential is the
// instance-wide bot. A project row that cannot be read keeps the project
// source: the caller still knows which project failed.
func (s *ReviewService) usesSharedCredential(ctx context.Context, projectID int64) bool {
	project, err := s.store.GetProject(ctx, projectID)
	if err != nil || project == nil {
		return false
	}
	return s.tokens.UsesShared(project)
}

// settleCancellation records the terminal cancel status and removes the
// cancel/source eyes. If a newer run already owns the MR the generation fence
// rejects the status write; removing the old note's eyes is still safe.
func (s *ReviewService) settleCancellation(ctx context.Context, payload reviewCancelPayload) {
	if payload.Generation <= 0 {
		return
	}
	s.setReviewStatus(ctx, payload.ProjectID, payload.MRIID, payload.Generation, 0,
		"", "", reviewStatusCancelled, "review cancelled")
	s.setReviewReaction(ctx, payload.ProjectID, payload.MRIID, payload.NoteID, payload.Generation, reviewAwardNone)
	if _, err := s.store.ClearReviewReactionsForGeneration(ctx, payload.ProjectID, payload.MRIID, payload.Generation); err != nil {
		s.logger.Warn("review cancel reaction cleanup failed", "project_id", payload.ProjectID,
			"mr_iid", payload.MRIID, "generation", payload.Generation, "error_class", errclass.Of(err))
	}
}

// publicationRetryInterval bounds how often the periodic scan retries one
// pending publication. A retryable upstream error records its attempt in the
// dossier update time, so a persistent failure costs at most one status and
// reaction flip per interval instead of one per reconcile tick (#510).
const publicationRetryInterval = 15 * time.Minute

// ReconcileSideEffects re-enqueues pending durable writes and settles work
// that no live job can finish. It never re-runs a model.
func (s *ReviewService) ReconcileSideEffects(ctx context.Context) error {
	var errs []error
	if err := s.reconcilePendingPublications(ctx); err != nil {
		errs = append(errs, err)
	}
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, project := range projects {
		ws := s.workspace.Get(project.ID)
		if ws == nil {
			continue
		}
		unlock, err := ws.RLock(ctx)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		// All rows are enumerated again under the lock. A status can exist
		// before a workflow and has no non-reusable registration identity.
		err = s.reconcileProjectSideEffects(ctx, project.ID)
		unlock()
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// reconcilePendingPublications retries terminal workflows whose publication
// state is still pending, so a review exhausted by a short GitLab outage is
// not stranded until the next restart (#510). An unknown discussion outcome
// keeps its own bounded terminal-age path, permanent failures never select a
// pending row, and the dossier update time enforces the retry backoff.
func (s *ReviewService) reconcilePendingPublications(ctx context.Context) error {
	if s.publisher == nil {
		return nil
	}
	now := s.now().UTC()
	var errs []error
	for _, status := range []string{string(dag.WorkflowCompleted), string(dag.WorkflowFailed)} {
		cursor := ""
		for {
			if err := ctx.Err(); err != nil {
				return errors.Join(append(errs, err)...)
			}
			workflows, next, err := s.store.ListWorkflows(ctx, store.WorkflowFilter{
				Kind: "review", Status: status, PublicationState: store.WorkflowPublicationPending,
			}, cursor, 50)
			if err != nil {
				errs = append(errs, err)
				break
			}
			for _, workflow := range workflows {
				if err := ctx.Err(); err != nil {
					return errors.Join(append(errs, err)...)
				}
				dossier, err := s.store.GetWorkflowDossier(ctx, workflow.ID)
				if errors.Is(err, store.ErrNotFound) {
					continue
				}
				if err != nil {
					errs = append(errs, err)
					continue
				}
				if dossier == nil || dossier.PublicationState != store.WorkflowPublicationPending ||
					dossier.PublicationError == publicationUnknownReason {
					continue
				}
				if !dossier.UpdatedAt.IsZero() && now.Sub(dossier.UpdatedAt) < publicationRetryInterval {
					continue
				}
				item := store.PendingPublication{WorkflowID: workflow.ID, JobID: dossier.JobID,
					ProjectID: workflow.ProjectID, HeadSHA: workflow.HeadSHA,
					Generation: dossier.Generation, Status: workflow.Status, UpdatedAt: dossier.UpdatedAt}
				if workflow.MRIID != nil {
					item.MRIID = *workflow.MRIID
				}
				if _, err := s.publishPendingItem(ctx, item); err != nil {
					errs = append(errs, err)
				}
			}
			if next == "" || next == cursor {
				break
			}
			cursor = next
		}
	}
	return errors.Join(errs...)
}

// reviewStatusSelfHealStore is the optional low-frequency status surface. A
// test double that predates it simply has no self-heal scan.
type reviewStatusSelfHealStore interface {
	ListAppliedReviewStatusesForSelfHeal(ctx context.Context, projectID, afterMRIID int64, verifiedBefore time.Time) ([]store.ReviewStatus, error)
	MarkReviewStatusVerified(ctx context.Context, projectID, mrIID, version, noteID int64, bodyHash string, verifiedAt time.Time) error
}

// reviewStatusNoteIDStore records the remote note id before legacy cleanup
// without advancing the applied version. A store without it keeps the applied
// write as the only receipt.
type reviewStatusNoteIDStore interface {
	RecordReviewStatusNoteID(ctx context.Context, projectID, mrIID, version, noteID int64, bodyHash string) error
}

// ReconcileAppliedStatuses runs the low-frequency self-heal scan: applied,
// error-free, non-cancelled terminal rows that were not verified recently are
// enqueued once more. It never re-runs a model and never touches a row whose
// verification is still fresh (#459).
func (s *ReviewService) ReconcileAppliedStatuses(ctx context.Context) error {
	store, ok := s.store.(reviewStatusSelfHealStore)
	if !ok {
		return nil
	}
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return err
	}
	cutoff := s.now().UTC().Add(-reviewStatusSelfHealInterval)
	var errs []error
	for _, project := range projects {
		if !project.Enabled {
			continue
		}
		after := int64(0)
		for page := 0; page < reviewStatusSelfHealPages; page++ {
			if err := ctx.Err(); err != nil {
				return errors.Join(append(errs, err)...)
			}
			rows, err := store.ListAppliedReviewStatusesForSelfHeal(ctx, project.ID, after, cutoff)
			if err != nil {
				errs = append(errs, err)
				break
			}
			for _, row := range rows {
				if err := s.enqueueReviewSideEffectJob(ctx, "review.status",
					"review.status:"+itoa(row.ProjectID)+":"+itoa(row.MRIID), map[string]any{
						"project_id": row.ProjectID, "mr_iid": row.MRIID,
					}); err != nil {
					errs = append(errs, err)
				}
			}
			if len(rows) < reviewStatusSelfHealPageSize {
				break
			}
			after = rows[len(rows)-1].MRIID
		}
	}
	return errors.Join(errs...)
}

func (s *ReviewService) reconcileProjectSideEffects(ctx context.Context, projectID int64) error {
	unlock, err := s.reconcileLocks.lock(ctx, itoa(projectID))
	if err != nil {
		return err
	}
	defer unlock()
	var errs []error
	now := s.now().UTC()
	if err := s.enqueueStatusVerification(ctx, projectID); err != nil {
		errs = append(errs, err)
	}

	reactions, err := sideEffectPage(s, projectID, "pending-reaction", func(c sideEffectCursor) ([]store.ReviewReaction, error) {
		return s.store.ListProjectPendingReviewReactions(ctx, projectID, c.mr, c.note)
	}, func(r store.ReviewReaction) sideEffectCursor { return sideEffectCursor{r.MRIID, r.NoteID} })
	if err != nil {
		errs = append(errs, err)
	}
	for _, row := range reactions {
		if row.ProjectID != projectID {
			continue
		}
		if err := s.enqueueReviewSideEffectJob(ctx, "review.reaction",
			"review.reaction:"+itoa(row.ProjectID)+":"+itoa(row.MRIID)+":"+itoa(row.NoteID), map[string]any{
				"project_id": row.ProjectID, "mr_iid": row.MRIID, "note_id": row.NoteID,
			}); err != nil {
			errs = append(errs, err)
		}
	}

	staleEyes, err := sideEffectPage(s, projectID, "stale-eyes", func(c sideEffectCursor) ([]store.ReviewReaction, error) {
		return s.store.ListProjectReviewReactionsByDesired(ctx, projectID, reviewAwardEyes, now.Add(-15*time.Minute), c.mr, c.note)
	}, func(r store.ReviewReaction) sideEffectCursor { return sideEffectCursor{r.MRIID, r.NoteID} })
	if err != nil {
		errs = append(errs, err)
	}
	for _, row := range staleEyes {
		if row.ProjectID != projectID {
			continue
		}
		active, err := s.store.HasActiveReviewJob(ctx, row.ProjectID, row.MRIID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if active {
			continue
		}
		if _, err := s.store.FindActiveReview(ctx, row.ProjectID, row.MRIID); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		if err := s.reconcileStaleEyes(ctx, row); err != nil && !errors.Is(err, store.ErrSuperseded) {
			errs = append(errs, err)
		}
	}

	unfinished, err := sideEffectPage(s, projectID, "unfinished", func(c sideEffectCursor) ([]store.ReviewStatus, error) {
		return s.store.ListProjectReviewStatusesByState(ctx, projectID, []string{reviewStatusRunning, reviewStatusPublishing}, now.Add(-2*time.Hour), c.mr)
	}, func(r store.ReviewStatus) sideEffectCursor { return sideEffectCursor{mr: r.MRIID} })
	if err != nil {
		errs = append(errs, err)
	}
	for _, row := range unfinished {
		if row.ProjectID != projectID {
			continue
		}
		active, err := s.store.HasActiveReviewJob(ctx, row.ProjectID, row.MRIID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if active {
			continue
		}
		if _, err := s.store.FindActiveReview(ctx, row.ProjectID, row.MRIID); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		// A completed or cancelled workflow is not "active", but declaring the
		// status failed would contradict a publication that already exists.
		// Recover its terminal state when the generation still matches.
		if wf, err := s.store.LatestReviewWorkflow(ctx, row.ProjectID, row.MRIID); err == nil {
			if err := s.reconcileTerminalReview(ctx, row, wf.ID); err != nil && !errors.Is(err, store.ErrSuperseded) {
				errs = append(errs, err)
			}
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		if _, err := s.store.SetReviewStatus(ctx, store.ReviewStatusGoal{
			ProjectID: row.ProjectID, MRIID: row.MRIID, Generation: row.Generation,
			Attempt: row.Attempt, HeadSHA: row.HeadSHA, Profile: row.Profile,
			State: reviewStatusFailed, Detail: "review worker ended without terminal status",
		}); err != nil && !errors.Is(err, store.ErrSuperseded) {
			errs = append(errs, err)
		}
	}

	queued, err := sideEffectPage(s, projectID, "queued", func(c sideEffectCursor) ([]store.ReviewStatus, error) {
		return s.store.ListProjectReviewStatusesByState(ctx, projectID, []string{reviewStatusQueued}, now.Add(time.Second), c.mr)
	}, func(r store.ReviewStatus) sideEffectCursor { return sideEffectCursor{mr: r.MRIID} })
	if err != nil {
		errs = append(errs, err)
	}
	for _, row := range queued {
		if row.ProjectID != projectID {
			continue
		}
		control, err := s.store.GetReviewControl(ctx, row.ProjectID, row.MRIID)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				errs = append(errs, err)
			}
			continue
		}
		if !control.Cancelled || control.Generation != row.Generation {
			continue
		}
		active, err := s.store.HasActiveReviewJob(ctx, row.ProjectID, row.MRIID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if active {
			continue
		}
		if _, err := s.store.SetReviewStatus(ctx, store.ReviewStatusGoal{
			ProjectID: row.ProjectID, MRIID: row.MRIID, Generation: row.Generation,
			Attempt: row.Attempt, HeadSHA: row.HeadSHA, Profile: row.Profile,
			State: reviewStatusCancelled, Detail: "review cancelled",
		}); err != nil && !errors.Is(err, store.ErrSuperseded) {
			errs = append(errs, err)
			continue
		}
		if _, err := s.store.ClearReviewReactionsForGeneration(ctx, row.ProjectID, row.MRIID, row.Generation); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type sideEffectCursor struct{ mr, note int64 }

// The caller serializes scans per project. Keyset pages also advance past
// rows that remain active or fail, so they cannot starve later MRs.
func sideEffectPage[T any](s *ReviewService, projectID int64, kind string, load func(sideEffectCursor) ([]T, error), position func(T) sideEffectCursor) ([]T, error) {
	const pageSize = 100
	key := itoa(projectID) + ":" + kind
	s.reconcileCursorMu.Lock()
	after := s.reconcileCursor[key]
	s.reconcileCursorMu.Unlock()
	rows, err := load(after)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 && after != (sideEffectCursor{}) {
		rows, err = load(sideEffectCursor{})
		if err != nil {
			return nil, err
		}
	}
	s.reconcileCursorMu.Lock()
	if s.reconcileCursor == nil {
		s.reconcileCursor = make(map[string]sideEffectCursor)
	}
	if len(rows) < pageSize {
		s.reconcileCursor[key] = sideEffectCursor{}
	} else {
		s.reconcileCursor[key] = position(rows[len(rows)-1])
	}
	s.reconcileCursorMu.Unlock()
	return rows, nil
}

// Scan in MR order and wrap at the end so a busy or failing row cannot starve
// later rows. The cursor is deliberately volatile: restart begins another pass.
func (s *ReviewService) enqueueStatusVerification(ctx context.Context, projectID int64) error {
	unlock, err := s.statusScanLocks.lock(ctx, itoa(projectID))
	if err != nil {
		return err
	}
	defer unlock()
	s.statusScanMu.Lock()
	after := s.statusScanCursor[projectID]
	s.statusScanMu.Unlock()
	rows, err := s.store.ListReviewStatusesForVerification(ctx, projectID, after)
	if err != nil {
		return err
	}
	if len(rows) == 0 && after != 0 {
		rows, err = s.store.ListReviewStatusesForVerification(ctx, projectID, 0)
		if err != nil {
			return err
		}
	}
	var errs []error
	for _, row := range rows {
		if err := s.enqueueReviewSideEffectJob(ctx, "review.status", "review.status:"+itoa(row.ProjectID)+":"+itoa(row.MRIID), map[string]any{
			"project_id": row.ProjectID, "mr_iid": row.MRIID,
		}); err != nil {
			errs = append(errs, err)
		}
	}
	s.statusScanMu.Lock()
	if s.statusScanCursor == nil {
		s.statusScanCursor = make(map[int64]int64)
	}
	if len(rows) < 100 {
		s.statusScanCursor[projectID] = 0
	} else {
		s.statusScanCursor[projectID] = rows[len(rows)-1].MRIID
	}
	s.statusScanMu.Unlock()
	return errors.Join(errs...)
}

func (s *ReviewService) reconcileStaleEyes(ctx context.Context, row store.ReviewReaction) error {
	wf, err := s.store.LatestReviewWorkflow(ctx, row.ProjectID, row.MRIID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if wf != nil && s.publisher != nil {
		unlock, err := s.lockPublicationOutcome(ctx, wf.ID)
		if err != nil {
			return err
		}
		defer unlock()
	}
	current, err := s.store.GetReviewReaction(ctx, row.ProjectID, row.MRIID, row.NoteID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.Generation != row.Generation || current.Version != row.Version || current.Desired != reviewAwardEyes {
		return nil
	}
	status, err := s.store.GetReviewStatus(ctx, row.ProjectID, row.MRIID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if wf != nil && status != nil && status.Generation == row.Generation && terminalReviewStatus(status.State) {
		if err := s.reconcileTerminalReviewLocked(ctx, *status, wf.ID); err != nil {
			return err
		}
		current, err = s.store.GetReviewReaction(ctx, row.ProjectID, row.MRIID, row.NoteID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.Generation != row.Generation || current.Version != row.Version || current.Desired != reviewAwardEyes {
			return nil
		}
	}
	_, err = s.store.SetReviewReaction(ctx, store.ReviewReactionGoal{
		ProjectID: row.ProjectID, MRIID: row.MRIID, NoteID: row.NoteID,
		Generation: row.Generation, Desired: store.ReviewReactionNone,
	})
	return err
}

func (s *ReviewService) reconcileTerminalReview(ctx context.Context, row store.ReviewStatus, workflowID string) error {
	if s.publisher != nil {
		unlock, err := s.lockPublicationOutcome(ctx, workflowID)
		if err != nil {
			return err
		}
		defer unlock()
	}
	return s.reconcileTerminalReviewLocked(ctx, row, workflowID)
}

func (s *ReviewService) reconcileTerminalReviewLocked(ctx context.Context, row store.ReviewStatus, workflowID string) error {
	current, err := s.store.GetReviewStatus(ctx, row.ProjectID, row.MRIID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.Version != row.Version || current.Generation != row.Generation || current.State != row.State {
		return nil
	}
	wf, err := s.store.LatestReviewWorkflow(ctx, row.ProjectID, row.MRIID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if wf == nil || wf.ID != workflowID {
		return nil
	}
	record, err := s.store.GetWorkflowDossier(ctx, workflowID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var dossier review.Dossier
	if err := json.Unmarshal(record.Data, &dossier); err != nil {
		return fmt.Errorf("app: decode recovery dossier: %w", err)
	}
	if record.Generation != row.Generation || !strings.EqualFold(dossier.DiffVersion.HeadSHA, row.HeadSHA) {
		return nil
	}
	if wf.Status == string(dag.WorkflowCompleted) && record.PublicationState == store.WorkflowPublicationPending {
		if row.State != reviewStatusPublishing {
			_, err := s.store.SetReviewStatus(ctx, store.ReviewStatusGoal{
				ProjectID: row.ProjectID, MRIID: row.MRIID, Generation: row.Generation,
				Attempt: row.Attempt, HeadSHA: row.HeadSHA, Profile: row.Profile, State: reviewStatusPublishing,
			})
			return err
		}
		return nil
	}
	var state, detail, reaction string
	switch wf.Status {
	case string(dag.WorkflowCompleted):
		state, reaction, detail = completedPublicationStatus(wf.Verdict, record.PublicationState)
		if state == "" {
			return nil
		}
	case string(dag.WorkflowFailed):
		state, reaction = reviewStatusFailed, reviewAwardFail
	case string(dag.WorkflowCancelled):
		state, reaction = reviewStatusCancelled, reviewAwardNone
	default:
		return nil
	}
	if row.State != state || row.Detail != detail {
		written, err := s.store.SetReviewStatus(ctx, store.ReviewStatusGoal{
			ProjectID: row.ProjectID, MRIID: row.MRIID, Generation: row.Generation,
			Attempt: row.Attempt, HeadSHA: row.HeadSHA, Profile: row.Profile, State: state, Detail: detail,
		})
		if err != nil || !written {
			return err
		}
	}
	if noteID := dossierNoteID(dossier); noteID > 0 {
		_, err = s.store.SetReviewReaction(ctx, store.ReviewReactionGoal{
			ProjectID: row.ProjectID, MRIID: row.MRIID, NoteID: noteID,
			Generation: row.Generation, Desired: reaction,
		})
	}
	return err
}

func (s *ReviewService) enqueueReviewSideEffectJob(ctx context.Context, kind, key string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, _, err := s.store.Enqueue(ctx, store.Job{
		Kind: kind, Key: key, Payload: raw, MaxAttempts: sqlite.ReviewSideEffectMaxAttempts,
	}); err != nil {
		return err
	}
	return nil
}

func (s *ReviewService) workflowVerdict(ctx context.Context, workflowID string) string {
	workflow, err := s.store.GetWorkflow(ctx, workflowID)
	if err != nil || workflow == nil {
		return ""
	}
	return workflow.Verdict
}

// workflowNoteID reads the command source note from the persisted dossier so a
// retried or recovered workflow can still settle its reaction.
func (s *ReviewService) workflowNoteID(ctx context.Context, workflowID string) int64 {
	if strings.TrimSpace(workflowID) == "" {
		return 0
	}
	record, err := s.store.GetWorkflowDossier(ctx, workflowID)
	if err != nil || len(record.Data) == 0 {
		return 0
	}
	var dossier review.Dossier
	if err := json.Unmarshal(record.Data, &dossier); err != nil {
		return 0
	}
	return dossierNoteID(dossier)
}

func dossierNoteID(dossier review.Dossier) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(dossier.Metadata["note_id"]), 10, 64)
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

func reviewStatusForVerdict(verdict string) (string, string) {
	switch verdict {
	case review.VerdictPass:
		return reviewStatusPass, reviewAwardPass
	case review.VerdictBlocking:
		return reviewStatusBlocking, reviewAwardFail
	default:
		return reviewStatusIncomplete, reviewAwardFail
	}
}

func completedPublicationStatus(verdict, publicationState string) (state, reaction, detail string) {
	switch publicationState {
	case store.WorkflowPublicationPublished:
		state, reaction = reviewStatusForVerdict(verdict)
	case store.WorkflowPublicationSkipped:
		state, reaction, detail = reviewStatusStale, reviewAwardNone, "review is no longer current"
	case store.WorkflowPublicationFailed:
		state, reaction, detail = reviewStatusFailed, reviewAwardFail, "publication failed"
	}
	return state, reaction, detail
}

func terminalReviewStatus(state string) bool {
	switch state {
	case reviewStatusPass, reviewStatusBlocking, reviewStatusIncomplete, reviewStatusFailed, reviewStatusCancelled, reviewStatusStale:
		return true
	}
	return false
}
