package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LeXwDeX/tribunal/internal/config"
	"github.com/LeXwDeX/tribunal/internal/errclass"
	"github.com/LeXwDeX/tribunal/internal/gitlab"
	"github.com/LeXwDeX/tribunal/internal/jobs"
	"github.com/LeXwDeX/tribunal/internal/llm"
	"github.com/LeXwDeX/tribunal/internal/mcp"
	"github.com/LeXwDeX/tribunal/internal/repo"
	"github.com/LeXwDeX/tribunal/internal/review"
	"github.com/LeXwDeX/tribunal/internal/secret"
	"github.com/LeXwDeX/tribunal/internal/skill"
	"github.com/LeXwDeX/tribunal/internal/store"
	"github.com/LeXwDeX/tribunal/internal/store/sqlite"
	"github.com/LeXwDeX/tribunal/internal/workspace"
	"github.com/LeXwDeX/tribunal/pkg/dag"
	"github.com/LeXwDeX/tribunal/prompts"
)

// repoGit adapts repo.Git to the app git surface.
type repoGit struct {
	git *repo.Git
}

func (r repoGit) EnsureMirror(ctx context.Context, dir, remoteURL string, a repo.Auth) error {
	return r.git.EnsureMirror(ctx, dir, remoteURL, a)
}

func (r repoGit) Fetch(ctx context.Context, mirror string, a repo.Auth, refspecs ...string) error {
	return r.git.Fetch(ctx, mirror, a, refspecs...)
}

func (r repoGit) Resolve(ctx context.Context, dir, ref string) (string, error) {
	return r.git.Resolve(ctx, dir, ref)
}

func (r repoGit) AddWorktree(ctx context.Context, mirror, dir, sha string) error {
	return r.git.AddWorktree(ctx, mirror, dir, sha)
}

func (r repoGit) RemoveWorktree(ctx context.Context, mirror, dir string) error {
	return r.git.RemoveWorktree(ctx, mirror, dir)
}

func (r repoGit) Checkout(ctx context.Context, dir, sha string) error {
	return r.git.Checkout(ctx, dir, sha)
}

func (r repoGit) ChangedFiles(ctx context.Context, dir, from, to string) ([]string, error) {
	return r.git.ChangedFiles(ctx, dir, from, to)
}

func (r repoGit) IsAncestor(ctx context.Context, dir, ancestor, descendant string) (bool, error) {
	return r.git.IsAncestor(ctx, dir, ancestor, descendant)
}

func (r repoGit) MergeRequestRefs(ctx context.Context, mirror string) ([]repo.MergeRequestRef, error) {
	return r.git.MergeRequestRefs(ctx, mirror)
}

func (r repoGit) DeleteMergeRequestRefs(ctx context.Context, mirror string, refs []repo.MergeRequestRef) (int, error) {
	return r.git.DeleteMergeRequestRefs(ctx, mirror, refs)
}

func (r repoGit) GC(ctx context.Context, mirror string) error {
	return r.git.GC(ctx, mirror)
}

// RuntimeDeps allows tests and the main package to replace external systems.
// Required fields are Store, Cipher, and GitLab.
type RuntimeDeps struct {
	Store  *sqlite.Store
	Cipher *secret.Cipher
	GitLab GitLabService
	// SharedBotToken is the instance-wide GitLab bot token. Empty keeps the
	// per-project-only behavior. It is never logged or persisted.
	SharedBotToken string
	// ProvisioningToken manages webhooks for shared projects. It is never used
	// for review reads or notes and is never logged or persisted.
	ProvisioningToken string
	LLM               review.ClientProvider
	MCP               *mcp.Manager
	Skills            review.SkillProvider
	Workspace         *workspace.Manager
	Git               GitOps
	Prompts           prompts.Bundle
	Logger            *slog.Logger
	Now               func() time.Time
}

// Runtime is the composition root below main: store-backed dependencies,
// services, the job handler set, recovery, and the feedback ticker.
type Runtime struct {
	cfg        *config.Config
	store      *sqlite.Store
	cipher     *secret.Cipher
	gitlab     GitLabService
	workspace  *workspace.Manager
	git        GitOps
	engine     *dag.Engine
	executors  *executorRegistry
	projects   *ProjectService
	webhooks   *WebhookService
	commands   *CommandWorker
	catchUp    *CatchUpService
	reviews    *ReviewService
	workspaces *WorkspaceService
	feedback   *FeedbackService
	retention  *RetentionService
	runCleanup *RunCleanupService
	publisher  *Publisher
	worker     *ReviewWorker
	// mrLocks is the process-wide per-merge-request registry shared by review
	// publication, status writing and every generation-bump path (#475).
	mrLocks     *workflowLocks
	lifecycle   *Lifecycle
	mcp         *mcp.Manager
	projectExts *ProjectExtensionResolver
	skillBinder *projectAwareSkillProvider
	clients     review.ClientProvider
	catalog     *llm.Catalog
	skills      *skill.Loader
	logger      *slog.Logger
	now         func() time.Time

	startOnce sync.Once
	startStop context.CancelFunc
	startDone chan struct{}
}

// NewRuntime validates configuration and constructs every application service.
func NewRuntime(ctx context.Context, cfg *config.Config, deps RuntimeDeps) (*Runtime, error) {
	if cfg == nil {
		return nil, errors.New("app: runtime configuration is required")
	}
	if deps.Store == nil || deps.Cipher == nil || deps.GitLab == nil {
		return nil, errors.New("app: runtime store, cipher, and GitLab client are required")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	botUsernames := mergeSharedBotUsername(ctx, deps.GitLab, deps.SharedBotToken, cfg.GitLab.BotUsernames, logger)
	bundle := deps.Prompts
	if bundle.Files == nil {
		loaded, err := prompts.Load(cfg.PromptsDir)
		if err != nil {
			return nil, fmt.Errorf("app: load prompts: %w", err)
		}
		bundle = loaded
	}
	gitBackend := deps.Git
	if gitBackend == nil {
		gitBackend = repoGit{git: &repo.Git{Bin: cfg.Workspace.GitBin}}
	}
	workspaceManager := deps.Workspace
	if workspaceManager == nil {
		workspaceManager = workspace.NewManager(cfg.Workspace.Root, &repo.Git{Bin: cfg.Workspace.GitBin})
	}
	clients := deps.LLM
	var modelCatalog *llm.Catalog
	if clients == nil {
		catalog, err := llm.NewCatalog(ctx, cfg.Providers, deps.Store, llm.WithRecorder(deps.Store), llm.WithEgress(cfg.LLM.Egress))
		if err != nil {
			return nil, fmt.Errorf("app: build LLM registry: %w", err)
		}
		clients = catalog
		modelCatalog = catalog
	}
	platformMCP, err := loadPlatformMCP(cfg)
	if err != nil {
		return nil, err
	}
	// The resolver owns the database rows. Keep the file configuration aside so
	// a platform extension deleted at runtime is not resurrected from the
	// startup snapshot.
	fileMCP := mcp.Merge(platformMCP, mcp.Config{})
	if err := seedDefaultExtensions(ctx, cfg, deps.Store, workspaceManager, logger, now); err != nil {
		return nil, err
	}
	blocks, platformMCP, _, err := loadStoredPlatformExtensions(
		ctx, deps.Store, cfg.Blocks, platformMCP, cfg.Skills.Dirs, deniedEnvNames(cfg)...)
	if err != nil {
		return nil, err
	}
	skillProvider := deps.Skills
	var loader *skill.Loader
	if skillProvider == nil {
		// Stored platform skills are appended by the project resolver on every
		// build, so the process snapshot only carries file configuration.
		created, err := skill.New(skill.Options{PlatformDirs: cfg.Skills.Dirs})
		if err != nil {
			return nil, fmt.Errorf("app: load skills: %w", err)
		}
		loader = created
		skillProvider = NewSkillProvider(created)
	}
	platformSkills, err := deps.Store.ListSkills(ctx, store.ScopePlatform, nil)
	if err != nil {
		return nil, fmt.Errorf("app: load platform skills: %w", err)
	}
	skillProvider = withoutDisabledSkills(skillProvider, disabledSkillNames(platformSkills))
	mcpManager := deps.MCP
	ownedMCP := false
	if mcpManager == nil {
		created, err := mcp.New(mcp.Options{
			Platform:  platformMCP,
			Workspace: cfg.Workspace.Root,
			DeniedEnv: deniedEnvNames(cfg),
			Now:       now,
		})
		if err != nil {
			return nil, fmt.Errorf("app: build MCP manager: %w", err)
		}
		mcpManager = created
		ownedMCP = true
	}

	executors := newExecutorRegistry()
	executors.SetProjectLookup(func(ctx context.Context, workflowID string) (int64, error) {
		workflow, err := deps.Store.GetWorkflow(ctx, workflowID)
		if err != nil {
			return 0, err
		}
		if workflow == nil {
			return 0, fmt.Errorf("workflow %q is missing", workflowID)
		}
		if workflow.ProjectID <= 0 {
			return 0, fmt.Errorf("workflow %q has no project", workflowID)
		}
		return workflow.ProjectID, nil
	})
	engine := dag.NewEngine(deps.Store, executors, executors, dag.Options{
		MaxConcurrentNodes: cfg.Engine.MaxConcurrentNodes,
		DefaultNodeTimeout: cfg.Engine.DefaultNodeTimeout,
		Clock:              now,
		Logger:             logger,
	})
	// One per-merge-request lock registry is shared by the publisher, the
	// review service, the dispatcher, the command worker and catch-up so
	// generation bumps cannot interleave with remote note writes. Webhook
	// ingress only records the delivery and enqueue in one DB transaction and
	// does not take this lock, keeping its 900ms processing budget (#475).
	mrLocks := &workflowLocks{}
	publisher, err := NewPublisher(PublisherConfig{
		Store:          deps.Store,
		Workspace:      workspaceManager,
		GitLab:         deps.GitLab,
		Git:            gitBackend,
		Cipher:         deps.Cipher,
		SharedBotToken: deps.SharedBotToken,
		Engine:         engine,
		ReviewDefaults: cfg.ReviewDefaults,
		Profiles:       cfg.Profiles,
		PromptsHash:    bundle.Hash,
		PublicURL:      cfg.Server.PublicURL,
		Logger:         logger,
		Now:            now,
		MRLocks:        mrLocks,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	publisher.catalog = modelCatalog
	toolProvider := NewMCPToolProvider(mcpManager, blocks)
	projectExts, err := NewProjectExtensionResolver(ProjectExtensionResolverConfig{
		Store: deps.Store,
		// File blocks are the base; the resolver overlays the current platform
		// and project database rows on every build.
		Blocks:     cfg.Blocks,
		MCP:        fileMCP,
		SkillDirs:  cfg.Skills.Dirs,
		Workspace:  workspaceManager.Root(),
		DeniedEnv:  deniedEnvNames(cfg),
		Now:        now,
		Logger:     logger,
		BaseSkills: skillProvider,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	// Workspace indexing uses the project manager built from the effective
	// platform and project configuration.
	mcpFactory := func(ctx context.Context, projectID int64) (*mcp.Manager, error) {
		set, err := projectExts.ForProject(ctx, projectID)
		if err != nil {
			return nil, err
		}
		if set.mcp == nil {
			set.release()
			return mcpManager, nil
		}
		// The caller uses the manager for the duration of this context; keep
		// the set alive until then so an invalidation cannot close it early.
		releaseSetOnContextDone(ctx, set)
		return set.mcp, nil
	}
	projectTools := &projectAwareToolProvider{resolver: projectExts, base: toolProvider}
	projectSkills := &projectAwareSkillProvider{resolver: projectExts, base: skillProvider, blocks: blocks}
	reviewBlocks := projectBindingStubs(blocks)
	statusFeed := newStatusReporter(deps.GitLab, logger)
	// Configured names only: user models are resolved from the catalog at
	// call time and never enter the profile hash (#299).
	allowedProviders := providerNames(cfg.Providers)
	// One credential health registry is shared by the review service (which
	// records rejections seen by side-effect writes) and the project service
	// (which records the periodic token check and reports the snapshot).
	credentials := NewCredentialHealthRegistry(now)
	reviews, err := NewReviewService(ReviewServiceConfig{
		Store:             deps.Store,
		Queue:             deps.Store,
		GitLab:            deps.GitLab,
		Cipher:            deps.Cipher,
		SharedBotToken:    deps.SharedBotToken,
		Credentials:       credentials,
		Workspace:         workspaceManager,
		Git:               gitBackend,
		Engine:            engine,
		Executors:         executors,
		Profiles:          cfg.Profiles,
		Blocks:            reviewBlocks,
		ReviewDefaults:    cfg.ReviewDefaults,
		Prompts:           bundle,
		Clients:           clients,
		Catalog:           modelCatalog,
		Overrides:         deps.Store,
		RawProfiles:       cfg.RawProfiles,
		Tools:             projectTools,
		Skills:            projectSkills,
		Publisher:         publisher,
		Status:            statusFeed,
		MRLocks:           mrLocks,
		AllowedProviders:  allowedProviders,
		ProviderConfigs:   cloneProviderConfigs(cfg.Providers),
		ProjectExtensions: projectExts,
		PublicURL:         cfg.Server.PublicURL,
		Logger:            logger,
		Now:               now,
		CancelPoll:        2 * time.Second,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	workspaces, err := NewWorkspaceService(WorkspaceServiceConfig{
		Store:          deps.Store,
		Queue:          deps.Store,
		GitLab:         deps.GitLab,
		Cipher:         deps.Cipher,
		SharedBotToken: deps.SharedBotToken,
		Workspace:      workspaceManager,
		Git:            gitBackend,
		Engine:         engine,
		Executors:      executors,
		Profiles:       cfg.Profiles,
		Blocks:         reviewBlocks,
		ReviewDefaults: cfg.ReviewDefaults,
		Prompts:        bundle,
		Clients:        clients,
		Catalog:        modelCatalog,
		Tools:          projectTools,
		Skills:         projectSkills,
		ContextRefresh: cfg.Workspace.ContextRefresh,
		MCP:            mcpFactory,
		Logger:         logger,
		Now:            now,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	feedback, err := NewFeedbackService(FeedbackServiceConfig{
		Store:          deps.Store,
		GitLab:         deps.GitLab,
		Cipher:         deps.Cipher,
		SharedBotToken: deps.SharedBotToken,
		Git:            gitBackend,
		Workspace:      workspaceManager,
		Logger:         logger,
		Now:            now,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	retention, err := NewRetentionService(RetentionConfig{
		Store:             deps.Store,
		LLMCallRetention:  cfg.Storage.LLMCallRetention,
		DeliveryRetention: cfg.Storage.DeliveryRetention,
		JobRetention:      cfg.Storage.JobRetention,
		ContextVersions:   cfg.Storage.ContextVersions,
		Logger:            logger,
		Now:               now,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	worker, err := NewReviewWorker(reviews, workspaces)
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	var maintenance RunCleanupMaintenance
	if candidate, ok := gitBackend.(RunCleanupMaintenance); ok {
		maintenance = candidate
	}
	runCleanup, err := NewRunCleanupService(RunCleanupConfig{
		Store:            deps.Store,
		Workspace:        workspaceManager,
		Git:              gitBackend,
		Maintenance:      maintenance,
		After:            cfg.Workspace.RunCleanupAfter,
		DossierRetention: cfg.Storage.JobRetention,
		MaxBytes:         cfg.Workspace.MaxBytes,
		ReclaimAfter:     cfg.Workspace.ReclaimAfter,
		Logger:           logger,
		Now:              now,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	projects, err := NewProjectService(ProjectServiceConfig{
		Store:             deps.Store,
		GitLab:            deps.GitLab,
		Cipher:            deps.Cipher,
		Profiles:          cfg.Profiles,
		PublicURL:         cfg.Server.PublicURL,
		SharedBotToken:    deps.SharedBotToken,
		ProvisioningToken: deps.ProvisioningToken,
		Workspace:         workspaceManager,
		ProjectExtensions: projectExts,
		GitLabURL:         cfg.GitLab.URL,
		ProbeRemote: func(ctx context.Context, remoteURL, token string) (string, error) {
			git := &repo.Git{Bin: cfg.Workspace.GitBin}
			return git.RemoteHEAD(ctx, remoteURL, repo.Auth{Token: token})
		},
		ValidationTimeout: cfg.GitLab.RequestTimeout,
		PrecheckCacheTTL:  cfg.Limits.PrecheckCacheTTL,
		Credentials:       credentials,
		DenialFloor:       DefaultPrecheckDenialFloor,
		Logger:            logger,
		Now:               now,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	webhooks, err := NewWebhookService(WebhookServiceConfig{
		Store:          deps.Store,
		Workspace:      workspaceManager,
		Cipher:         deps.Cipher,
		Profiles:       cfg.Profiles,
		ReviewDefaults: cfg.ReviewDefaults,
		BotUsernames:   botUsernames,
		Logger:         logger,
		Now:            now,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	commands, err := NewCommandWorker(CommandWorkerConfig{
		Store:                 deps.Store,
		Workspace:             workspaceManager,
		GitLab:                deps.GitLab,
		Cipher:                deps.Cipher,
		SharedBotToken:        deps.SharedBotToken,
		Profiles:              cfg.Profiles,
		BotUsernames:          botUsernames,
		MentionMinAccessLevel: cfg.GitLab.MentionMinAccessLevel,
		ReviewDefaults:        cfg.ReviewDefaults,
		Logger:                logger,
		MRLocks:               mrLocks,
	})
	if err != nil {
		if ownedMCP {
			_ = mcpManager.Close()
		}
		return nil, err
	}
	// The scan needs the optional bulk MR listing; a GitLab client without it
	// (a test double) simply has no catch-up.
	var catchUp *CatchUpService
	if lister, ok := deps.GitLab.(OpenMergeRequestLister); ok {
		catchUp, err = NewCatchUpService(CatchUpServiceConfig{
			Store:             deps.Store,
			GitLab:            lister,
			Webhooks:          webhooks,
			Workspace:         workspaceManager,
			Cipher:            deps.Cipher,
			SharedBotToken:    deps.SharedBotToken,
			ProvisioningToken: deps.ProvisioningToken,
			Settings:          cfg.GitLab.CatchUp,
			Logger:            logger,
			MRLocks:           mrLocks,
		})
		if err != nil {
			if ownedMCP {
				_ = mcpManager.Close()
			}
			return nil, err
		}
	}
	return &Runtime{
		cfg:         cfg,
		store:       deps.Store,
		cipher:      deps.Cipher,
		gitlab:      deps.GitLab,
		workspace:   workspaceManager,
		git:         gitBackend,
		engine:      engine,
		executors:   executors,
		projects:    projects,
		webhooks:    webhooks,
		commands:    commands,
		catchUp:     catchUp,
		reviews:     reviews,
		workspaces:  workspaces,
		feedback:    feedback,
		retention:   retention,
		runCleanup:  runCleanup,
		publisher:   publisher,
		worker:      worker,
		mrLocks:     mrLocks,
		lifecycle:   &Lifecycle{},
		mcp:         mcpManager,
		projectExts: projectExts,
		skillBinder: projectSkills,
		clients:     clients,
		catalog:     modelCatalog,
		skills:      loader,
		logger:      logger,
		now:         now,
		startDone:   make(chan struct{}),
	}, nil
}

func cloneProviderConfigs(providers map[string]config.ProviderConfig) map[string]config.ProviderConfig {
	out := make(map[string]config.ProviderConfig, len(providers))
	for name, cfg := range providers {
		out[name] = cfg
	}
	return out
}

func loadPlatformMCP(cfg *config.Config) (mcp.Config, error) {
	if strings.TrimSpace(cfg.MCP.Config) == "" {
		return mcp.Config{MCPServers: map[string]mcp.ServerConfig{}}, nil
	}
	loaded, err := mcp.LoadFile(cfg.MCP.Config)
	if err != nil {
		return mcp.Config{}, fmt.Errorf("app: load MCP configuration: %w", err)
	}
	return loaded, nil
}

// DeniedEnvNames exposes the environment variables that MCP servers must
// never inherit: provider keys and platform secrets.
func DeniedEnvNames(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	return deniedEnvNames(cfg)
}

func deniedEnvNames(cfg *config.Config) []string {
	var names []string
	for _, provider := range cfg.Providers {
		if provider.APIKeyEnv != "" {
			names = append(names, provider.APIKeyEnv)
		}
	}
	for _, name := range []string{cfg.Secrets.MasterKeyEnv, cfg.Auth.BootstrapTokenEnv, cfg.GitLab.BotTokenEnv, cfg.GitLab.ProvisioningTokenEnv} {
		if name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// botIdentityLookup is the minimal GitLab surface for resolving the shared
// bot's username.
type botIdentityLookup interface {
	CurrentUser(ctx context.Context, token string) (*gitlab.User, error)
}

// mergeSharedBotUsername adds the resolved shared-bot username to the
// configured self-trigger filter. A failed lookup is logged and does not block
// startup: the health endpoint reports the credential state, and operators can
// pin the name in gitlab.bot_usernames. No token value is logged.
func mergeSharedBotUsername(ctx context.Context, client botIdentityLookup, token string, configured []string, logger *slog.Logger) []string {
	names := append([]string(nil), configured...)
	if token == "" || client == nil {
		return names
	}
	user, err := client.CurrentUser(ctx, token)
	if err != nil {
		logger.Warn("shared bot identity lookup failed; set gitlab.bot_usernames to the shared bot username", "status", gitlab.StatusOf(err))
		return names
	}
	if user == nil || strings.TrimSpace(user.Username) == "" {
		return names
	}
	for _, name := range names {
		if name == user.Username {
			return names
		}
	}
	return append(names, user.Username)
}

func providerNames(providers map[string]config.ProviderConfig) []string {
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Store returns the shared SQLite store.
func (r *Runtime) Store() *sqlite.Store { return r.store }

// Projects returns the project administration service.
func (r *Runtime) Projects() *ProjectService { return r.projects }

// Webhooks returns the webhook ingress service.
func (r *Runtime) Webhooks() *WebhookService { return r.webhooks }

// Commands returns the review command worker.
func (r *Runtime) Commands() *CommandWorker { return r.commands }

// Reviews returns the review orchestration service.
func (r *Runtime) Reviews() *ReviewService { return r.reviews }

// WorkspaceService returns the onboarding and refresh service.
func (r *Runtime) WorkspaceService() *WorkspaceService { return r.workspaces }

// WorkspaceManager exposes the shared per-project workspace lock and
// directory owner. Context projections must reuse it instead of opening a
// second manager.
func (r *Runtime) WorkspaceManager() *workspace.Manager { return r.workspace }

// MRLocks returns the process-wide per-merge-request lock registry, so
// constructors outside the runtime (the dispatcher) share it (#475).
func (r *Runtime) MRLocks() *workflowLocks { return r.mrLocks }

// Feedback returns the feedback collector.
func (r *Runtime) Feedback() *FeedbackService { return r.feedback }

// Retention returns the periodic cleanup service.
func (r *Runtime) Retention() *RetentionService { return r.retention }

// RunCleanup returns the periodic stale-run cleanup service.
func (r *Runtime) RunCleanup() *RunCleanupService { return r.runCleanup }

// Publisher exposes manual republish for the review API.
func (r *Runtime) Publisher() *Publisher { return r.publisher }

// MCPManager returns the shared MCP manager used by the extension tester.
func (r *Runtime) MCPManager() *mcp.Manager { return r.mcp }

// ProjectExtensions returns the project-scoped extension resolver used when
// building review executors.
func (r *Runtime) ProjectExtensions() *ProjectExtensionResolver { return r.projectExts }

// LLMClients returns the provider client registry used by the admin probe.
func (r *Runtime) LLMClients() review.ClientProvider { return r.clients }

// Models returns the runtime model catalog when the runtime built one.
func (r *Runtime) Models() *llm.Catalog { return r.catalog }

// RefreshModels rebuilds changed user-model clients after a model write.
func (r *Runtime) RefreshModels(ctx context.Context) error {
	if r.catalog == nil {
		return nil
	}
	return r.catalog.Refresh(ctx)
}

// Lifecycle returns the worker readiness flag.
func (r *Runtime) Lifecycle() *Lifecycle { return r.lifecycle }

// Handlers returns every registered job handler.
func (r *Runtime) Handlers() map[string]jobs.Handler {
	handlers := r.worker.Handlers()
	handlers["review.command"] = r.commands.Handle
	return handlers
}

// Recover runs engine recovery, rebuilds review executors, and retries pending
// publications, then runs the catch-up scan for MR heads whose webhook was
// missed while the service was down (#362) and queues the refreshes that heal
// workspaces left stale by an ignore verdict from before #457 (#618). It must
// be called after the job worker starts. The catch-up setting is read once at
// startup.
func (r *Runtime) Recover(ctx context.Context) error {
	err := r.recoverThenCatchUp(ctx, r.engine.Recover, r.reviews.Recover)
	r.healStaleIgnoreBlocked(ctx)
	return err
}

// healStaleIgnoreBlocked queues the one-shot refreshes of workspaces whose
// stored "blocked by ignore policy" text no longer matches the current policy.
// It is best effort and never fails recovery: like the catch-up scan it runs
// even when recovery reported an error.
func (r *Runtime) healStaleIgnoreBlocked(ctx context.Context) {
	if r.workspaces == nil || ctx.Err() != nil {
		return
	}
	if _, err := r.workspaces.RefreshStaleIgnoreBlocked(ctx); err != nil && ctx.Err() == nil {
		r.logger.Warn("stale ignore block check failed", "error_class", errclass.Of(err))
	}
}

// recoverThenCatchUp always runs the catch-up scan after recovery, even when
// recovery reported an error.
func (r *Runtime) recoverThenCatchUp(ctx context.Context, engineRecover, reviewsRecover func(context.Context) error) error {
	if err := engineRecover(ctx); err != nil {
		r.logger.Warn("workflow recovery failed", "error_class", errclass.Of(err))
	}
	err := reviewsRecover(ctx)
	if r.catchUp != nil && ctx.Err() == nil {
		if _, scanErr := r.catchUp.Run(ctx); scanErr != nil && ctx.Err() == nil {
			r.logger.Warn("catch-up scan failed", "error_class", errclass.Of(scanErr))
		}
	}
	return err
}

// reviewSideEffectReconcileInterval bounds how long a pending status or
// reaction survives a worker crash.
const reviewSideEffectReconcileInterval = 5 * time.Minute

// reviewStatusSelfHealInterval is how long an applied terminal status note is
// trusted before the low-frequency scan confirms it again. A note deleted or
// edited by hand on GitLab is repaired within this window instead of the old
// five-minute loop (#459).
const reviewStatusSelfHealInterval = 24 * time.Hour

// reviewStatusSelfHealScanInterval is how often the low-frequency scan runs;
// each row still has its own reviewStatusSelfHealInterval gate.
const reviewStatusSelfHealScanInterval = time.Hour

// reviewStatusSelfHealPages and reviewStatusSelfHealPageSize bound one scan
// pass per project. Applied rows leave the candidate set once verified, so a
// large backlog still drains across passes without process-local cursors.
const (
	reviewStatusSelfHealPageSize = 100
	reviewStatusSelfHealPages    = 5
)

// reconcileReviewSideEffects periodically re-enqueues pending side-effect
// goals and settles rows that no live job can finish.
func (r *Runtime) reconcileReviewSideEffects(ctx context.Context, interval time.Duration) {
	if r.reviews == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.reviews.ReconcileSideEffects(ctx); err != nil {
				r.logger.Warn("review side-effect reconciliation failed", "error_class", errclass.Of(err))
			}
		}
	}
}

// reconcileAppliedReviewStatuses periodically confirms successfully applied
// terminal status notes. It is deliberately separate from the five-minute
// pending reconciliation so a settled merge request costs one check per day.
func (r *Runtime) reconcileAppliedReviewStatuses(ctx context.Context, interval time.Duration) {
	if r.reviews == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.reviews.ReconcileAppliedStatuses(ctx); err != nil {
				r.logger.Warn("review status self-heal failed", "error_class", errclass.Of(err))
			}
		}
	}
}

// webhookHealthCheckInterval bounds how long a GitLab-disabled or deleted
// managed webhook stays invisible after the startup check. The pass only reads
// hook state and writes the project's fixed health fields (#466).
const webhookHealthCheckInterval = 30 * time.Minute

// reconcileWebhookHealth periodically revalidates managed project hooks.
func (r *Runtime) reconcileWebhookHealth(ctx context.Context, interval time.Duration) {
	if r.catchUp == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.catchUp.ReconcileHookHealth(ctx)
		}
	}
}

// reconcileCredentialHealth verifies every enabled project's credential once at
// startup and then periodically. It only reads token metadata and records
// sanitized health; a failed check never blocks startup.
func (r *Runtime) reconcileCredentialHealth(ctx context.Context, interval time.Duration) {
	if r.projects == nil {
		return
	}
	r.projects.ReconcileCredentialHealth(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.projects.ReconcileCredentialHealth(ctx)
		}
	}
}

// StartBackground starts the feedback, retention, run-cleanup, review
// side-effect, low-frequency status self-heal, webhook health and credential
// health tickers. The returned function stops them and waits at most five
// seconds; done closes when they exit.
func (r *Runtime) StartBackground(ctx context.Context) (stop func(), done <-chan struct{}) {
	r.startOnce.Do(func() {
		bgCtx, cancel := context.WithCancel(ctx)
		r.startStop = cancel
		var wg sync.WaitGroup
		wg.Add(7)
		go func() {
			defer wg.Done()
			r.feedback.Start(bgCtx, defaultFeedbackInterval)
		}()
		go func() {
			defer wg.Done()
			r.retention.Start(bgCtx, 0)
		}()
		go func() {
			defer wg.Done()
			r.runCleanup.Start(bgCtx, 0)
		}()
		go func() {
			defer wg.Done()
			r.reconcileReviewSideEffects(bgCtx, reviewSideEffectReconcileInterval)
		}()
		go func() {
			defer wg.Done()
			r.reconcileAppliedReviewStatuses(bgCtx, reviewStatusSelfHealScanInterval)
		}()
		go func() {
			defer wg.Done()
			r.reconcileWebhookHealth(bgCtx, webhookHealthCheckInterval)
		}()
		go func() {
			defer wg.Done()
			r.reconcileCredentialHealth(bgCtx, credentialHealthCheckInterval)
		}()
		go func() {
			wg.Wait()
			close(r.startDone)
		}()
	})
	return func() {
		if r.startStop != nil {
			r.startStop()
		}
		select {
		case <-r.startDone:
		case <-time.After(5 * time.Second):
		}
	}, r.startDone
}

// Close releases runtime-owned resources that are not shared with main.
func (r *Runtime) Close() error {
	var errs []error
	if r.projectExts != nil {
		if err := r.projectExts.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if r.mcp != nil {
		if err := r.mcp.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
