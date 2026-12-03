package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LeXwDeX/tribunal/internal/config"
	"github.com/LeXwDeX/tribunal/internal/errclass"
	"github.com/LeXwDeX/tribunal/internal/gitlab"
	"github.com/LeXwDeX/tribunal/internal/jobs"
	"github.com/LeXwDeX/tribunal/internal/llm"
	"github.com/LeXwDeX/tribunal/internal/review"
	"github.com/LeXwDeX/tribunal/internal/secret"
	"github.com/LeXwDeX/tribunal/internal/store"
	"github.com/LeXwDeX/tribunal/internal/store/sqlite"
	"github.com/LeXwDeX/tribunal/internal/workspace"
	"github.com/LeXwDeX/tribunal/pkg/dag"
	"github.com/LeXwDeX/tribunal/prompts"
)

const (
	defaultCancelPoll = 2 * time.Second
	defaultCancelWait = 45 * time.Second

	reviewCancelledReason       = "review cancelled"
	reviewSupersededReason      = "review superseded"
	failureNoteDisabledReason   = "failure note disabled"
	reviewExecutionFailedReason = "review execution failed"
	// reviewFailureSettleTimeout bounds the detached write of a terminal
	// status after the handler context was cancelled (#485).
	reviewFailureSettleTimeout = 10 * time.Second
	invalidRepoConfigDetail    = "repository or stored ignore configuration is invalid"
	invalidRepoConfigNote      = "评审未启动：`.gitlab-review.yml` 或已保存的 ignore 规则无效（无法解析或包含不支持的写法）。请修正后重新触发评审。"
	// repositorySkillExcludedDetail must stay within reviewStatusDetailRunes and
	// must not suggest reauthorization, which cannot resolve an MR-caused
	// exclusion.
	repositorySkillExcludedDetail = "this MR moves authorized repository skill files into or out of ignored paths; the review cannot use them. Rerun after merging or adjusting the authorization"
	// Degradation warnings are persisted in the dossier and rendered on the MR
	// so a withheld material is never silent (#457).
	withoutCodeGraphWarning = "review ran without the code graph: project ignore rules blocked workspace indexing"
	withoutContextWarning   = "review ran without the project context document: the stored document is not verified for review"
	baseUnavailableWarning  = "review coverage gap: the merge request base commit is unavailable; changed lines were reviewed without a base checkout"
	// A rejected project token is permanent until an administrator replaces it;
	// retrying the same credentials cannot succeed (#457). A shared credential
	// failure names the instance-wide credential instead of an absent project
	// token.
	tokenRejectedDetail            = "项目访问令牌被 GitLab 拒绝或权限不足；请更换令牌后重试"
	tokenRejectedNote              = "评审未完成：项目访问令牌被 GitLab 拒绝或权限不足（HTTP 401/403），请更换令牌后重新触发评审。"
	sharedCredentialRejectedDetail = "平台共享 bot 凭据被 GitLab 拒绝或权限不足；请更新 gitlab.bot_token_env 指向的凭据并重启服务后重试"
	sharedCredentialRejectedNote   = "评审未完成：平台共享 bot 凭据被 GitLab 拒绝或权限不足（HTTP 401/403），请管理员更新 gitlab.bot_token_env 指向的凭据并重启服务后重新触发评审。"
)

// tokenRejectedTexts returns the console detail and MR note for a rejected
// credential. Shared-credential text names the platform credential so users
// are not told to replace a project token that does not exist.
func tokenRejectedTexts(shared bool) (detail, note string) {
	if shared {
		return sharedCredentialRejectedDetail, sharedCredentialRejectedNote
	}
	return tokenRejectedDetail, tokenRejectedNote
}

// ReviewStore is the persistence surface needed by review orchestration.
type ReviewStore interface {
	dag.EventStore
	GetProject(ctx context.Context, id int64) (*store.Project, error)
	ListProjects(ctx context.Context) ([]store.Project, error)
	// UpdateProjectDefaultBranch follows a default branch change reported by
	// GitLab; it only writes while the row still holds previous.
	UpdateProjectDefaultBranch(ctx context.Context, id int64, previous, next string) (bool, error)
	GetJob(ctx context.Context, id string) (*store.Job, error)
	GetReviewControl(ctx context.Context, projectID, mrIID int64) (*store.ReviewControl, error)
	ActivateReviewCandidate(ctx context.Context, activation store.ReviewCandidateActivation) (string, int64, error)
	FindActiveReview(ctx context.Context, projectID, mrIID int64) (*store.Workflow, error)
	CreateReviewWorkflow(ctx context.Context, req sqlite.ReviewWorkflowRequest) (string, bool, error)
	DetachWorkflowJob(ctx context.Context, workflowID, jobID string) error
	GetWorkflowByJob(ctx context.Context, jobID string) (*store.Workflow, error)
	GetWorkflow(ctx context.Context, id string) (*store.Workflow, error)
	GetWorkflowDossier(ctx context.Context, workflowID string) (*store.WorkflowDossier, error)
	SaveWorkflowDossier(ctx context.Context, dossier store.WorkflowDossier) (*store.WorkflowDossier, error)
	SettleOrphanDossiers(ctx context.Context, projectID int64) error
	SetWorkflowPublicationState(ctx context.Context, workflowID, state, reason string) error
	SetWorkflowPublicationStateIfPending(ctx context.Context, workflowID, reason string) error
	SetWorkflowPublicationStateUnlessPublished(ctx context.Context, workflowID, state, reason string) error
	SetWorkflowVerdict(ctx context.Context, id, verdict string) error
	ListPendingPublications(ctx context.Context, limit int) ([]store.PendingPublication, error)
	ListWorkflows(ctx context.Context, filter store.WorkflowFilter, cursor string, limit int) ([]store.Workflow, string, error)
	LastPublishedHead(ctx context.Context, projectID, mrIID int64) (string, error)
	GetPublication(ctx context.Context, projectID, mrIID int64, kind, publishKey string) (*store.Publication, error)
	ListPublications(ctx context.Context, workflowID string) ([]store.Publication, error)
	ListDiscussionPublications(ctx context.Context, projectID, mrIID int64) ([]store.Publication, error)
	UpsertPublication(ctx context.Context, p store.Publication) (*store.Publication, error)
	ReserveDiscussionIntent(ctx context.Context, projectID, mrIID int64, key string) (bool, string, error)
	ConfirmDiscussionIntent(ctx context.Context, projectID, mrIID int64, key, gitlabID string) error
	RejectDiscussionIntent(ctx context.Context, projectID, mrIID int64, key string) error
	HasUnknownDiscussionIntent(ctx context.Context, projectID, mrIID int64) (bool, error)
	ReplaceFindings(ctx context.Context, workflowID string, findings []store.Finding) error
	ListFindings(ctx context.Context, filter store.FindingFilter) ([]store.Finding, error)
	HasPublishedSevereFinding(ctx context.Context, projectID, mrIID int64) (bool, error)
	GetWorkspace(ctx context.Context, projectID int64) (*store.Workspace, error)
	SaveWorkspace(ctx context.Context, ws store.Workspace) (*store.Workspace, error)
	GetCurrentContextDoc(ctx context.Context, projectID int64, kind string) (*store.ContextDoc, error)
	SaveContextDoc(ctx context.Context, doc store.ContextDoc) (*store.ContextDoc, error)
	SetActiveContext(ctx context.Context, projectID int64, baseSHA string) error
	UpsertFeedback(ctx context.Context, f store.Feedback) (*store.Feedback, error)
	ListFeedback(ctx context.Context, filter store.FeedbackFilter) ([]store.Feedback, string, error)
	Enqueue(ctx context.Context, job store.Job) (string, bool, error)
	SetReviewStatus(ctx context.Context, goal store.ReviewStatusGoal) (bool, error)
	SetReviewStatusFinalBody(ctx context.Context, projectID, mrIID, generation int64, headSHA, body string) (bool, error)
	GetReviewStatus(ctx context.Context, projectID, mrIID int64) (*store.ReviewStatus, error)
	MarkReviewStatusApplied(ctx context.Context, projectID, mrIID int64, version, noteID int64, bodyHash, lastError string) error
	ListReviewStatusesForVerification(ctx context.Context, projectID, afterMRIID int64) ([]store.ReviewStatus, error)
	ListReviewStatusesByState(ctx context.Context, states []string, updatedBefore time.Time) ([]store.ReviewStatus, error)
	SetReviewReaction(ctx context.Context, goal store.ReviewReactionGoal) (bool, error)
	GetReviewReaction(ctx context.Context, projectID, mrIID, noteID int64) (*store.ReviewReaction, error)
	MarkReviewReactionApplied(ctx context.Context, projectID, mrIID, noteID int64, version int64, lastError string) error
	ListPendingReviewReactions(ctx context.Context) ([]store.ReviewReaction, error)
	ListReviewReactionsByDesired(ctx context.Context, desired string, updatedBefore time.Time) ([]store.ReviewReaction, error)
	ListProjectPendingReviewReactions(ctx context.Context, projectID, afterMR, afterNote int64) ([]store.ReviewReaction, error)
	ListProjectReviewReactionsByDesired(ctx context.Context, projectID int64, desired string, updatedBefore time.Time, afterMR, afterNote int64) ([]store.ReviewReaction, error)
	ListProjectReviewStatusesByState(ctx context.Context, projectID int64, states []string, updatedBefore time.Time, afterMR int64) ([]store.ReviewStatus, error)
	ClearOlderReviewReactions(ctx context.Context, projectID, mrIID, generation int64) ([]int64, error)
	ClearReviewReactionsForGeneration(ctx context.Context, projectID, mrIID, generation int64) ([]int64, error)
	HasActiveReviewJob(ctx context.Context, projectID, mrIID int64) (bool, error)
	LatestReviewWorkflow(ctx context.Context, projectID, mrIID int64) (*store.Workflow, error)
	RecentReviewDurations(ctx context.Context, projectID int64, profile string, since time.Time, limit int) ([]time.Duration, error)
}

// ReviewService implements F1/F2: MR review orchestration. It owns workflow
// creation, execution, and the decision to publish.
type ReviewService struct {
	store          ReviewStore
	gitlab         GitLabClient
	cipher         *secret.Cipher
	tokens         *projectTokenResolver
	workspace      *workspace.Manager
	git            GitOps
	engine         *dag.Engine
	executors      *executorRegistry
	profiles       map[string]config.ProfileConfig
	rawProfiles    map[string]config.ProfileConfig
	blocks         map[string]config.BlockBinding
	reviewDefaults config.ProjectSettings
	prompts        prompts.Bundle
	clients        review.ClientProvider
	catalog        *llm.Catalog
	overrides      store.ProfileOverrideStore
	agentRun       review.AgentRunner
	tools          review.ToolProvider
	skills         review.SkillProvider
	providerNames  []string
	providerConfig json.RawMessage
	extensions     *ProjectExtensionResolver
	testIdentity   string
	publisher      *Publisher
	publicURL      string
	status         *statusReporter
	// mrLocks is the shared per-merge-request registry injected by the
	// runtime. Candidate activation, status writes, fallback notes and
	// publications hold the same lock so one MR's note is never written by two
	// generations at once (#475).
	mrLocks           *workflowLocks
	statusScanLocks   workflowLocks
	statusScanMu      sync.Mutex
	statusScanCursor  map[int64]int64
	reconcileLocks    workflowLocks
	reconcileCursorMu sync.Mutex
	reconcileCursor   map[string]sideEffectCursor
	logger            *slog.Logger
	now               func() time.Time
	cancelPoll        time.Duration
	cancelWait        time.Duration
	// queue schedules the workspace refresh that follows a default branch
	// change found during a run; nil skips the refresh, not the synchronization.
	queue JobEnqueuer
	// targetGraphs indexes a review's base commit into a private code graph when
	// the shared workspace index describes another commit; nil turns it off.
	targetGraphs targetGraphBuilder
	// credentials records a rejected credential seen by a side-effect write.
	// A nil registry keeps the warning without the health record.
	credentials *CredentialHealthRegistry
}

// ReviewServiceConfig configures ReviewService.
type ReviewServiceConfig struct {
	Store  ReviewStore
	GitLab GitLabClient
	Cipher *secret.Cipher
	// SharedBotToken enables shared-credential fallback for projects without
	// their own token.
	SharedBotToken string
	Workspace      *workspace.Manager
	Git            GitOps
	Engine         *dag.Engine
	Executors      *executorRegistry
	Profiles       map[string]config.ProfileConfig
	Blocks         map[string]config.BlockBinding
	ReviewDefaults config.ProjectSettings
	Prompts        prompts.Bundle
	Clients        review.ClientProvider
	Catalog        *llm.Catalog
	Overrides      store.ProfileOverrideStore
	// RawProfiles holds the review profile before normalization. Overrides
	// merge into it; without it Profiles is used as the base.
	RawProfiles map[string]config.ProfileConfig
	AgentRun    review.AgentRunner
	Tools       review.ToolProvider
	Skills      review.SkillProvider
	Publisher   *Publisher
	Status      *statusReporter
	// MRLocks is the shared per-merge-request lock registry. A nil value reuses
	// the publisher's registry, or a private one when no publisher exists.
	MRLocks           *workflowLocks
	AllowedProviders  []string
	ProviderConfigs   map[string]config.ProviderConfig
	ProjectExtensions *ProjectExtensionResolver
	ExecutionIdentity string
	PublicURL         string
	Logger            *slog.Logger
	Now               func() time.Time
	CancelPoll        time.Duration
	CancelWait        time.Duration
	// Queue is optional. It schedules the workspace refresh that follows a
	// default branch change found during a review run.
	Queue JobEnqueuer
	// Credentials is optional. It records a credential rejected by a
	// side-effect write so the failure is not silent.
	Credentials *CredentialHealthRegistry
}

// NewReviewService validates dependencies and builds the F1/F2 service.
func NewReviewService(cfg ReviewServiceConfig) (*ReviewService, error) {
	if cfg.Store == nil || cfg.GitLab == nil || cfg.Cipher == nil ||
		cfg.Workspace == nil || cfg.Git == nil || cfg.Prompts.Files == nil {
		return nil, errors.New("app: review service dependencies are required")
	}
	if cfg.ProviderConfigs == nil || (cfg.ProjectExtensions == nil && cfg.ExecutionIdentity == "") {
		return nil, errors.New("app: review execution identity is required")
	}
	providers := make(map[string]config.ProviderConfig, len(cfg.ProviderConfigs))
	for name, provider := range cfg.ProviderConfigs {
		provider.APIKeyEnv = ""
		providers[name] = provider
	}
	for _, name := range cfg.AllowedProviders {
		if strings.HasPrefix(name, "user:") {
			continue
		}
		if _, ok := providers[name]; !ok {
			return nil, errors.New("app: review provider identity is incomplete")
		}
	}
	providerConfig, err := json.Marshal(providers)
	if err != nil {
		return nil, errors.New("app: review provider identity is invalid")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	registry := cfg.Executors
	if registry == nil {
		registry = newExecutorRegistry()
	}
	engine := cfg.Engine
	if engine == nil {
		engine = dag.NewEngine(cfg.Store, registry, registry, dag.Options{})
	}
	poll := cfg.CancelPoll
	if poll <= 0 {
		poll = defaultCancelPoll
	}
	wait := cfg.CancelWait
	if wait <= 0 {
		wait = defaultCancelWait
	}
	mrLocks := cfg.MRLocks
	if mrLocks == nil {
		if cfg.Publisher != nil && cfg.Publisher.mrLocks != nil {
			mrLocks = cfg.Publisher.mrLocks
		} else {
			mrLocks = &workflowLocks{}
		}
	}
	return &ReviewService{
		store:          cfg.Store,
		gitlab:         cfg.GitLab,
		cipher:         cfg.Cipher,
		tokens:         newProjectTokenResolver(cfg.Cipher, cfg.SharedBotToken),
		workspace:      cfg.Workspace,
		git:            cfg.Git,
		engine:         engine,
		executors:      registry,
		profiles:       cfg.Profiles,
		rawProfiles:    cfg.RawProfiles,
		blocks:         cfg.Blocks,
		reviewDefaults: cfg.ReviewDefaults,
		prompts:        cfg.Prompts,
		clients:        cfg.Clients,
		catalog:        cfg.Catalog,
		overrides:      cfg.Overrides,
		agentRun:       cfg.AgentRun,
		tools:          cfg.Tools,
		skills:         cfg.Skills,
		providerNames:  cfg.AllowedProviders,
		providerConfig: providerConfig,
		extensions:     cfg.ProjectExtensions,
		testIdentity:   cfg.ExecutionIdentity,
		publisher:      cfg.Publisher,
		publicURL:      strings.TrimRight(cfg.PublicURL, "/"),
		status:         cfg.Status,
		mrLocks:        mrLocks,
		logger:         logger,
		now:            now,
		cancelPoll:     poll,
		cancelWait:     wait,
		queue:          cfg.Queue,
		targetGraphs:   newTargetGraphBuilder(cfg.Git),
		credentials:    cfg.Credentials,
	}, nil
}

// Handle dispatches review jobs. Permanent failures are logged and settled.
func (s *ReviewService) snapshotClients() review.ClientProvider {
	if s.catalog != nil {
		return s.catalog.Snapshot()
	}
	return s.clients
}

func (s *ReviewService) Handle(ctx context.Context, job *jobs.Job) error {
	if job == nil {
		return nil
	}
	var err error
	switch job.Kind {
	case "review.run":
		err = s.RunReview(ctx, job)
	case "review.cancel":
		err = s.CancelReview(ctx, job)
	case "review.candidate":
		err = s.RunCandidate(ctx, job)
	case "review.publish":
		err = s.RepublishReview(ctx, job)
	case "review.status":
		err = s.RunStatusJob(ctx, job)
	case "review.reaction":
		err = s.RunReactionJob(ctx, job)
	default:
		return nil
	}
	if err == nil || IsPermanentJob(err) {
		if err != nil {
			s.logger.Info("review job settled without retry", "job_id", job.ID, "kind", job.Kind, "error_class", jobSettleClass(err))
		}
		return nil
	}
	return err
}

type reviewRunPayload struct {
	ProjectID       int64  `json:"project_id"`
	MRIID           int64  `json:"mr_iid"`
	HeadSHA         string `json:"head_sha"`
	Generation      int64  `json:"generation"`
	Profile         string `json:"profile"`
	ProfileExplicit *bool  `json:"profile_explicit,omitempty"`
	Trigger         string `json:"trigger"`
	Full            bool   `json:"full"`
	NoteID          int64  `json:"note_id,omitempty"`
	ActivationSeq   int64  `json:"activation_seq,omitempty"`
}

type reviewCandidatePayload struct {
	ProjectID     int64  `json:"project_id"`
	MRIID         int64  `json:"mr_iid"`
	HeadSHA       string `json:"head_sha"`
	CandidateSeq  int64  `json:"candidate_seq"`
	Generation    int64  `json:"generation,omitempty"`
	ActivationSeq int64  `json:"activation_seq,omitempty"`
	Profile       string `json:"profile"`
	Trigger       string `json:"trigger"`
	Full          bool   `json:"full"`
}

type reviewCancelPayload struct {
	ProjectID  int64  `json:"project_id"`
	MRIID      int64  `json:"mr_iid"`
	Generation int64  `json:"generation"`
	Trigger    string `json:"trigger"`
	NoteID     int64  `json:"note_id,omitempty"`
}

type reviewPublishPayload struct {
	WorkflowID string `json:"workflow_id"`
}

func decodeReviewPayload(raw json.RawMessage, target any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(target); err != nil {
		return fmt.Errorf("%w: invalid review payload", ErrPermanentJob)
	}
	return nil
}

// RunCandidate executes one deferred review.candidate job. It reads only the
// MR and target-branch configuration, so a filtered event completes without a
// control write, status note, or cancellation of the active review. Acceptance
// activates the candidate and enqueues review.run in one store transaction.
func (s *ReviewService) RunCandidate(ctx context.Context, job *jobs.Job) error {
	var payload reviewCandidatePayload
	if err := decodeReviewPayload(job.Payload, &payload); err != nil {
		return err
	}
	if payload.ProjectID <= 0 || payload.MRIID <= 0 || !shaRE.MatchString(payload.HeadSHA) ||
		payload.CandidateSeq <= 0 || payload.Generation != 0 || payload.ActivationSeq != 0 {
		return PermanentJob(fmt.Errorf("invalid review.candidate payload"))
	}
	payload.HeadSHA = strings.ToLower(payload.HeadSHA)
	if strings.TrimSpace(job.ID) == "" || strings.TrimSpace(job.LeaseOwner) == "" || job.Attempts <= 0 {
		return PermanentJob(fmt.Errorf("review candidate job lease is required"))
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
	if err := consumerJobExists(ctx, s.store, job, "review.candidate", payload.ProjectID); err != nil {
		return err
	}
	project, token, err := s.projectToken(ctx, payload.ProjectID)
	if err != nil {
		return err
	}
	control, err := s.store.GetReviewControl(ctx, payload.ProjectID, payload.MRIID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PermanentJob(fmt.Errorf("review control is missing"))
		}
		return err
	}
	if control.BarrierSeq >= payload.CandidateSeq {
		// A newer run/cancel or this candidate's earlier activation already
		// consumed the event. No GitLab call and no control write is needed.
		s.logger.Info("review candidate already consumed",
			"project_id", project.ID, "mr_iid", payload.MRIID, "candidate_seq", payload.CandidateSeq)
		return nil
	}

	mr, docs, err := s.collectFilterInputs(ctx, project, token, payload.MRIID, payload.HeadSHA)
	if err != nil {
		if tokenRejected(err) {
			s.markProjectTokenRejected(ctx, project.ID, gitlab.StatusOf(err))
			s.noteTokenRejected(ctx, token, s.tokens.UsesShared(project), payload.ProjectID, payload.MRIID, control.Generation, payload.HeadSHA)
			return PermanentJob(err)
		}
		if errors.Is(err, ErrMRClosed) || errors.Is(err, ErrReviewSuperseded) {
			s.logger.Info("review candidate event is no longer applicable",
				"project_id", project.ID, "mr_iid", payload.MRIID, "error_class", jobSettleClass(err))
			return nil
		}
		if errors.Is(err, ErrInvalidRepoConfig) {
			s.noteInvalidRepoConfig(ctx, token, payload.ProjectID, payload.MRIID, payload.Generation, payload.HeadSHA)
			return PermanentJob(err)
		}
		return err
	}
	s.clearProjectTokenRejected(ctx, project.ID)
	cfg, err := resolveSecureReviewConfig(project, docs, s.reviewDefaults, s.profiles)
	if err != nil {
		if errors.Is(err, ErrInvalidRepoConfig) {
			s.noteInvalidRepoConfig(ctx, token, payload.ProjectID, payload.MRIID, payload.Generation, payload.HeadSHA)
		}
		return PermanentJob(err)
	}
	if reason := reviewFilterReason(payload.Trigger, mr, project, cfg.Settings); reason != "" {
		// The effective configuration rejected this event. Keep the active
		// review untouched; a later event can still supersede it.
		s.logger.Info("review candidate filtered after configuration merge",
			"project_id", project.ID, "mr_iid", payload.MRIID, "trigger", payload.Trigger, "reason", reason)
		return nil
	}

	// Activation bumps the control and writes the successor's queued status
	// row. Hold the shared per-MR lock so the bump cannot interleave with an
	// in-flight note write for the previous generation (#475).
	mrUnlock, err := mrLockRegistry(s.mrLocks).lock(ctx, reviewMRLockKey(payload.ProjectID, payload.MRIID))
	if err != nil {
		return err
	}
	// The job worker recovers panics and keeps running. Release on every path,
	// including a panic, or the registry entry would block every later note
	// write for this merge request until the process restarts.
	defer mrUnlock()
	runJobID, generation, err := s.store.ActivateReviewCandidate(ctx, store.ReviewCandidateActivation{
		JobID:        job.ID,
		LeaseOwner:   job.LeaseOwner,
		Attempts:     job.Attempts,
		ProjectID:    payload.ProjectID,
		MRIID:        payload.MRIID,
		HeadSHA:      payload.HeadSHA,
		CandidateSeq: payload.CandidateSeq,
	})
	switch {
	case errors.Is(err, store.ErrSuperseded):
		s.logger.Info("review candidate superseded before activation",
			"project_id", project.ID, "mr_iid", payload.MRIID, "candidate_seq", payload.CandidateSeq)
		return nil
	case errors.Is(err, store.ErrNotFound):
		return PermanentJob(fmt.Errorf("review control is missing"))
	case err != nil:
		return err
	}
	s.logger.Info("review candidate activated", "project_id", project.ID, "mr_iid", payload.MRIID,
		"candidate_seq", payload.CandidateSeq, "generation", generation, "job_id", runJobID)
	return nil
}

// collectFilterInputs reads only the MR and its target-branch repository
// configuration. The candidate filter decision must not require the full diff.
func (s *ReviewService) collectFilterInputs(ctx context.Context, project *store.Project, token string, mrIID int64, head string) (*gitlab.MergeRequest, review.RepoDocs, error) {
	mr, err := s.gitlab.GetMergeRequest(ctx, token, project.ID, mrIID)
	if err != nil {
		if gitlab.IsNotFound(err) {
			return nil, review.RepoDocs{}, PermanentJob(fmt.Errorf("%w: merge request not found", ErrMRClosed))
		}
		return nil, review.RepoDocs{}, err
	}
	if mr == nil || !isOpenState(mr.State) {
		return nil, review.RepoDocs{}, PermanentJob(fmt.Errorf("%w: state %s", ErrMRClosed, mrState(mr)))
	}
	if mr.TargetProjectID > 0 && mr.TargetProjectID != project.ID {
		return nil, review.RepoDocs{}, PermanentJob(fmt.Errorf("%w: target project mismatch", ErrReviewSuperseded))
	}
	if !strings.EqualFold(strings.TrimSpace(mr.SHA), head) {
		return nil, review.RepoDocs{}, PermanentJob(fmt.Errorf("%w: merge request head changed", ErrReviewSuperseded))
	}
	if strings.TrimSpace(mr.TargetBranch) == "" {
		return nil, review.RepoDocs{}, PermanentJob(fmt.Errorf("merge request target branch is empty"))
	}
	configDoc, err := s.rawDoc(ctx, token, project.ID, ".gitlab-review.yml", mr.TargetBranch)
	if err != nil {
		if errors.Is(err, ErrInvalidRepoConfig) {
			return nil, review.RepoDocs{}, PermanentJob(err)
		}
		return nil, review.RepoDocs{}, err
	}
	return mr, review.RepoDocs{GitLabReviewConfig: configDoc}, nil
}

// RunReview executes one review.run job.
// noteInvalidRepoConfig leaves a visible explanation on the MR. It is also
// used by the candidate path so automatic webhooks do not fail silently.
func (s *ReviewService) noteInvalidRepoConfig(ctx context.Context, token string, projectID, mrIID, generation int64, headSHA string) {
	if token == "" {
		return
	}
	// Prefer the single review note (#451). The status worker edits it with
	// the same text; only a run without a status row falls back to a new note,
	// serialized and generation-checked like every other note write (#475).
	if generation > 0 {
		if _, err := s.store.SetReviewStatusFinalBody(ctx, projectID, mrIID, generation, headSHA, invalidRepoConfigNote); err == nil {
			return
		}
	}
	if err := s.createFallbackMRNote(ctx, token, projectID, mrIID, generation, headSHA, invalidRepoConfigNote); err != nil {
		s.logger.Warn("invalid repository config note failed",
			"project_id", projectID, "mr_iid", mrIID, "error_class", errclass.Of(err))
	}
}

func (s *ReviewService) RunReview(ctx context.Context, job *jobs.Job) (err error) {
	var payload reviewRunPayload
	if err := decodeReviewPayload(job.Payload, &payload); err != nil {
		return err
	}
	if payload.ProjectID <= 0 || payload.MRIID <= 0 || payload.Generation <= 0 ||
		!shaRE.MatchString(payload.HeadSHA) || payload.NoteID < 0 || payload.ActivationSeq < 0 {
		return PermanentJob(fmt.Errorf("invalid review.run payload"))
	}
	payload.HeadSHA = strings.ToLower(payload.HeadSHA)
	if strings.TrimSpace(job.ID) == "" {
		return PermanentJob(fmt.Errorf("review job id is required"))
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
	if err := consumerJobExists(ctx, s.store, job, "review.run", payload.ProjectID); err != nil {
		return err
	}
	project, token, err := s.projectToken(ctx, payload.ProjectID)
	if err != nil {
		return err
	}
	// stage is a coarse marker for the failure log only.
	stage := "control"
	defer func() {
		if err == nil {
			return
		}
		authFailure := tokenRejected(err)
		// A retried job returns its error so the worker schedules another
		// attempt. Only the attempt that spends the retry budget is terminal;
		// leaving the row at running would strand the MR forever (#485).
		// ErrDeferred is not a failed attempt: the worker releases the lease
		// and extends the budget. If the deferral window itself expires,
		// recovery terminates the job; only running/publishing rows are later
		// reconciled by the unfinished scan, while a queued row is retried
		// only when its control is cancelled.
		exhausted := !IsPermanentJob(err) && !authFailure && !errors.Is(err, jobs.ErrDeferred) &&
			job.MaxAttempts > 0 && job.Attempts >= job.MaxAttempts
		if !IsPermanentJob(err) && !authFailure && !exhausted {
			return
		}
		if exhausted {
			// The worker cancels the handler when the lease is lost or the
			// process stops, and it does not call Fail afterwards. Recovery
			// then dead-letters the expired job without running the handler
			// again, so the terminal status must be written through a
			// detached bounded context even though ctx is cancelled (#485).
			settleCtx := ctx
			if ctx.Err() != nil {
				var cancel context.CancelFunc
				settleCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), reviewFailureSettleTimeout)
				defer cancel()
			}
			// A prepare failure after a cancel or a newer generation is a
			// consequence of that change, not a failure of this run (#679).
			if stage == "prepare" {
				if reason := s.noLongerCurrentReason(settleCtx, payload, err, true); reason != "" {
					s.logRunNoLongerCurrent(payload, reason, stage, err)
					s.settleRunSuperseded(settleCtx, payload, "")
					return
				}
			}
			s.logger.Warn("review run exhausted its retry budget",
				"project_id", payload.ProjectID, "mr_iid", payload.MRIID, "generation", payload.Generation,
				"attempts", job.Attempts, "max_attempts", job.MaxAttempts,
				"error_class", errclass.Of(err), "stage", stage)
			s.settleExhaustedRun(settleCtx, payload)
			return
		}
		// Permanent and auth failures keep their existing early exit: a
		// cancelled context means the job will be retried or recovered.
		if ctx.Err() != nil {
			return
		}
		// A run that lost its generation (cancelled, merged, superseded) is
		// settled by whoever took over; it is not an internal failure (#679).
		reason := ""
		if !authFailure {
			reason = s.noLongerCurrentReason(ctx, payload, err, stage == "prepare")
		}
		switch {
		case reason == "":
			s.logger.Warn("review run failed permanently",
				"project_id", payload.ProjectID, "mr_iid", payload.MRIID, "generation", payload.Generation,
				"error_class", errclass.Of(err), "stage", stage)
		case errors.Is(err, ErrReviewSuperseded) || errors.Is(err, ErrMRClosed):
			s.logRunNoLongerCurrent(payload, reason, stage, err)
		default:
			// The failure is a consequence of a cancel or a newer generation.
			s.logRunNoLongerCurrent(payload, reason, stage, err)
			s.settleRunSuperseded(ctx, payload, "")
			return
		}
		state, detail := reviewStatusFailed, reviewExecutionFailedReason
		switch {
		case authFailure:
			shared := s.tokens.UsesShared(project)
			detail, _ = tokenRejectedTexts(shared)
			s.noteTokenRejected(ctx, token, shared, payload.ProjectID, payload.MRIID, payload.Generation, payload.HeadSHA)
			s.markProjectTokenRejected(ctx, payload.ProjectID, gitlab.StatusOf(err))
		case errors.Is(err, ErrReviewSuperseded) || errors.Is(err, ErrMRClosed):
			state, detail = reviewStatusStale, "review is no longer current"
		case errors.Is(err, ErrRepositorySkillExcludedByMR):
			detail = repositorySkillExcludedDetail
		case errors.Is(err, ErrInvalidRepoConfig):
			detail = invalidRepoConfigDetail
			s.noteInvalidRepoConfig(ctx, token, payload.ProjectID, payload.MRIID, payload.Generation, payload.HeadSHA)
		}
		s.settleReviewStatus(ctx, payload.ProjectID, payload.MRIID, payload.Generation,
			job.Attempts, payload.HeadSHA, payload.Profile, state, detail,
			payload.NoteID, reviewAwardNone)
	}()
	control, err := s.currentControl(ctx, payload.ProjectID, payload.MRIID, payload.Generation, payload.HeadSHA)
	if err != nil {
		return err
	}
	// Claim application ownership before preparing a worktree or registering
	// an executor. A concurrent recovery or lease-reclaimed handler shares the
	// same job ID and must stop here; Engine.Run's late ErrAlreadyRunning would
	// let the loser unregister the winner's executor and delete its worktree.
	if !s.executors.Acquire(job.ID) {
		return jobs.ErrDeferred
	}
	defer s.executors.Release(job.ID)
	workflow, storedDossier, resumable, err := s.resumableWorkflow(ctx, job.ID, payload.Generation, payload.HeadSHA)
	if err != nil {
		return err
	}
	if workflow != nil && storedDossier != nil {
		if !review.DossierHasSupportedRepositorySkillCapability(storedDossier.Data) {
			var err error
			if resumable {
				err = s.cancelRepositorySkillWorkflow(ctx, workflow.ID)
			} else {
				if s.publisher != nil {
					_, _, err = s.publisher.rejectRepositorySkillPublication(ctx, s.store, workflow.ID)
				} else {
					err = s.skipPublication(ctx, workflow.ID, repositorySkillEvidenceReason)
				}
			}
			if err != nil {
				return err
			}
			return nil
		}
	}
	// The generation fence passed and this handler owns the workflow.
	s.setReviewStatus(ctx, project.ID, control.MRIID, payload.Generation, job.Attempts,
		payload.HeadSHA, payload.Profile, reviewStatusRunning, "")
	stage = "inputs"
	inputs, err := s.collectInputs(ctx, project, token, control.MRIID, payload.HeadSHA)
	if err != nil {
		return permanentTokenFailure(err)
	}
	s.clearProjectTokenRejected(ctx, project.ID)

	stage = "config"
	cfg, err := resolveSecureReviewConfig(project, inputs.RepoDocs, s.reviewDefaults, s.profiles)
	if err != nil {
		// A retrigger of the same head is a new generation. The previous
		// success status must not stay green when this generation cannot run.
		if errors.Is(err, ErrInvalidRepoConfig) {
			publishErr := s.publishPreWorkflowFailure(ctx, project, token, control, payload)
			if preWorkflowPublishRetryable(publishErr) {
				return fmt.Errorf("app: publish pre-workflow failure: %w", publishErr)
			}
		}
		return PermanentJob(err)
	}
	filtered := func() bool {
		if payload.ActivationSeq != 0 {
			return false
		}
		if reason := reviewFilterReason(payload.Trigger, inputs.MR, project, cfg.Settings); reason != "" {
			// Webhook filtering cannot read repository configuration without a
			// network call. When repo config is enabled the worker makes the final
			// decision here, after the target-branch config is merged. An
			// activated candidate already made that decision.
			s.logger.Info("review job filtered after configuration merge",
				"project_id", project.ID, "mr_iid", control.MRIID, "trigger", payload.Trigger, "reason", reason)
			s.settleReviewStatus(ctx, project.ID, control.MRIID, payload.Generation,
				job.Attempts, payload.HeadSHA, payload.Profile, reviewStatusStale,
				"review skipped: "+reason, payload.NoteID, reviewAwardNone)
			return true
		}
		return false
	}
	if workflow == nil && filtered() {
		return nil
	}
	configHash := reviewConfigHash(cfg)
	promptHash := s.prompts.Hash
	profileName, profileCfg, err := s.profileFor(ctx, project, payload.Profile, cfg.Profile, inputs.MR.Labels, profileExplicit(payload))
	if err != nil {
		return err
	}
	profile := review.Profile{Name: profileName, Config: profileCfg}
	profileHash := s.reviewProfileHash(profile)
	if workflow != nil && storedDossier != nil {
		var stored review.Dossier
		if json.Unmarshal(storedDossier.Data, &stored) == nil && stored.RepositorySkillProvenance != nil && stored.RepositorySkillProvenance.Mode == "repository" {
			lister, _ := s.store.(repositorySkillGrantLister)
			if err := repositorySkillProvenanceCurrent(ctx, lister, project, s.reviewDefaults, &stored, stored.RepositorySkillProvenance); err != nil {
				return s.cancelRepositorySkillWorkflow(ctx, workflow.ID)
			}
		}
	}
	// Always recompute the deny set from the current review diff before
	// deciding whether an old workflow can continue. Stored evidence is only
	// proof for a pinned recovery; a rebuilt execution (for example after
	// allow_repo_skills is enabled) must not inherit an empty or stale set.
	var repositoryDeny func(string) bool
	var repositoryExcluded []string
	if cfg.Settings.AllowRepoSkills {
		ignored := ignoredReviewPaths(inputs.Diffs, cfg.Settings.Ignore)
		denied, _, err := repositorySkillDenyPaths(&review.Dossier{
			Ignored:      ignored,
			IgnorePolicy: &review.IgnorePolicy{Version: review.IgnorePolicyVersion, Patterns: append([]string{}, cfg.Settings.Ignore...)},
		}, inputs.Diffs)
		if err != nil {
			return PermanentJob(errors.New("repository skill filter is unavailable"))
		}
		repositoryExcluded = make([]string, 0, len(denied))
		for name := range denied {
			repositoryExcluded = append(repositoryExcluded, name)
		}
		sort.Strings(repositoryExcluded)
		repositoryDeny, err = repositorySkillDenyFromEvidence(cfg.Settings.Ignore, repositoryExcluded)
		if err != nil {
			return PermanentJob(errors.New("repository skill filter is unavailable"))
		}
	}
	stage = "execution"
	execution, err := s.resolveReviewExecution(ctx, project, token, profile, inputs.MR.TargetBranch, repositoryDeny)
	if err != nil {
		if workflow != nil && storedDossier != nil && review.DossierUsesRepositorySkills(storedDossier.Data) {
			return s.cancelRepositorySkillWorkflow(ctx, workflow.ID)
		}
		return err
	}
	defer execution.releaseResolverSet()
	defer execution.cleanupRepositorySkills()
	var head, baseDir, workspaceIdentity, baseIdentity, indexSHA, indexSource string
	var indexEligible bool
	var cleanup func()
	prepare := func() error {
		var err error
		head, cleanup, err = s.prepareRun(ctx, project, token, control.MRIID, job.ID, payload.HeadSHA)
		if err != nil {
			return err
		}
		defer func() {
			if err != nil {
				cleanup()
			}
		}()
		var baseCleanup func()
		baseDir, baseIdentity, baseCleanup, err = s.prepareReviewBase(ctx, project, token, control.MRIID, job.ID, inputs.Version.StartSHA, inputs.MR.TargetBranch)
		if err != nil {
			return err
		}
		workspaceIdentity = s.workspaceMaterialIdentity(ctx, project.ID, baseDir, inputs.Version.StartSHA)
		if baseCleanup != nil {
			runCleanup := cleanup
			cleanup = func() {
				baseCleanup()
				runCleanup()
			}
		}
		if baseDir == "" {
			// The review still runs on the head checkout, but the missing base
			// is a coverage gap that must be visible in the dossier and summary.
			cfg.Warnings = append(cfg.Warnings, baseUnavailableWarning)
		}
		indexSHA, indexEligible, err = s.reviewIndexState(ctx, project.ID, inputs.Version.StartSHA, cfg.Settings.Ignore)
		if err != nil {
			return err
		}
		indexSource = ""
		if indexEligible {
			indexSource = review.IndexSourceWorkspace
		}
		return nil
	}
	// ensureGraph gives the review base a code graph of its own when the shared
	// index follows another commit. It is called only where the graph is used
	// (a resumed dossier that relied on it, or a new dossier with files), so an
	// empty or unusable run never pays for an index. The graph is closed by a
	// deferred call registered after the checkout cleanup, so it runs first.
	var graph *targetGraph
	graphTried := false
	ensureGraph := func() error {
		if indexEligible || graphTried || head == "" {
			return nil
		}
		graphTried = true
		if baseDir != "" && s.canBuildTargetGraph(execution, cfg.Settings.Ignore) {
			// An index can take minutes, and a successor generation may own this
			// MR by now. Do not start one for a run that is no longer current.
			if _, err := s.currentControl(ctx, project.ID, control.MRIID, payload.Generation, payload.HeadSHA); err != nil {
				return err
			}
		}
		built, err := s.useTargetGraph(ctx, project, ws, execution, job.ID, baseDir, inputs.Version.StartSHA, cfg.Settings.Ignore)
		if err != nil {
			return err
		}
		if built != nil {
			graph = built
			indexSHA, indexEligible, indexSource = strings.ToLower(inputs.Version.StartSHA), true, review.IndexSourceRun
		}
		return nil
	}
	// Terminal snapshots need publication checks, not a new worktree.
	stage = "prepare"
	if workflow == nil || resumable {
		if err := prepare(); err != nil {
			return err
		}
		defer cleanup()
		defer func() { graph.Close() }()
	}
	var previous *review.Dossier
	if workflow != nil {
		changed := false
		workspaceChanged := false
		if storedDossier == nil {
			changed = true
			workspaceChanged = true
		} else {
			previous = new(review.Dossier)
			if err := json.Unmarshal(storedDossier.Data, previous); err != nil {
				changed = true
			}
			policy := previous.IgnorePolicy
			if policy == nil || policy.Version != review.IgnorePolicyVersion || policy.Patterns == nil || !slices.Equal(policy.Patterns, cfg.Settings.Ignore) {
				changed = true
			}
			if err := review.ValidateDossier(previous); err != nil {
				changed = true
			}
			if !previous.WorkspaceProvenanceValid() {
				changed = true
				workspaceChanged = true
			}
			if configHash == "" || promptHash == "" || profileHash == "" ||
				previous.Metadata["config_hash"] != configHash || previous.Metadata["prompt_hash"] != promptHash ||
				previous.Metadata["profile_hash"] != profileHash ||
				(resumable && (workspaceIdentity == "" || previous.Metadata["workspace_identity"] != workspaceIdentity)) ||
				!s.matchesReviewExecution(project.ID, previous.Metadata["execution_identity"], execution.digest) ||
				workflow.Profile != profileName || workflow.ProjectID != project.ID || workflow.MRIID == nil || *workflow.MRIID != control.MRIID ||
				previous.Project.ID != project.ID || previous.MR.IID != control.MRIID ||
				previous.MR.TargetBranch != inputs.MR.TargetBranch ||
				previous.DiffVersion.BaseSHA == "" || previous.DiffVersion.StartSHA == "" ||
				!strings.EqualFold(previous.DiffVersion.BaseSHA, inputs.Version.BaseSHA) ||
				!strings.EqualFold(previous.DiffVersion.StartSHA, inputs.Version.StartSHA) ||
				!strings.EqualFold(previous.DiffVersion.HeadSHA, inputs.Version.HeadSHA) {
				changed = true
			}
			if !changed && resumable && previous.WorkspaceProvenanceValid() && previous.WorkspaceProvenance.MCPEligible {
				// The stored dossier promised a code graph. Every other check
				// passed, so only a missing graph can still stop this workflow:
				// rebuild it for this run before deciding the workspace changed.
				// A workflow that is being replaced anyway never pays for one.
				if err := ensureGraph(); err != nil {
					return err
				}
				if !indexEligible {
					changed = true
					workspaceChanged = true
				}
			}
		}
		if changed {
			// A successor generation may already own this MR. Re-check before
			// cancelling or detaching so a stale worker never touches it.
			if _, err := s.currentControl(ctx, project.ID, control.MRIID, payload.Generation, payload.HeadSHA); err != nil {
				return err
			}
			// The stored dossier was built for another configuration or prompt
			// bundle. Keep it for audit, cancel this workflow only, and free the
			// job mapping so this retry can record a fresh dossier.
			if resumable {
				var err error
				if workspaceChanged {
					err = s.cancelWorkspaceWorkflow(ctx, workflow.ID)
				} else {
					err = s.cancelWorkflow(ctx, workflow.ID)
				}
				if err != nil {
					return err
				}
			} else if workspaceChanged {
				if err := s.skipPublication(ctx, workflow.ID, workspaceEvidenceReason); err != nil {
					return err
				}
			}
			if err := s.store.DetachWorkflowJob(ctx, workflow.ID, job.ID); err != nil &&
				!errors.Is(err, store.ErrNotFound) {
				return err
			}
			s.logger.Info("review workflow superseded by configuration or prompt change",
				"workflow_id", workflow.ID, "job_id", job.ID)
			resumable = false
			workflow = nil
			previous = nil
			if filtered() {
				return nil
			}
		}
	}
	if workflow != nil && !resumable {
		snapshot, err := s.engine.Snapshot(ctx, workflow.ID)
		if err != nil {
			return err
		}
		return s.settleReviewSnapshot(ctx, payload, job.Attempts, workflow.ID, snapshot, cfg)
	}
	if workflow == nil && head == "" {
		if err := prepare(); err != nil {
			return err
		}
		defer cleanup()
		defer func() { graph.Close() }()
	}
	if !resumable {
		// Filtering happens first so an excluded update does not cancel a review.
		if err := s.cancelActive(ctx, control.ProjectID, control.MRIID, payload.Generation); err != nil {
			return err
		}
	}

	trigger := payload.Trigger
	if trigger == "" || trigger == "manual" {
		// "manual" is an ingress-only marker; persisted workflows use "api".
		trigger = "api"
	}
	var dossier *review.Dossier
	if workflow != nil {
		dossier = previous
		// Paths are runtime handles, not newly collected review materials.
		dossier.HeadDir, dossier.BaseDir = head, baseDir
	} else {
		executionIdentity, err := s.sealReviewExecution(project.ID, execution.digest)
		if err != nil {
			return err
		}
		files, ignored, summary, warnings := buildReviewFiles(inputs.Diffs, cfg.Settings.Ignore, cfg.Settings.MaxFiles, cfg.Settings.MaxDiffLines)
		ignoredOld, aliasComplete := ignoredOldPaths(inputs.Diffs, cfg.Settings.Ignore)
		cfg.Warnings = append(cfg.Warnings, warnings...)
		if len(files) == 0 {
			if _, err := s.currentControl(ctx, project.ID, control.MRIID, payload.Generation, payload.HeadSHA); err != nil {
				return err
			}
			return s.publishEmptyWithNote(ctx, project, token, control, payload.NoteID, inputs, cfg, summary, ignored)
		}
		if err := ensureGraph(); err != nil {
			return err
		}
		provenance := &review.WorkspaceProvenance{Version: review.WorkspaceProvenanceVersion, TargetSHA: inputs.Version.StartSHA}
		dossierWarnings := make([]string, 0, 3)
		contextDoc, contextBase, contextFound := s.contextDoc(ctx, project.ID)
		if contextDoc != "" {
			provenance.ContextBaseSHA = contextBase
		} else if contextFound {
			dossierWarnings = append(dossierWarnings, withoutContextWarning)
		}
		provenance.IndexSHA, provenance.MCPEligible = indexSHA, indexEligible
		if indexEligible {
			provenance.IndexSource = indexSource
		}
		if config.ReviewIgnoreRestricted(cfg.Settings.Ignore) && !indexEligible {
			dossierWarnings = append(dossierWarnings, withoutCodeGraphWarning)
		}
		repoDocs := filterRepoDocs(inputs.RepoDocs, cfg.Settings.Ignore)
		if warning := review.BackgroundBudgetWarning(&review.Dossier{
			Language: cfg.Settings.Language, CustomRules: cfg.Settings.CustomRules,
			RepoDocs: repoDocs, ContextDocs: contextDoc,
		}, cfg.Settings.MaxBackgroundRunes); warning != "" {
			dossierWarnings = append(dossierWarnings, warning)
		}
		cfg.Warnings = append(cfg.Warnings, dossierWarnings...)
		incremental := s.incrementalRange(ctx, project.ID, payload, control, payload.HeadSHA, files)
		dossier, err = review.BuildDossier(review.DossierInput{
			Project: review.ProjectRef{ID: project.ID, Path: project.PathWithNamespace, WebURL: project.WebURL},
			MR:      mrMeta(inputs.MR),
			DiffVersion: gitlab.Version{
				ID:       inputs.Version.ID,
				BaseSHA:  inputs.Version.BaseSHA,
				StartSHA: inputs.Version.StartSHA,
				HeadSHA:  inputs.Version.HeadSHA,
			},
			DiffSummary:               summary,
			Files:                     files,
			Ignored:                   ignored,
			IgnoredOldPaths:           ignoredOld,
			PathAliasInfo:             aliasComplete,
			IgnorePolicy:              &review.IgnorePolicy{Version: review.IgnorePolicyVersion, Patterns: append([]string{}, cfg.Settings.Ignore...)},
			WorkspaceProvenance:       provenance,
			RepositorySkillProvenance: execution.repository,
			RepositorySkillExcluded:   repositoryExcluded,
			Pipeline:                  inputs.Pipeline,
			Issues:                    inputs.Issues,
			RepoDocs:                  repoDocs,
			ContextDocs:               contextDoc,
			Warnings:                  append([]string(nil), cfg.Warnings...),
			Language:                  cfg.Settings.Language,
			CustomRules:               cfg.Settings.CustomRules,
			Incremental:               incremental,
			HeadDir:                   head,
			BaseDir:                   baseDir,
			Metadata: map[string]string{
				"trigger":            trigger,
				"base_sha":           inputs.Version.BaseSHA,
				"config_hash":        configHash,
				"prompt_hash":        promptHash,
				"profile_hash":       profileHash,
				"workspace_identity": workspaceIdentity,
				"base_identity":      baseIdentity,
				"execution_identity": executionIdentity,
				"requested_profile":  payload.Profile,
				"profile_explicit":   fmt.Sprint(profileExplicit(payload)),
				"note_id":            itoa(payload.NoteID),
			},
			GeneratedAt: s.now().UTC(),
		})
		if err != nil {
			return PermanentJob(fmt.Errorf("build dossier: %w", err))
		}
	}
	dossierData, err := review.MarshalDossier(dossier)
	if err != nil {
		return PermanentJob(fmt.Errorf("marshal dossier: %w", err))
	}
	dossierHash, err := review.DossierHash(dossier)
	if err != nil {
		return PermanentJob(fmt.Errorf("hash dossier: %w", err))
	}

	stage = "graph"
	graphCfg := review.GraphConfig{AllowedProviders: s.graphProviders()}
	spec, err := review.BuildGraph(profile, dossier, graphCfg)
	if err != nil {
		return PermanentJob(fmt.Errorf("build review graph: %w", err))
	}

	stage = "workflow"
	meta := map[string]string{
		"trigger":     trigger,
		"base_sha":    inputs.Version.BaseSHA,
		"fingerprint": reviewFingerprint(dossierHash, configHash, promptHash),
		"config_hash": configHash,
		"prompt_hash": promptHash,
		"profile":     profileName,
	}
	wfID, reused := "", false
	if workflow != nil {
		wfID, reused = workflow.ID, true
	} else {
		wfID, reused, err = s.store.CreateReviewWorkflow(ctx, sqlite.ReviewWorkflowRequest{
			JobID:              job.ID,
			Spec:               spec,
			Meta:               meta,
			DossierVersion:     review.DossierSchemaVersion,
			DossierHash:        dossierHash,
			DossierData:        dossierData,
			ExpectedGeneration: payload.Generation,
			ProjectID:          project.ID,
			MRIID:              control.MRIID,
			HeadSHA:            payload.HeadSHA,
		})
	}
	if err != nil {
		if errors.Is(err, store.ErrSuperseded) {
			s.logger.Info("review workflow superseded before creation", "project_id", project.ID, "mr_iid", payload.MRIID)
			return nil
		}
		if errors.Is(err, store.ErrIncompleteWorkflow) {
			return PermanentJob(fmt.Errorf("resume review workflow: %w", err))
		}
		return err
	}

	// A push may land between CreateReviewWorkflow and the event append.
	if _, err := s.currentControl(ctx, project.ID, control.MRIID, payload.Generation, payload.HeadSHA); err != nil {
		if IsPermanentJob(err) {
			s.logger.Info("review cancelling workflow", "workflow_id", wfID, "cause", "control_not_current")
			if cancelErr := s.engine.Cancel(context.WithoutCancel(ctx), wfID, "superseded"); cancelErr != nil && !errors.Is(cancelErr, dag.ErrNotFound) {
				s.logger.Warn("cancel superseded workflow failed", "workflow_id", wfID, "error_class", errclass.Of(cancelErr))
			}
			return nil
		}
		return err
	}

	if reused || resumable {
		// A retried job can reuse a workflow left with running nodes by a
		// crash; restart those nodes before Engine.Run rejects the graph.
		// Only this workflow: a global recovery could restart nodes of another
		// workflow that startup recovery is running.
		if err := s.engine.RecoverWorkflow(ctx, wfID); err != nil {
			return err
		}
	}

	diffIndex := dossierDiffIndex(gitlab.Version{
		BaseSHA:  dossier.DiffVersion.BaseSHA,
		StartSHA: dossier.DiffVersion.StartSHA,
		HeadSHA:  dossier.DiffVersion.HeadSHA,
	}, dossier)
	executor, err := review.NewExecutor(review.ExecutorDeps{
		Dossier:                  dossier,
		Profile:                  profile,
		Graph:                    graphCfg,
		Blocks:                   execution.blocks,
		Clients:                  s.snapshotClients(),
		Prompts:                  s.prompts,
		AgentRun:                 execution.agentRunner(s.agentRun),
		Snapshot:                 engineSnapshot(s.engine),
		Tools:                    execution.tools,
		Skills:                   execution.skills,
		Locate:                   locateFunc(diffIndex),
		Outbound:                 outboundSender(ws),
		RepositorySkillsVerified: execution.repositorySkillsVerified(),
		MaxBackgroundRunes:       cfg.Settings.MaxBackgroundRunes,
		Logger:                   s.logger,
	})
	if err != nil {
		return PermanentJob(fmt.Errorf("build review executor: %w", err))
	}
	s.executors.Register(wfID, executor)
	defer s.executors.Unregister(wfID)

	superseded, runErr := s.runWithControl(ctx, project.ID, control.MRIID, wfID, payload.Generation, payload.HeadSHA)
	if runErr != nil {
		return runErr
	}
	if err := sendOutbound(ctx, ws, func(context.Context) error { return nil }); err != nil {
		return err
	}
	if superseded {
		s.logger.Info("review superseded while running", "workflow_id", wfID)
		s.settleRunSuperseded(ctx, payload, wfID)
		return s.skipPublication(ctx, wfID, reviewSupersededReason)
	}

	snapshot, err := s.engine.Snapshot(ctx, wfID)
	if err != nil {
		return err
	}
	return s.settleReviewSnapshot(ctx, payload, job.Attempts, wfID, snapshot, cfg)
}

func (s *ReviewService) settleReviewSnapshot(ctx context.Context, payload reviewRunPayload, attempts int, wfID string, snapshot dag.WorkflowView, cfg effectiveReviewConfig) error {
	switch snapshot.Status {
	case dag.WorkflowCompleted:
		s.setReviewStatus(ctx, payload.ProjectID, payload.MRIID, payload.Generation, attempts,
			payload.HeadSHA, payload.Profile, reviewStatusPublishing, "")
		if err := s.publish(ctx, wfID); err != nil {
			if !errors.Is(err, workspace.ErrOutboundInvalidated) && !errors.Is(err, errDiscussionUnknown) {
				s.settlePublishFailure(ctx, payload, attempts, err)
			}
			return err
		}
		state, reaction := reviewStatusForVerdict(s.workflowVerdict(ctx, wfID))
		s.settleReviewStatus(ctx, payload.ProjectID, payload.MRIID, payload.Generation, attempts,
			payload.HeadSHA, payload.Profile, state, "", payload.NoteID, reaction)
		return nil
	case dag.WorkflowFailed:
		s.setReviewStatus(ctx, payload.ProjectID, payload.MRIID, payload.Generation, attempts,
			payload.HeadSHA, payload.Profile, reviewStatusPublishing, "")
		var publishErr error
		if cfg.Settings.PostFailureNote || cfg.Settings.CommitStatus {
			publishErr = s.publishFailure(ctx, wfID, snapshot)
		} else {
			publishErr = s.skipPublication(ctx, wfID, failureNoteDisabledReason)
		}
		s.settleReviewStatus(ctx, payload.ProjectID, payload.MRIID, payload.Generation, attempts,
			payload.HeadSHA, payload.Profile, reviewStatusFailed, "", payload.NoteID, reviewAwardFail)
		return publishErr
	case dag.WorkflowCancelled:
		publishErr := s.skipPublication(ctx, wfID, reviewCancelledReason)
		s.settleReviewStatus(ctx, payload.ProjectID, payload.MRIID, payload.Generation, attempts,
			payload.HeadSHA, payload.Profile, reviewStatusCancelled, "", payload.NoteID, reviewAwardNone)
		return publishErr
	default:
		return nil
	}
}

// noLongerCurrentReason says why a failed run no longer owns its merge
// request, or "" when it still does: the run failed as superseded or closed, or
// (checkControl) the control was cancelled or moved to another generation or
// head. Such a run is not a failure to warn about; whoever took over settles
// the merge request.
func (s *ReviewService) noLongerCurrentReason(ctx context.Context, payload reviewRunPayload, cause error, checkControl bool) string {
	switch {
	case errors.Is(cause, ErrMRClosed):
		return "merge_request_closed"
	case errors.Is(cause, ErrReviewSuperseded):
		return "superseded"
	case !checkControl:
		return ""
	}
	control, err := s.store.GetReviewControl(ctx, payload.ProjectID, payload.MRIID)
	if err != nil {
		return ""
	}
	switch {
	case control.Cancelled:
		return "cancelled"
	case control.Generation != payload.Generation || !strings.EqualFold(control.HeadSHA, payload.HeadSHA):
		return "superseded"
	}
	return ""
}

func (s *ReviewService) logRunNoLongerCurrent(payload reviewRunPayload, reason, stage string, cause error) {
	s.logger.Info("review run no longer current",
		"project_id", payload.ProjectID, "mr_iid", payload.MRIID, "generation", payload.Generation,
		"reason", reason, "stage", stage, "error_class", errclass.Of(cause))
}

// settleRunSuperseded writes a terminal state only while this generation still
// owns the MR. A successor's status is left untouched.
func (s *ReviewService) settleRunSuperseded(ctx context.Context, payload reviewRunPayload, workflowID string) {
	control, err := s.store.GetReviewControl(ctx, payload.ProjectID, payload.MRIID)
	if err != nil || control.Generation != payload.Generation {
		return
	}
	state := reviewStatusStale
	detail := "merge request changed before publication"
	if control.Cancelled {
		state = reviewStatusCancelled
		detail = "review cancelled"
	}
	noteID := payload.NoteID
	if noteID <= 0 {
		noteID = s.workflowNoteID(ctx, workflowID)
	}
	s.settleReviewStatus(ctx, payload.ProjectID, payload.MRIID, payload.Generation, 0,
		payload.HeadSHA, payload.Profile, state, detail, noteID, reviewAwardNone)
}

// settlePublishFailure records a failed or stale publication without changing
// the workflow verdict.
func (s *ReviewService) settlePublishFailure(ctx context.Context, payload reviewRunPayload, attempt int, cause error) {
	state := reviewStatusFailed
	reaction := reviewAwardFail
	detail := "publication failed"
	if errors.Is(cause, ErrStalePublication) {
		state = reviewStatusStale
		reaction = reviewAwardNone
		detail = "review is no longer current"
	}
	s.settleReviewStatus(ctx, payload.ProjectID, payload.MRIID, payload.Generation, attempt,
		payload.HeadSHA, payload.Profile, state, detail, payload.NoteID, reaction)
}

// settleExhaustedRun settles the terminal failed state of a review.run job
// that spent its retry budget. The worker will not call the handler again, so
// this is the last chance to leave a visible third state (#485). The shared
// per-MR lock serializes the write with publication, status and commands, and
// the generation/head fence leaves a successor generation's note untouched.
func (s *ReviewService) settleExhaustedRun(ctx context.Context, payload reviewRunPayload) {
	warn := func(step string, err error) {
		s.logger.Warn("review run failure settlement failed",
			"project_id", payload.ProjectID, "mr_iid", payload.MRIID,
			"generation", payload.Generation, "step", step, "error_class", errclass.Of(err))
	}
	unlock, err := mrLockRegistry(s.mrLocks).lock(ctx, reviewMRLockKey(payload.ProjectID, payload.MRIID))
	if err != nil {
		warn("lock", err)
		return
	}
	defer unlock()
	control, err := s.store.GetReviewControl(ctx, payload.ProjectID, payload.MRIID)
	if err != nil {
		warn("control", err)
		return
	}
	if control.Cancelled || control.Generation != payload.Generation ||
		!strings.EqualFold(control.HeadSHA, payload.HeadSHA) {
		return
	}
	// A run whose workflow already completed is owned by publication
	// recovery: declaring it failed would hide a finished review (#485).
	if s.reviewRunCompleted(ctx, payload) {
		return
	}
	row, err := s.store.GetReviewStatus(ctx, payload.ProjectID, payload.MRIID)
	if err != nil {
		warn("status", err)
		return
	}
	if row.Generation != payload.Generation || terminalReviewStatus(row.State) {
		return
	}
	if payload.NoteID > 0 {
		defer s.setReviewReaction(ctx, payload.ProjectID, payload.MRIID, payload.NoteID,
			payload.Generation, reviewAwardNone)
	}
	ws := s.workspace.Get(payload.ProjectID)
	_, token, err := s.projectToken(ctx, payload.ProjectID)
	if err != nil {
		// The failed goal below stays durable and its status job retries the
		// note once the credential is usable again.
		warn("token", err)
		token = ""
	}
	if err := s.settleFailedStatusVisit(ctx, ws, row, payload.ProjectID, token, reviewExecutionFailedReason); err != nil {
		warn("note", err)
	}
}

// reviewRunCompleted reports whether this run's own workflow already reached
// the completed state. The dossier carries the generation because the workflow
// row does not store it.
func (s *ReviewService) reviewRunCompleted(ctx context.Context, payload reviewRunPayload) bool {
	wf, err := s.store.LatestReviewWorkflow(ctx, payload.ProjectID, payload.MRIID)
	if err != nil {
		return false
	}
	if wf == nil || wf.Status != string(dag.WorkflowCompleted) {
		return false
	}
	record, err := s.store.GetWorkflowDossier(ctx, wf.ID)
	if err != nil {
		return false
	}
	return record != nil && record.Generation == payload.Generation
}
