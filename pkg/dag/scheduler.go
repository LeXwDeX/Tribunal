package dag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Run drives a workflow until it is terminal. Only one Run per workflow is
// allowed in this Engine. A standalone Cancel or a parent context cancellation
// aborts live executors and durably cancels the workflow. A parent
// cancellation whose cause is ErrInterrupted only stops this Run; the
// workflow stays unfinished for Recover.
func (e *Engine) Run(ctx context.Context, wfID string) error {
	if e.store == nil {
		return errors.New("dag: nil EventStore")
	}
	if e.exec == nil {
		return errors.New("dag: nil NodeExecutor")
	}
	handle, err := e.registerRun(wfID)
	if err != nil {
		return err
	}
	runCtx, runCancel := context.WithCancel(ctx)
	handle.setCancel(runCancel)
	var wg sync.WaitGroup
	defer func() {
		// A cancelled parent context must still leave a durable cancelled
		// workflow, even if Run stopped before its loop reached the check below.
		if ctx.Err() != nil && runCtx.Err() != nil && !interrupted(ctx) {
			_ = e.cancelDurable(runCtx, wfID, "context_cancelled")
		}
		runCancel()
		wg.Wait()
		e.unregisterRun(wfID)
	}()

	if err := e.ensureStarted(runCtx, wfID); err != nil {
		return err
	}

	var scheduleRetry staleRetry
	for {
		if err := handle.getErr(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return e.stopForParent(ctx, runCtx, wfID)
		}
		if err := runCtx.Err(); err != nil {
			return err
		}
		wf, err := e.loadView(runCtx, wfID)
		if err != nil {
			return err
		}
		if wf.Terminal() {
			return nil
		}
		now := e.clock().UTC()
		if !wf.Deadline.IsZero() && !now.Before(wf.Deadline) {
			return e.cancelDurable(runCtx, wfID, "deadline")
		}
		if err := scheduleRetry.observe(wf.Revision); err != nil {
			return err
		}

		if wf.Spec.Budget.MaxTokens > 0 && wf.Usage.totalTokens() >= wf.Spec.Budget.MaxTokens {
			owned := handle.cancelTokenBudgetNodes(wf)
			events := tokenBudgetEvents(wf, now, owned)
			if len(events) > 0 {
				if err := e.appendBatch(runCtx, wfID, wf.Revision, events); err != nil {
					if errors.Is(err, ErrStaleRevision) {
						scheduleRetry.mark(wf.Revision)
						continue
					}
					return err
				}
				scheduleRetry.reset()
				continue
			}
		}

		events, starts := e.planSchedule(wf, now)
		if len(events) > 0 {
			if err := e.appendBatch(runCtx, wfID, wf.Revision, events); err != nil {
				if errors.Is(err, ErrStaleRevision) {
					scheduleRetry.mark(wf.Revision)
					continue
				}
				return err
			}
			e.warnScheduledFailures(wfID, wf, events)
			scheduleRetry.reset()
			continue
		}

		launched := false
		for _, id := range starts {
			if !handle.claimNode(id) {
				continue
			}
			launched = true
			wg.Add(1)
			go func(nodeID string) {
				defer wg.Done()
				e.runNode(runCtx, handle, wfID, nodeID)
			}(id)
		}
		if launched {
			scheduleRetry.reset()
			continue
		}

		if allTerminal(wf) {
			// finalize can reload after a concurrent Extend added nodes; a nil
			// result then means the workflow is no longer all-terminal.
			if err := e.finalize(runCtx, wfID); err != nil {
				return err
			}
			continue
		}
		if handle.activeCount() == 0 {
			// A worker may have just committed and released its slot between
			// this snapshot and the check. Reload once before declaring a stall.
			if err := ctx.Err(); err != nil {
				return e.stopForParent(ctx, runCtx, wfID)
			}
			if err := runCtx.Err(); err != nil {
				return err
			}
			latest, loadErr := e.loadView(runCtx, wfID)
			if loadErr != nil {
				if runCtx.Err() != nil {
					return runCtx.Err()
				}
				return loadErr
			}
			if latest.Terminal() {
				return nil
			}
			if latest.Revision != wf.Revision || handle.activeCount() > 0 {
				continue
			}
			if err := handle.getErr(); err != nil {
				return err
			}
			return fmt.Errorf("dag: workflow %s has no runnable node and no active worker", wfID)
		}

		e.wait(runCtx, handle, wf.Deadline)
	}
}

// stopForParent ends Run after its parent context was cancelled. An
// interruption leaves running nodes for Recover; any other cancellation is
// durable.
func (e *Engine) stopForParent(ctx, runCtx context.Context, wfID string) error {
	if interrupted(ctx) {
		return ctx.Err()
	}
	cancelErr := e.cancelDurable(runCtx, wfID, "context_cancelled")
	return errors.Join(ctx.Err(), cancelErr)
}

func interrupted(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), ErrInterrupted)
}

func (e *Engine) ensureStarted(ctx context.Context, wfID string) error {
	var retry staleRetry
	for {
		wf, err := e.loadView(ctx, wfID)
		if err != nil {
			return err
		}
		switch wf.Status {
		case WorkflowRunning:
			return nil
		case WorkflowPending:
			if err := retry.observe(wf.Revision); err != nil {
				return err
			}
			ev, err := makeEvent(EventWorkflowStarted, struct{}{}, e.clock())
			if err != nil {
				return err
			}
			if _, err := e.store.Append(ctx, wfID, wf.Revision, ev); err != nil {
				if errors.Is(err, ErrStaleRevision) {
					retry.mark(wf.Revision)
					continue
				}
				return err
			}
			e.signal(wfID)
			return nil
		default:
			return nil
		}
	}
}

func (e *Engine) wait(ctx context.Context, handle *runHandle, deadline time.Time) {
	var timer *time.Timer
	var timerC <-chan time.Time
	if !deadline.IsZero() {
		remaining := deadline.Sub(e.clock())
		if remaining <= 0 {
			return
		}
		timer = time.NewTimer(remaining)
		timerC = timer.C
	}
	select {
	case <-handle.wake:
	case <-ctx.Done():
	case <-timerC:
	}
	if timer != nil {
		timer.Stop()
	}
}

func (e *Engine) appendBatch(ctx context.Context, wfID string, expect int64, events []Event) error {
	_, err := e.store.Append(ctx, wfID, expect, events...)
	return err
}

// planSchedule computes cascade transitions and queue events for nodes whose
// dependencies are all terminal. Queued nodes are returned as startable.
func (e *Engine) planSchedule(wf WorkflowView, now time.Time) ([]Event, []string) {
	var (
		events []Event
		starts []string
	)
	for _, id := range wf.Order {
		view := wf.Nodes[id]
		if view.Status != NodePending && view.Status != NodeQueued {
			continue
		}
		if !dependenciesTerminal(wf, view.Spec) {
			continue
		}
		if view.Status == NodeQueued {
			// Zero uses the engine default; a negative timeout disables the
			// node deadline (#451), so queue waiting has no limit either.
			timeout := view.Spec.Timeout
			if timeout == 0 {
				timeout = e.opts.DefaultNodeTimeout
			}
			if timeout > 0 && !view.QueuedAt.IsZero() && !now.Before(view.QueuedAt.Add(timeout)) {
				ev, err := makeEvent(EventNodeFailed, NodeFailedPayload{
					NodeID:    id,
					Attempt:   view.Attempt,
					Error:     "queue wait exceeded node timeout",
					ErrorKind: "queue_timeout",
					Reason:    "queue_timeout",
				}, now)
				if err == nil {
					events = append(events, ev)
				}
				continue
			}
			starts = append(starts, id)
			continue
		}
		if reason, terminal := cascadeStatus(wf, view.Spec); terminal {
			var ev Event
			var err error
			switch reason {
			case "deps_skipped":
				ev, err = makeEvent(EventNodeSkipped, NodeSkippedPayload{NodeID: id, Attempt: view.Attempt, Reason: reason}, now)
			case "condition_false":
				ev, err = makeEvent(EventNodeSkipped, NodeSkippedPayload{NodeID: id, Attempt: view.Attempt, Reason: reason}, now)
			default:
				ev, err = makeEvent(EventNodeFailed, NodeFailedPayload{
					NodeID:    id,
					Attempt:   view.Attempt,
					Error:     "required dependency did not complete",
					ErrorKind: reason,
					Reason:    reason,
				}, now)
			}
			if err == nil {
				events = append(events, ev)
			}
			continue
		}
		ev, err := makeEvent(EventNodeQueued, NodeQueuedPayload{NodeID: id, Attempt: view.Attempt, Reason: "ready"}, now)
		if err == nil {
			events = append(events, ev)
		}
	}
	return events, starts
}

func dependenciesTerminal(wf WorkflowView, spec NodeSpec) bool {
	for _, dep := range spec.DependsOn {
		if !wf.Nodes[dep].Status.Terminal() {
			return false
		}
	}
	return true
}

// cascadeStatus returns a terminal reason for a ready pending node.
func cascadeStatus(wf WorkflowView, spec NodeSpec) (string, bool) {
	allSkipped := len(spec.DependsOn) > 0
	for _, dep := range spec.DependsOn {
		switch wf.Nodes[dep].Status {
		case NodeSkipped:
		case NodeFailed, NodeAborted:
			if wf.Nodes[dep].Spec.Required {
				return "unsatisfied", true
			}
			allSkipped = false
		default:
			allSkipped = false
		}
	}
	if allSkipped {
		return "deps_skipped", true
	}
	if spec.Condition != "" && !evalCondition(spec.Condition, wf) {
		return "condition_false", true
	}
	return "", false
}

func tokenBudgetEvents(wf WorkflowView, now time.Time, owned map[string]int) []Event {
	var events []Event
	for _, id := range wf.Order {
		view := wf.Nodes[id]
		attempt, hasOwner := owned[id]
		if view.Status.Terminal() || view.Spec.TokenFree || (view.Status == NodeRunning && hasOwner && attempt == view.Attempt) {
			continue
		}
		ev, err := tokenBudgetEvent(view, Usage{}, view.Status == NodeRunning, now)
		if err == nil {
			events = append(events, ev)
		}
	}
	return events
}

func tokenBudgetEvent(view NodeView, usage Usage, incomplete bool, now time.Time) (Event, error) {
	if view.Spec.Required {
		return makeEvent(EventNodeFailed, NodeFailedPayload{
			NodeID: view.ID, Attempt: view.Attempt, Error: "workflow token budget exhausted",
			ErrorKind: "budget_exhausted", Reason: "budget_exhausted", Usage: usage, UsageIncomplete: incomplete,
		}, now)
	}
	payload := NodeSkippedPayload{NodeID: view.ID, Attempt: view.Attempt, Reason: "budget_exhausted", UsageIncomplete: incomplete}
	if usage != (Usage{}) {
		payload.Usage = &usage
	}
	return makeEvent(EventNodeSkipped, payload, now)
}

func allTerminal(wf WorkflowView) bool {
	for _, view := range wf.Nodes {
		if !view.Status.Terminal() {
			return false
		}
	}
	return true
}

func (e *Engine) finalize(ctx context.Context, wfID string) error {
	var retry staleRetry
	for {
		wf, err := e.loadView(ctx, wfID)
		if err != nil {
			return err
		}
		if wf.Terminal() {
			return nil
		}
		if !allTerminal(wf) {
			return nil
		}
		if err := retry.observe(wf.Revision); err != nil {
			return err
		}
		failed := false
		failedNode := ""
		for _, id := range wf.Order {
			view := wf.Nodes[id]
			if view.Spec.Required && (view.Status == NodeFailed || view.Status == NodeAborted) {
				failed = true
				failedNode = id
				break
			}
		}
		now := e.clock()
		var ev Event
		if failed {
			ev, err = makeEvent(EventWorkflowFailed, WorkflowTerminalPayload{
				Reason: "required_node_failed",
				Error:  "required node failed",
				NodeID: failedNode,
			}, now)
		} else {
			ev, err = makeEvent(EventWorkflowCompleted, WorkflowTerminalPayload{}, now)
		}
		if err != nil {
			return err
		}
		if _, err := e.store.Append(ctx, wfID, wf.Revision, ev); err != nil {
			if errors.Is(err, ErrStaleRevision) {
				retry.mark(wf.Revision)
				continue
			}
			return err
		}
		e.signal(wfID)
		return nil
	}
}

func (e *Engine) runNode(runCtx context.Context, handle *runHandle, wfID, nodeID string) {
	defer e.signal(wfID)
	defer handle.releaseNode(nodeID)

	wf, err := e.loadView(runCtx, wfID)
	if err != nil {
		if runCtx.Err() == nil {
			handle.setErr(err)
		}
		return
	}
	if wf.Terminal() {
		return
	}
	view, ok := wf.Nodes[nodeID]
	if !ok || view.Status != NodeQueued {
		return
	}
	timeout := view.Spec.Timeout
	// A negative timeout disables the node-level deadline (#451). The
	// workflow deadline, when configured, still cancels the run.
	noTimeout := timeout < 0
	if timeout == 0 {
		timeout = e.opts.DefaultNodeTimeout
	}
	queuedAt := view.QueuedAt
	if queuedAt.IsZero() {
		queuedAt = e.clock()
	}
	var queueDeadline time.Time
	if !noTimeout {
		queueDeadline = queuedAt.Add(timeout)
	}

	// Queue wait is measured with the engine clock, not wall time. Mixing
	// context.WithDeadline (wall clock) with a custom engine clock makes a
	// fixed test clock appear already expired.
	var timeoutCh <-chan time.Time
	if !noTimeout {
		if remaining := queueDeadline.Sub(e.clock()); remaining <= 0 {
			if err := e.commitNodeFailure(runCtx, wfID, nodeID, view.Attempt, "queue_timeout", "queue wait exceeded node timeout"); err != nil {
				handle.setErr(err)
			}
			return
		} else {
			timer := time.NewTimer(remaining)
			defer timer.Stop()
			timeoutCh = timer.C
		}
	}
	select {
	case e.sem <- struct{}{}:
	case <-timeoutCh:
		if runCtx.Err() != nil {
			return
		}
		if err := e.commitNodeFailure(runCtx, wfID, nodeID, view.Attempt, "queue_timeout", "queue wait exceeded node timeout"); err != nil {
			handle.setErr(err)
		}
		return
	case <-runCtx.Done():
		return
	}
	released := false
	release := func() {
		if !released {
			released = true
			<-e.sem
		}
	}
	defer release()

	wf, err = e.loadView(runCtx, wfID)
	if err != nil {
		if runCtx.Err() == nil {
			handle.setErr(err)
		}
		return
	}
	if wf.Terminal() {
		return
	}
	view, ok = wf.Nodes[nodeID]
	if !ok || view.Status != NodeQueued {
		return
	}
	if !view.Spec.TokenFree && wf.Spec.Budget.MaxTokens > 0 && wf.Usage.totalTokens() >= wf.Spec.Budget.MaxTokens {
		if view.Spec.Required {
			if err := e.commitNodeFailure(runCtx, wfID, nodeID, view.Attempt, "budget_exhausted", "workflow token budget exhausted"); err != nil {
				handle.setErr(err)
			}
		} else if err := e.commitNodeSkipped(runCtx, wfID, nodeID, view.Attempt, "budget_exhausted"); err != nil {
			handle.setErr(err)
		}
		return
	}

	nodeCtx, nodeCancel := context.WithCancelCause(runCtx)
	handle.setNodeCancel(nodeID, view.Attempt, nodeCancel)
	defer handle.clearNodeCancel(nodeID)
	defer nodeCancel(nil)
	execCtx := nodeCtx
	execCancel := func() {}
	if !noTimeout {
		remaining := queueDeadline.Sub(e.clock())
		if remaining <= 0 {
			release()
			if err := e.commitNodeFailure(runCtx, wfID, nodeID, view.Attempt, "queue_timeout", "queue wait exceeded node timeout"); err != nil {
				handle.setErr(err)
			}
			return
		}
		execCtx, execCancel = context.WithTimeout(nodeCtx, remaining)
		defer execCancel()
	}

	input := buildNodeInput(wf, view.Spec, view.Attempt)
	started, err := e.commitNodeStarted(runCtx, wfID, nodeID, view.Attempt, nodeMetadata(e.exec, input))
	if err != nil {
		if runCtx.Err() == nil {
			handle.setErr(err)
		}
		return
	}
	if !started {
		return
	}
	out, execErr := executeSafely(execCtx, e.exec, input)
	timedOut := errors.Is(execCtx.Err(), context.DeadlineExceeded) || errors.Is(execErr, context.DeadlineExceeded)
	if deadline, ok := execCtx.Deadline(); ok && !time.Now().Before(deadline) {
		timedOut = true
	}
	execCancel()
	// Keep the permit until this attempt's usage is committed. Otherwise a
	// queued node can start from the old usage snapshot and send a request
	// past the budget. The deferred release owns every exit path.

	if errors.Is(context.Cause(nodeCtx), errTokenBudget) {
		if err := e.commitNodeFailureUsage(runCtx, wfID, nodeID, view.Attempt, "budget_exhausted", 0, "workflow token budget exhausted", out.Usage, out.UsageIncomplete); err != nil {
			handle.setErr(err)
		}
		return
	}
	if runCtx.Err() != nil {
		// Cancel or the caller owns the durable abort/skip path.
		return
	}
	if execErr != nil || timedOut {
		reason := "executor_error"
		if timedOut {
			reason = "timeout"
		}
		reason = errorReason(execErr, reason)
		// Without a code-owned detail the message names the persisted class
		// (#681). The class is already validated by errorReason, so it is a
		// short lowercase code and never raw error text.
		message := genericFailureMessage + ": " + reason
		if detail := errorDetail(execErr); detail != "" {
			message = detail
		}
		if err := e.commitNodeFailureUsage(runCtx, wfID, nodeID, view.Attempt, reason, errorStatus(execErr), message, out.Usage, out.UsageIncomplete); err != nil {
			handle.setErr(err)
		}
		return
	}
	if err := e.commitNodeSuccess(runCtx, wfID, nodeID, view.Spec, view.Attempt, out); err != nil {
		handle.setErr(err)
	}
}

func executeSafely(ctx context.Context, exec NodeExecutor, in NodeInput) (out NodeOutput, err error) {
	if err := ctx.Err(); err != nil {
		return NodeOutput{}, err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return NodeOutput{}, context.DeadlineExceeded
	}
	defer func() {
		if recover() != nil {
			err = panicError{}
		}
	}()
	return exec.Execute(ctx, in)
}

// panicError is the fixed failure class for a recovered executor panic. It
// deliberately keeps no panic value: the value may contain payload or secrets.
type panicError struct{}

func (panicError) Error() string      { return "executor panic" }
func (panicError) ErrorClass() string { return "panic" }

// genericFailureMessage is the node error prefix for a failure that has no
// code-owned detail. Rows written before #681 hold it without a class.
const genericFailureMessage = "node execution failed"

// ErrorDetailProvider optionally supplies a fixed, code-owned failure detail
// for the durable node.failed event. The detail is normalized and bounded here;
// it must never contain upstream text, paths or secrets.
type ErrorDetailProvider interface {
	ErrorDetail() string
}

// maxFailureDetailRunes bounds one persisted failure detail.
const maxFailureDetailRunes = 160

// sanitizeFailureDetail accepts only the short, ASCII summaries code-owned
// failure paths produce. Any other character rejects the whole detail, so raw
// upstream text cannot pass through as a transliterated fragment.
func sanitizeFailureDetail(detail string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" || len([]rune(detail)) > maxFailureDetailRunes {
		return ""
	}
	for _, r := range detail {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == ' ', r == '_', r == '-', r == '.', r == ',', r == '(', r == ')', r == '=', r == '/', r == ':':
		default:
			return ""
		}
	}
	return detail
}

// errorStatus returns a sanitized upstream status for the durable failure
// event. Values outside the HTTP range are ignored.
func errorStatus(err error) int {
	var statused ErrorStatusProvider
	if !errors.As(err, &statused) {
		return 0
	}
	status := statused.ErrorStatus()
	if status <= 0 || status > 599 {
		return 0
	}
	return status
}

// errorReason prefers the error's optional fixed class over the engine's
// generic reason. An invalid or empty class leaves the fallback unchanged.
func errorReason(err error, fallback string) string {
	var classified ErrorClassifier
	if errors.As(err, &classified) {
		if class := classified.ErrorClass(); validErrorClass(class) {
			return class
		}
	}
	return fallback
}

// errorDetail returns a sanitized, code-owned failure summary when the executor
// provides one. Raw error text is never used, so payload and secrets cannot
// reach the event log.
func errorDetail(err error) string {
	var detailed ErrorDetailProvider
	if !errors.As(err, &detailed) {
		return ""
	}
	return sanitizeFailureDetail(detailed.ErrorDetail())
}

// validErrorClass matches the sanitized class format used by errclass:
// [a-z][a-z0-9_]{0,31}.
func validErrorClass(class string) bool {
	if len(class) == 0 || len(class) > 32 || class[0] < 'a' || class[0] > 'z' {
		return false
	}
	for i := 1; i < len(class); i++ {
		c := class[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// nodeMetadata asks an executor for optional attribution. Metadata is
// advisory: a legacy executor, an unresolved provider, or a panicking lookup
// leaves the node unattributed and never changes scheduling.
func nodeMetadata(exec NodeExecutor, in NodeInput) (meta NodeMetadata) {
	provider, ok := exec.(NodeMetadataProvider)
	if !ok {
		return NodeMetadata{}
	}
	defer func() {
		if recover() != nil {
			meta = NodeMetadata{}
		}
	}()
	return provider.NodeMetadata(in)
}

func (e *Engine) commitNodeStarted(ctx context.Context, wfID, nodeID string, attempt int, meta NodeMetadata) (bool, error) {
	var retry staleRetry
	for {
		wf, err := e.loadView(ctx, wfID)
		if err != nil {
			return false, err
		}
		if wf.Terminal() {
			return false, nil
		}
		view, ok := wf.Nodes[nodeID]
		if !ok || view.Attempt != attempt || view.Status != NodeQueued {
			return false, nil
		}
		if !view.Spec.TokenFree && wf.Spec.Budget.MaxTokens > 0 && wf.Usage.totalTokens() >= wf.Spec.Budget.MaxTokens {
			return false, nil
		}
		if err := retry.observe(wf.Revision); err != nil {
			return false, err
		}
		ev, err := makeEvent(EventNodeStarted, NodeStartedPayload{
			NodeID:   nodeID,
			Attempt:  attempt,
			Provider: meta.Provider,
			Model:    meta.Model,
		}, e.clock())
		if err != nil {
			return false, err
		}
		if _, err := e.store.Append(ctx, wfID, wf.Revision, ev); err != nil {
			if errors.Is(err, ErrStaleRevision) {
				retry.mark(wf.Revision)
				continue
			}
			return false, err
		}
		e.signal(wfID)
		return true, nil
	}
}

func (e *Engine) commitNodeFailure(ctx context.Context, wfID, nodeID string, attempt int, reason, message string) error {
	return e.commitNodeFailureUsage(ctx, wfID, nodeID, attempt, reason, 0, message, Usage{}, false)
}

// commitNodeFailureUsage persists a failed attempt together with any usage the
// executor already knows. Retries and recovery therefore see the spend even
// though the node did not complete.
func (e *Engine) commitNodeFailureUsage(ctx context.Context, wfID, nodeID string, attempt int, reason string, status int, message string, usage Usage, incomplete bool) error {
	if ctx.Err() != nil {
		return nil
	}
	usage, invalid := sanitizeUsage(usage)
	incomplete = incomplete || invalid
	var retry staleRetry
	for {
		if ctx.Err() != nil {
			return nil
		}
		wf, err := e.loadView(ctx, wfID)
		if err != nil {
			return err
		}
		if wf.Terminal() {
			return nil
		}
		view, ok := wf.Nodes[nodeID]
		if !ok || view.Attempt != attempt || view.Status.Terminal() {
			return nil
		}
		if err := retry.observe(wf.Revision); err != nil {
			return err
		}
		var ev Event
		persistedKind := reason
		if !view.Spec.TokenFree && view.Status == NodeRunning && (reason == "budget_exhausted" || (wf.Spec.Budget.MaxTokens > 0 && wf.Usage.totalTokens() >= wf.Spec.Budget.MaxTokens)) {
			ev, err = tokenBudgetEvent(view, usage, incomplete, e.clock())
			persistedKind = "budget_exhausted"
		} else {
			ev, err = makeEvent(EventNodeFailed, NodeFailedPayload{
				NodeID: nodeID, Attempt: attempt, Error: message, ErrorKind: reason,
				ErrorStatus: status, Reason: reason, Usage: usage, UsageIncomplete: incomplete,
			}, e.clock())
		}
		if err != nil {
			return err
		}
		if _, err := e.store.Append(ctx, wfID, wf.Revision, ev); err != nil {
			if errors.Is(err, ErrStaleRevision) {
				retry.mark(wf.Revision)
				continue
			}
			return err
		}
		e.warnNodeFailure(wfID, nodeID, view.Spec.Kind, persistedKind)
		e.signal(wfID)
		return nil
	}
}

// engineFailureKinds are the scheduler-owned failures that never pass through
// a node executor. Each gets one WARN so a failed node stays attributable when
// the executor WARN cannot fire (#466).
var engineFailureKinds = map[string]struct{}{
	"queue_timeout":  {},
	"expand_failed":  {},
	"invalid_output": {},
}

// warnScheduledFailures logs the engine-owned failures planned by one
// scheduling pass, after the batch was committed. Logging after the append
// keeps a stale-revision retry from emitting duplicate warnings.
func (e *Engine) warnScheduledFailures(workflowID string, wf WorkflowView, events []Event) {
	if e == nil || e.opts.Logger == nil {
		return
	}
	for _, ev := range events {
		if ev.Type != EventNodeFailed {
			continue
		}
		var payload NodeFailedPayload
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			continue
		}
		nodeKind := ""
		if view, ok := wf.Nodes[payload.NodeID]; ok {
			nodeKind = view.Spec.Kind
		}
		e.warnNodeFailure(workflowID, payload.NodeID, nodeKind, payload.ErrorKind)
	}
}

// warnNodeFailure records one engine-owned node failure. It logs identifiers
// and the fixed error kind only, because the error text may carry provider
// payload or secrets. A nil logger keeps the historical silent behavior.
func (e *Engine) warnNodeFailure(workflowID, nodeID, nodeKind, errorKind string) {
	if e == nil || e.opts.Logger == nil {
		return
	}
	if _, ok := engineFailureKinds[errorKind]; !ok {
		return
	}
	e.opts.Logger.Warn("dag node failed",
		"workflow_id", workflowID,
		"node_id", nodeID,
		"node_kind", nodeKind,
		"error_kind", errorKind,
	)
}

func (e *Engine) commitNodeSkipped(ctx context.Context, wfID, nodeID string, attempt int, reason string) error {
	if ctx.Err() != nil {
		return nil
	}
	var retry staleRetry
	for {
		if ctx.Err() != nil {
			return nil
		}
		wf, err := e.loadView(ctx, wfID)
		if err != nil {
			return err
		}
		if wf.Terminal() {
			return nil
		}
		view, ok := wf.Nodes[nodeID]
		if !ok || view.Attempt != attempt || view.Status.Terminal() {
			return nil
		}
		if err := retry.observe(wf.Revision); err != nil {
			return err
		}
		ev, err := makeEvent(EventNodeSkipped, NodeSkippedPayload{
			NodeID:  nodeID,
			Attempt: attempt,
			Reason:  reason,
		}, e.clock())
		if err != nil {
			return err
		}
		if _, err := e.store.Append(ctx, wfID, wf.Revision, ev); err != nil {
			if errors.Is(err, ErrStaleRevision) {
				retry.mark(wf.Revision)
				continue
			}
			return err
		}
		e.signal(wfID)
		return nil
	}
}

func (e *Engine) commitNodeSuccess(ctx context.Context, wfID, nodeID string, spec NodeSpec, attempt int, out NodeOutput) error {
	if ctx.Err() != nil {
		return nil
	}
	usage, usageIncomplete := sanitizeUsage(out.Usage)
	out.Usage = usage
	usageIncomplete = usageIncomplete || out.UsageIncomplete
	if len(out.Data) > 0 && !json.Valid(out.Data) {
		return e.commitNodeFailureUsage(ctx, wfID, nodeID, attempt, "invalid_output", 0, "executor returned invalid JSON", out.Usage, usageIncomplete)
	}
	var (
		extension *Extension
		expandErr error
	)
	if spec.Expands {
		wf, err := e.loadView(ctx, wfID)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if wf.Terminal() {
			return nil
		}
		view, ok := wf.Nodes[nodeID]
		if !ok || view.Attempt != attempt || view.Status != NodeRunning {
			return nil
		}
		if !view.Spec.TokenFree && wf.Spec.Budget.MaxTokens > 0 && wf.Usage.totalTokens() >= wf.Spec.Budget.MaxTokens {
			return e.commitNodeFailureUsage(ctx, wfID, nodeID, attempt, "budget_exhausted", 0, "workflow token budget exhausted", out.Usage, usageIncomplete)
		}
		if e.exp == nil {
			expandErr = errors.New("dag: node expands but no Expander is configured")
		} else {
			ext, err := e.exp.Expand(ctx, cloneView(wf), cloneSpec(spec), rawCopy(out.Data))
			if err != nil {
				expandErr = err
			} else if ext.FromNode != "" && ext.FromNode != nodeID {
				expandErr = fmt.Errorf("dag: extension from_node %q does not match %q", ext.FromNode, nodeID)
			} else {
				ext.FromNode = nodeID
				extension = &ext
			}
		}
	}

	var retry staleRetry
	for {
		if ctx.Err() != nil {
			return nil
		}
		wf, err := e.loadView(ctx, wfID)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if wf.Terminal() {
			return nil
		}
		view, ok := wf.Nodes[nodeID]
		if !ok || view.Attempt != attempt || view.Status != NodeRunning {
			return nil
		}
		if err := retry.observe(wf.Revision); err != nil {
			return err
		}
		var events []Event
		if !view.Spec.TokenFree && wf.Spec.Budget.MaxTokens > 0 && wf.Usage.totalTokens() >= wf.Spec.Budget.MaxTokens {
			ev, eventErr := tokenBudgetEvent(view, out.Usage, usageIncomplete, e.clock())
			if eventErr != nil {
				return eventErr
			}
			events = []Event{ev}
		} else {
			if expandErr != nil {
				return e.commitNodeFailureUsage(ctx, wfID, nodeID, attempt, "expand_failed", 0, "node expansion failed", out.Usage, usageIncomplete)
			}
			events, err = e.resultEvents(wf, nodeID, spec, attempt, out, usageIncomplete, extension)
			if err != nil {
				return e.commitNodeFailureUsage(ctx, wfID, nodeID, attempt, "expand_failed", 0, "node expansion failed", out.Usage, usageIncomplete)
			}
		}
		if _, err := e.store.Append(ctx, wfID, wf.Revision, events...); err != nil {
			if errors.Is(err, ErrStaleRevision) {
				retry.mark(wf.Revision)
				continue
			}
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		e.signal(wfID)
		return nil
	}
}

func (e *Engine) resultEvents(wf WorkflowView, nodeID string, spec NodeSpec, attempt int, out NodeOutput, usageIncomplete bool, ext *Extension) ([]Event, error) {
	now := e.clock()
	completed, err := makeEvent(EventNodeCompleted, NodeCompletedPayload{
		NodeID:          nodeID,
		Attempt:         attempt,
		Output:          rawCopy(out.Data),
		Usage:           out.Usage,
		UsageIncomplete: usageIncomplete,
	}, now)
	if err != nil {
		return nil, err
	}
	if ext == nil || (len(ext.Nodes) == 0 && len(ext.DepPatches) == 0) {
		return []Event{completed}, nil
	}
	payload, err := validateExtension(wf, ext)
	if err != nil {
		return nil, err
	}
	extended, err := makeEvent(EventWorkflowExtended, payload, now)
	if err != nil {
		return nil, err
	}
	return []Event{completed, extended}, nil
}

func validateExtension(wf WorkflowView, ext *Extension) (WorkflowExtendedPayload, error) {
	source, err := normalizeExtensionSource(ext.Source)
	if err != nil {
		return WorkflowExtendedPayload{}, err
	}
	if source == ExtensionSourceExtend && wf.ExtendsUsed >= wf.Spec.Budget.MaxExtends {
		return WorkflowExtendedPayload{}, fmt.Errorf("%w: max_extends %d reached", ErrBudgetExceeded, wf.Spec.Budget.MaxExtends)
	}
	candidate := cloneGraph(wf.Spec)
	candidate.Nodes = append(candidate.Nodes, cloneSpecs(ext.Nodes)...)
	for _, patch := range ext.DepPatches {
		view, ok := wf.Nodes[patch.Node]
		if !ok {
			return WorkflowExtendedPayload{}, &GraphError{Field: "dep_patches", Problem: fmt.Sprintf("unknown node %q", patch.Node)}
		}
		if view.Status != NodePending {
			return WorkflowExtendedPayload{}, &GraphError{Field: "dep_patches", Problem: fmt.Sprintf("node %q is %s, patches require pending", patch.Node, view.Status)}
		}
		for i := range candidate.Nodes {
			if candidate.Nodes[i].ID == patch.Node {
				candidate.Nodes[i].DependsOn = append(candidate.Nodes[i].DependsOn, append([]string(nil), patch.Add...)...)
				break
			}
		}
	}
	if err := ValidateGraph(candidate); err != nil {
		return WorkflowExtendedPayload{}, err
	}
	return WorkflowExtendedPayload{
		Nodes:      cloneSpecs(ext.Nodes),
		DepPatches: clonePatches(ext.DepPatches),
		Source:     source,
		FromNode:   ext.FromNode,
	}, nil
}

func clonePatches(in []DepPatch) []DepPatch {
	out := make([]DepPatch, len(in))
	for i, patch := range in {
		out[i] = DepPatch{Node: patch.Node, Add: append([]string(nil), patch.Add...)}
	}
	return out
}

func buildNodeInput(wf WorkflowView, spec NodeSpec, attempt int) NodeInput {
	inputs := make(map[string]json.RawMessage, len(spec.InputMapping))
	for name, ref := range spec.InputMapping {
		inputs[name] = resolveInput(wf, ref)
	}
	return NodeInput{
		WorkflowID: wf.ID,
		Node:       cloneSpec(spec),
		Attempt:    attempt,
		Inputs:     inputs,
		Meta:       cloneStrings(wf.Meta),
	}
}

func resolveInput(wf WorkflowView, ref string) json.RawMessage {
	ids := make(map[string]bool, len(wf.Nodes))
	for id := range wf.Nodes {
		ids[id] = true
	}
	nodeID, path, err := splitOutputRef(ref, ids)
	if err != nil {
		return unavailable("invalid_reference")
	}
	view, ok := wf.Nodes[nodeID]
	if !ok {
		return unavailable("missing_dependency")
	}
	switch view.Status {
	case NodeCompleted:
	case NodeFailed:
		return unavailable("dependency_failed")
	case NodeAborted:
		return unavailable("dependency_aborted")
	case NodeSkipped:
		return unavailable("dependency_skipped")
	default:
		return unavailable("dependency_pending")
	}
	value, present := outputPath(view.Output, path)
	if !present {
		return unavailable("output_missing")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return unavailable("output_invalid")
	}
	return data
}

func unavailable(reason string) json.RawMessage {
	data, _ := json.Marshal(map[string]any{"_unavailable": true, "reason": reason})
	return data
}

// claimNode refuses once the run has a fatal error. A worker sets the error
// before releasing its node, so a scheduler that passed its error check before
// the release still cannot relaunch the node afterwards.
func (h *runHandle) claimNode(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil || h.active[id] {
		return false
	}
	h.active[id] = true
	return true
}

func (h *runHandle) releaseNode(id string) {
	h.mu.Lock()
	delete(h.active, id)
	h.mu.Unlock()
}

func (h *runHandle) activeCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.active)
}
