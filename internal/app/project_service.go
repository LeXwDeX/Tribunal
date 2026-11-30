package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LeXwDeX/tribunal/internal/config"
	"github.com/LeXwDeX/tribunal/internal/errclass"
	"github.com/LeXwDeX/tribunal/internal/gitlab"
	"github.com/LeXwDeX/tribunal/internal/repo"
	"github.com/LeXwDeX/tribunal/internal/secret"
	"github.com/LeXwDeX/tribunal/internal/store"
	"github.com/LeXwDeX/tribunal/internal/workspace"
)

// ProjectStore is the persistence surface needed by ProjectService.
type ProjectStore interface {
	RegisterProject(ctx context.Context, project store.Project) (string, error)
	// RegisterProjectWithOwner also grants ownerUserID manage access in the
	// same transaction.
	RegisterProjectWithOwner(ctx context.Context, project store.Project, ownerUserID int64) (string, error)
	GetProject(ctx context.Context, id int64) (*store.Project, error)
	ListProjects(ctx context.Context) ([]store.Project, error)
	ListProjectsFiltered(ctx context.Context, filter store.ProjectFilter) ([]store.Project, error)
	UpdateProject(ctx context.Context, id int64, update store.ProjectUpdate) (*store.Project, error)
	UpdateProjectToken(ctx context.Context, id int64, update store.ProjectTokenUpdate) error
	// SwitchProjectToSharedCredential stores the zero-length token sentinel and
	// clears the project-token webhook failure in one statement.
	SwitchProjectToSharedCredential(ctx context.Context, id int64) error
	UpdateProjectHook(ctx context.Context, id int64, hookID *int64, secretEnc []byte) error
	UpdateProjectWebhook(ctx context.Context, id int64, update store.ProjectWebhookUpdate) error
	DeleteProject(ctx context.Context, id int64) error
}

// RegisterInput is an authenticated registration request.
type RegisterInput struct {
	Project     string
	AccessToken string
	Profile     string
	AutoWebhook bool
	Settings    json.RawMessage
	// OwnerUserID is the registering user. A positive ID receives a manage
	// grant atomically with the project; 0 (the bootstrap bearer) writes none.
	OwnerUserID int64
	// TrustedPlatformAdmin skips the GitLab membership check. Platform
	// administrators manage every registered project, so they may register a
	// project without joining it first; the static bootstrap bearer is also
	// trusted because it has no GitLab identity to check. In shared-credential
	// mode only the registrant check is skipped: the shared bot's Reporter
	// check always runs, and its failure keeps the detailed field for a
	// trusted caller.
	TrustedPlatformAdmin bool
}

// ValidateProjectInput is a read-only repository connection check.
type ValidateProjectInput struct {
	Project     string
	AccessToken string
	// OwnerUserID is the signed-in caller. Shared-credential validation checks
	// that this GitLab user is at least a Reporter, matching Register.
	OwnerUserID int64
	// TrustedPlatformAdmin skips the Reporter membership requirement for
	// platform administrators and the static bootstrap bearer, matching
	// Register. The token owner is still identified for the response.
	TrustedPlatformAdmin bool
}

// ProjectValidation is the metadata returned by a successful read-only check.
type ProjectValidation struct {
	ProjectID         int64
	PathWithNamespace string
	WebURL            string
	DefaultBranch     string
	Username          string
	AccessLevel       int
	TokenScopes       []string
	TokenExpiresAt    *time.Time
	GitHead           string
	Warnings          []ProjectWarning
	// SharedCredential reports that the check used the platform shared bot
	// because no project token was supplied.
	SharedCredential bool
}

// ProjectWarning is a non-blocking, fixed-text notice about a project token.
type ProjectWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WarningWebhookRequiresMaintainer reports a token that can read the
// repository but cannot manage project webhooks.
const WarningWebhookRequiresMaintainer = "webhook_requires_maintainer"

// WarningSharedCredentialUnverified reports that a switch to the shared
// credential did not check the shared bot's membership or validity for this
// project. The caller should validate before switching.
const WarningSharedCredentialUnverified = "shared_credential_unverified"

// WarningSharedHookHealthUnmonitored reports that a shared project's hook
// health cannot be re-checked because the provisioning credential is absent.
const WarningSharedHookHealthUnmonitored = "shared_hook_health_unmonitored"

// TokenRotation is the result of replacing a project token.
type TokenRotation struct {
	Project  *store.Project
	Warnings []ProjectWarning
}

// validationWarnings omits role warnings for trusted callers, whose missing
// membership is intentional rather than a token limitation.
func validationWarnings(access int, trusted bool) []ProjectWarning {
	if trusted && access < reporterAccessLevel {
		return nil
	}
	return tokenRoleWarnings(access)
}

// tokenRoleWarnings returns the warnings for a project access level.
func tokenRoleWarnings(access int) []ProjectWarning {
	if access >= maintainerAccessLevel {
		return nil
	}
	return []ProjectWarning{{
		Code:    WarningWebhookRequiresMaintainer,
		Message: "the token role is below Maintainer: reviews work, but enabling the webhook automatically requires Maintainer; use a Maintainer token or add the webhook in GitLab manually",
	}}
}

// Registration is the successful registration response. WebhookSecret is set
// only when the webhook was not created automatically and must be shown once.
type Registration struct {
	Project       *store.Project
	JobID         string
	WebhookSecret string
}

// ProjectListFilter selects projects for the admin list endpoint. A nil
// AccessUserID keeps the trusted management-plane view; a non-nil value is
// forwarded to the store so business users only see granted projects.
type ProjectListFilter struct {
	Query        string
	Enabled      *bool
	AccessUserID *int64
}

// UpdateProjectInput changes only the provided project fields.
type UpdateProjectInput struct {
	Profile  *string
	Settings *json.RawMessage
	Enabled  *bool
	// Revision is optional. When set, the write only applies if the stored
	// project revision still matches; callers get store.ErrStaleRevision
	// otherwise. Omitting it keeps the pre-fence unconditional write.
	Revision *int64
}

// WebhookRegistration is the outcome of (re)creating a project webhook. The
// webhook secret itself is never returned again: it stays in project storage.
type WebhookRegistration struct {
	Project *store.Project
	HookID  int64
}

// ProjectService registers projects and validates their GitLab credentials.
type ProjectService struct {
	store             ProjectStore
	gitlab            gitlab.API
	cipher            *secret.Cipher
	tokens            *projectTokenResolver
	profiles          map[string]config.ProfileConfig
	publicURL         string
	hookURL           string
	workspace         string
	workspaces        *workspace.Manager
	projectExtensions interface{ CloseProject(int64) error }
	gitLabOrigin      *gitLabOrigin
	probeRemote       func(ctx context.Context, remoteURL, token string) (string, error)
	validationTimeout time.Duration
	logger            *slog.Logger
	now               func() time.Time
	// denialFloor is the minimum time a non-trusted caller waits for the
	// unified precheck denial; zero disables the padding. sleep waits for the
	// remainder and returns early when the request's context ends.
	denialFloor time.Duration
	sleep       func(ctx context.Context, d time.Duration)
	// Shared precheck caches; a zero TTL leaves all of them nil, which keeps
	// every lookup a miss.
	sharedMembershipCache *ttlCache[sharedMembershipResult]
	registrantCache       *ttlCache[struct{}]
	provisioningCache     *ttlCache[struct{}]
	sharedTokenInfoCache  *ttlCache[gitlab.TokenInfo]
	validationCache       *ttlCache[cachedValidation]
	// credentials records the credential outcomes observed by the periodic
	// token check. A nil registry disables the pass and the snapshot.
	credentials *CredentialHealthRegistry

	mu             sync.Mutex
	sharedHealthMu sync.Mutex
	sharedHealth   *SharedBotCredentialHealth
	// sharedHealthFlight lets concurrent cache misses share one in-flight probe
	// without a resident goroutine; waiters block on its done channel.
	sharedHealthFlight *sharedBotHealthFlight

	provisioningHealthMu sync.Mutex
	provisioningHealth   *ProvisioningCredentialHealth
	// provisioningHealthFlight mirrors sharedHealthFlight for the webhook
	// lifecycle credential.
	provisioningHealthFlight *provisioningHealthFlight
}

// ErrProjectValidationUnavailable reports that read-only validation was not
// wired (no trusted GitLab root or no repository probe).
var ErrProjectValidationUnavailable = errors.New("app: project validation is not configured")

// DefaultPrecheckDenialFloor is the production minimum duration of the unified
// precheck denial for non-trusted callers. It hides the timing difference
// between a project the credential cannot see (one lookup) and a visible
// project the registrant is not a member of (several lookups, some cached).
const DefaultPrecheckDenialFloor = 2 * time.Second

const (
	defaultValidationTimeout = 30 * time.Second
	reporterAccessLevel      = 20
	maintainerAccessLevel    = 40
)

// managedWebhookEvents is the configured event set for service-created hooks.
var managedWebhookEvents = []string{"push_events", "merge_requests_events", "note_events"}

var projectPathSegmentRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// gitLabOrigin is the trusted GitLab root. User input and API-returned URLs
// must share its scheme, host and path prefix before any network access.
type gitLabOrigin struct {
	scheme   string
	host     string
	basePath string
}

// ProjectServiceConfig configures ProjectService.
type ProjectServiceConfig struct {
	Store     ProjectStore
	GitLab    gitlab.API
	Cipher    *secret.Cipher
	Profiles  map[string]config.ProfileConfig
	PublicURL string
	// Workspace owns the shared project locks and workspace root.
	Workspace *workspace.Manager
	// ProjectExtensions closes cached project sessions before deletion.
	ProjectExtensions interface{ CloseProject(int64) error }
	// GitLabURL is the trusted GitLab root used to accept full repository
	// URLs. Requests still go through the configured GitLab API only.
	GitLabURL string
	// ProbeRemote performs the read-only HEAD check. A nil probe makes
	// validation unavailable instead of pretending success.
	ProbeRemote func(ctx context.Context, remoteURL, token string) (string, error)
	// ValidationTimeout bounds the whole check; zero uses 30 seconds.
	ValidationTimeout time.Duration
	// SharedBotToken is the instance-wide GitLab token. Empty keeps the
	// per-project-only behavior; a project without its own token then fails
	// with ErrSharedBotCredentialUnavailable.
	SharedBotToken string
	// ProvisioningToken creates, updates and deletes webhooks for shared
	// projects. It is optional: without it, shared projects can only register
	// with auto_webhook=false. It is never used for review reads or notes.
	ProvisioningToken string
	// PrecheckCacheTTL caches shared-bot membership, registrant membership,
	// shared token info and provisioning validity for this long. Zero disables
	// caching; permission changes take effect after at most this TTL.
	PrecheckCacheTTL time.Duration
	// Credentials receives the credential outcomes observed by the periodic
	// token check. It is optional; without it the pass is disabled.
	Credentials *CredentialHealthRegistry
	// DenialFloor pads every unified precheck denial returned to a
	// non-trusted caller to at least this long, measured from the start of
	// Register or Validate. Zero disables the padding.
	DenialFloor time.Duration
	Logger      *slog.Logger
	Now         func() time.Time
}

// NewProjectService builds the registration service.
func NewProjectService(cfg ProjectServiceConfig) (*ProjectService, error) {
	if cfg.Store == nil || cfg.GitLab == nil || cfg.Cipher == nil || cfg.Workspace == nil {
		return nil, errors.New("app: project service dependencies are required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	publicURL := strings.TrimRight(cfg.PublicURL, "/")
	hookURL := ""
	if parsed, err := url.Parse(publicURL); err == nil && parsed.Host != "" {
		parsed.RawQuery = ""
		parsed.ForceQuery = false
		parsed.Fragment = ""
		hookURL = parsed.JoinPath("webhooks", "gitlab").String()
	}
	origin, err := parseGitLabOrigin(cfg.GitLabURL)
	if err != nil {
		return nil, fmt.Errorf("app: invalid gitlab URL: %w", err)
	}
	timeout := cfg.ValidationTimeout
	if timeout <= 0 {
		timeout = defaultValidationTimeout
	}
	return &ProjectService{
		store:                 cfg.Store,
		gitlab:                cfg.GitLab,
		cipher:                cfg.Cipher,
		tokens:                newProjectTokenResolver(cfg.Cipher, cfg.SharedBotToken).WithProvisioning(cfg.ProvisioningToken),
		profiles:              cfg.Profiles,
		publicURL:             publicURL,
		hookURL:               hookURL,
		workspace:             cfg.Workspace.Root(),
		workspaces:            cfg.Workspace,
		projectExtensions:     cfg.ProjectExtensions,
		gitLabOrigin:          origin,
		probeRemote:           cfg.ProbeRemote,
		validationTimeout:     timeout,
		logger:                logger,
		now:                   now,
		denialFloor:           cfg.DenialFloor,
		sleep:                 sleepContext,
		sharedMembershipCache: newTTLCache[sharedMembershipResult](cfg.PrecheckCacheTTL, now),
		registrantCache:       newTTLCache[struct{}](cfg.PrecheckCacheTTL, now),
		provisioningCache:     newTTLCache[struct{}](cfg.PrecheckCacheTTL, now),
		sharedTokenInfoCache:  newTTLCache[gitlab.TokenInfo](cfg.PrecheckCacheTTL, now),
		validationCache:       newTTLCache[cachedValidation](cfg.PrecheckCacheTTL, now),
		credentials:           cfg.Credentials,
	}, nil
}

// projectAlreadyRegisteredMessage is returned when registration finds an
// existing project. The hint asks for assignment instead of exposing how the
// project is administered.
const projectAlreadyRegisteredMessage = "project is already registered; ask a platform administrator to assign it to you"

// Register validates the project token and scopes, optionally creates a
// webhook, then atomically stores the project and onboarding job. In
// shared-credential mode an empty AccessToken registers the project with a
// zero-length token sentinel: the shared bot is used for review reads and note
// writes while the registrant's own access is verified separately. Webhooks
// are created with the platform provisioning credential instead.
func (s *ProjectService) Register(ctx context.Context, in RegisterInput) (*Registration, error) {
	start := s.now()
	registration, err := s.register(ctx, in)
	s.padPrecheckDenial(ctx, in.TrustedPlatformAdmin, start, err)
	return registration, err
}

func (s *ProjectService) register(ctx context.Context, in RegisterInput) (*Registration, error) {
	ref, err := s.parseProjectRef(in.Project)
	if err != nil {
		return nil, validationError("invalid project", Detail{Field: "project", Message: "must be a positive numeric ID, namespace/path, or URL under the configured GitLab root"})
	}
	sharedMode := strings.TrimSpace(in.AccessToken) == "" && s.tokens.HasShared()
	if strings.TrimSpace(in.AccessToken) == "" && !sharedMode {
		return nil, validationError("access token is required", Detail{Field: "token", Message: "must not be empty"})
	}
	credential := in.AccessToken
	if sharedMode {
		credential = s.tokens.Shared()
	}
	profile := in.Profile
	if profile == "" {
		profile = "default"
	}
	if !isReviewProfile(s.profiles, profile) {
		return nil, validationError("unknown profile", Detail{Field: "profile", Message: "profile is not defined"})
	}
	canonicalSettings, err := ParseSettings(in.Settings, s.profiles)
	if err != nil {
		return nil, err
	}
	if in.AutoWebhook {
		if err := s.validatePublicURL(); err != nil {
			return nil, err
		}
	}

	project, err := s.gitlab.GetProject(ctx, credential, projectRefString(ref))
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		status := gitlab.StatusOf(err)
		s.logger.Warn("GitLab project lookup failed", "status", status)
		if sharedMode && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
			// The shared credential itself failed, before any project-specific
			// check; name the platform credential instead of a project token.
			return nil, sharedBotCredentialError(status)
		}
		if !in.TrustedPlatformAdmin && (status == http.StatusForbidden || status == http.StatusNotFound) {
			// A non-trusted caller must not be able to tell "the shared bot
			// cannot see this project" from "it exists but I am not a member".
			s.logger.Warn("project precheck denied", "reason", "project_lookup", "status", status)
			return nil, registrationPrecheckDenied()
		}
		if sharedMode && status == http.StatusNotFound {
			return nil, sharedBotProjectNotFoundError()
		}
		return nil, upstreamError(status)
	}
	if err := s.verifyProject(project, ref, false); err != nil {
		// GitLab may answer a renamed path through a redirect or a path with
		// different casing case-insensitively; a non-trusted caller would then
		// see an identity error only for projects the credential can see.
		return nil, s.precheckFailure(in.TrustedPlatformAdmin, precheckProjectID(project), "project_identity", err)
	}
	var info *gitlab.TokenInfo
	if sharedMode {
		// The shared credential must be usable by itself, not only readable
		// for this particular project: a missing scope would otherwise
		// register successfully and fail every clone later.
		info, err = s.sharedTokenInfo(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			status := gitlab.StatusOf(err)
			s.logger.Warn("GitLab shared token lookup failed", "status", status)
			var tokenErr error = upstreamError(status)
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				tokenErr = sharedBotCredentialError(status)
			}
			// Reached only after the project lookup succeeded; see precheckFailure.
			return nil, s.precheckFailure(in.TrustedPlatformAdmin, project.ID, "shared_token_info", tokenErr)
		}
		if err := validateSharedBotTokenInfo(info, s.now()); err != nil {
			return nil, s.precheckFailure(in.TrustedPlatformAdmin, project.ID, "shared_token_info", err)
		}
		// The shared bot only needs Reporter: it reads code/MRs and writes review
		// notes. Webhook lifecycle is handled by the provisioning credential.
		if err := s.verifySharedBotMembership(ctx, project.ID); err != nil {
			return nil, s.precheckFailure(in.TrustedPlatformAdmin, project.ID, "shared_bot_membership", err)
		}
		if !in.TrustedPlatformAdmin {
			if err := s.verifySharedRegistrantMembership(ctx, project.ID, in.OwnerUserID); err != nil {
				return nil, s.precheckFailure(in.TrustedPlatformAdmin, project.ID, "registrant_membership", err)
			}
		}
		if in.AutoWebhook {
			// Automatic webhook creation is impossible without the platform
			// credential; fail before anything is persisted or created.
			if err := s.validateProvisioningCredential(ctx); err != nil {
				return nil, err
			}
		}
	} else {
		if !in.TrustedPlatformAdmin {
			if err := s.verifyRegistrationMembership(ctx, in.AccessToken, project.ID); err != nil {
				return nil, s.precheckFailure(in.TrustedPlatformAdmin, project.ID, "registrant_membership", err)
			}
		}
		info, err = s.gitlab.GetTokenInfo(ctx, in.AccessToken)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			s.logger.Warn("GitLab token lookup failed", "status", gitlab.StatusOf(err))
			return nil, upstreamError(gitlab.StatusOf(err))
		}
		if err := validateTokenInfo(info, s.now()); err != nil {
			return nil, err
		}
	}

	// The sentinel is a zero-length value, never a sealed empty string, so the
	// resolver can tell a shared-credential project from a stored token.
	tokenEnc := []byte{}
	tokenExpiresAt := (*time.Time)(nil)
	tokenScopes := []string{}
	if !sharedMode {
		tokenEnc, err = s.cipher.Seal([]byte(in.AccessToken), secret.TokenAAD(project.ID))
		if err != nil {
			return nil, internalError()
		}
		tokenExpiresAt = info.ExpiresAt
		tokenScopes = append([]string(nil), info.Scopes...)
	}
	webhookSecret, err := newWebhookSecret()
	if err != nil {
		return nil, internalError()
	}
	secretEnc, err := s.cipher.Seal([]byte(webhookSecret), secret.WebhookSecretAAD(project.ID))
	if err != nil {
		return nil, internalError()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Lock order: lifecycle first, content second.
	unlockLifecycle, err := s.workspaces.Get(project.ID).LifecycleLock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlockLifecycle()
	unlock, err := s.workspaces.Get(project.ID).Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()

	if _, err := s.store.GetProject(ctx, project.ID); err == nil {
		return nil, conflictError(projectAlreadyRegisteredMessage)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, internalError()
	}
	if exists, err := s.projectDataExists(project.ID); err != nil {
		s.logger.Warn("project data inspection failed", "project_id", project.ID)
		return nil, internalError()
	} else if exists {
		return nil, conflictError("local project data remains; manual cleanup is required before registration")
	}

	// A shared project's hook is provisioned by the platform credential; a
	// project-token deployment keeps using the project token exactly as before.
	hookCredential := in.AccessToken
	if sharedMode {
		hookCredential = s.tokens.Provisioning()
	}
	webhookState := store.WebhookStateDisabled
	webhookEvents := []string{}
	webhookManagedBy := ""
	var hookID *int64
	if in.AutoWebhook {
		created, err := s.gitlab.CreateProjectHook(ctx, hookCredential, project.ID, gitlab.HookSpec{
			URL:                   s.hookURL,
			Secret:                webhookSecret,
			PushEvents:            true,
			MergeRequestsEvents:   true,
			NoteEvents:            true,
			EnableSSLVerification: true,
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			s.logger.Warn("GitLab webhook creation failed", "project_id", project.ID, "status", gitlab.StatusOf(err))
			return nil, webhookUpstreamError(gitlab.StatusOf(err), sharedMode)
		}
		hookID = &created
		webhookState = store.WebhookStateEnabled
		webhookEvents = append([]string(nil), managedWebhookEvents...)
		webhookManagedBy = store.WebhookManagedByService
	}

	stored := store.Project{
		ID:                project.ID,
		PathWithNamespace: project.PathWithNamespace,
		WebURL:            project.WebURL,
		DefaultBranch:     project.DefaultBranch,
		TokenEnc:          tokenEnc,
		TokenExpiresAt:    tokenExpiresAt,
		TokenScopes:       tokenScopes,
		WebhookSecretEnc:  secretEnc,
		HookID:            hookID,
		WebhookState:      webhookState,
		WebhookEvents:     webhookEvents,
		WebhookManagedBy:  webhookManagedBy,
		Profile:           profile,
		Settings:          canonicalSettings,
		Enabled:           true,
	}
	var jobID string
	if in.OwnerUserID > 0 {
		jobID, err = s.store.RegisterProjectWithOwner(ctx, stored, in.OwnerUserID)
	} else {
		jobID, err = s.store.RegisterProject(ctx, stored)
	}
	if err != nil {
		if hookID != nil {
			if delErr := s.gitlab.DeleteProjectHook(context.WithoutCancel(ctx), hookCredential, project.ID, *hookID); delErr != nil {
				s.logger.Warn("webhook compensation failed", "project_id", project.ID)
				return nil, &Error{Code: "internal", Message: "registration failed and webhook cleanup failed", Compensate: true}
			}
		}
		if errors.Is(err, store.ErrConflict) {
			return nil, conflictError(projectAlreadyRegisteredMessage)
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		s.logger.Warn("project registration persistence failed", "project_id", project.ID)
		return nil, internalError()
	}

	saved, err := s.store.GetProject(ctx, project.ID)
	if err != nil {
		// The registration committed. Report it; a follow-up read is diagnostic.
		s.logger.Warn("registered project read-back failed", "project_id", project.ID)
		saved = &stored
	}
	// Registration changes the credential mode and enabled state, so cached
	// prechecks for this project must not survive the write.
	s.InvalidatePrecheckCache(project.ID)
	s.logger.Info("project registered", "project_id", project.ID, "job_id", jobID)

	result := &Registration{Project: saved, JobID: jobID}
	if !in.AutoWebhook {
		result.WebhookSecret = webhookSecret
	}
	return result, nil
}

// verifyRegistrationMembership requires a non-admin registrant's token to
// identify a member with Reporter access or higher. Without this check any
// signed-in user could claim a public or internal project they can merely read.
func (s *ProjectService) verifyRegistrationMembership(ctx context.Context, token string, projectID int64) error {
	user, err := s.gitlab.CurrentUser(ctx, token)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		s.logger.Warn("GitLab current user lookup failed", "status", gitlab.StatusOf(err))
		return upstreamError(gitlab.StatusOf(err))
	}
	if user == nil || user.ID <= 0 || strings.TrimSpace(user.Username) == "" {
		return upstreamError(0)
	}
	access, err := s.gitlab.GetMemberAccess(ctx, token, projectID, user.ID)
	if err != nil {
		if gitlab.IsNotFound(err) {
			return validationError("access level is insufficient",
				Detail{Field: "access_level", Message: "Reporter or higher is required to register this project"})
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		s.logger.Warn("GitLab member lookup failed", "status", gitlab.StatusOf(err))
		return upstreamError(gitlab.StatusOf(err))
	}
	if access < reporterAccessLevel {
		return validationError("access level is insufficient",
			Detail{Field: "access_level", Message: "Reporter or higher is required to register this project"})
	}
	return nil
}

// verifySharedBotMembership requires the shared bot to hold Reporter on the
// project before anything is persisted. Reporter is enough to read code/MRs
// and write review notes; webhook lifecycle is delegated to provisioning.
// Failing here keeps registration atomic and names the actual credential.
func (s *ProjectService) verifySharedBotMembership(ctx context.Context, projectID int64) error {
	_, _, err := s.sharedBotMembership(ctx, projectID)
	return err
}

// sharedBotMembership resolves the shared bot identity and its access on the
// project. Validation reuses the pair for its response; registration only
// needs the error.
func (s *ProjectService) sharedBotMembership(ctx context.Context, projectID int64) (*gitlab.User, int, error) {
	token := s.tokens.Shared()
	key := sharedMembershipCacheKey(projectID, token)
	if cached, ok := s.sharedMembershipCache.get(key); ok {
		return cached.user, cached.access, nil
	}
	user, err := s.gitlab.CurrentUser(ctx, token)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, err
		}
		status := gitlab.StatusOf(err)
		s.logger.Warn("shared bot identity lookup failed", "status", status)
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return nil, 0, sharedBotCredentialError(status)
		}
		return nil, 0, upstreamError(status)
	}
	if user == nil || user.ID <= 0 || strings.TrimSpace(user.Username) == "" {
		return nil, 0, upstreamError(0)
	}
	access, err := s.gitlab.GetMemberAccess(ctx, token, projectID, user.ID)
	if err != nil {
		if gitlab.IsNotFound(err) {
			return nil, 0, sharedBotAccessError()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, err
		}
		status := gitlab.StatusOf(err)
		s.logger.Warn("shared bot member lookup failed", "status", status)
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return nil, 0, sharedBotCredentialError(status)
		}
		return nil, 0, upstreamError(status)
	}
	if access < reporterAccessLevel {
		return nil, 0, sharedBotAccessError()
	}
	s.sharedMembershipCache.put(key, sharedMembershipResult{user: user, access: access})
	return user, access, nil
}

// sharedBotAccessError separates a shared-bot permission problem from a
// registrant problem, so an operator knows which credential to fix. Reporter
// is enough to read code, MRs and diffs and to write notes and discussions;
// webhook creation is delegated to the provisioning credential.
func sharedBotAccessError() error {
	return validationError("shared bot access level is insufficient",
		Detail{Field: "shared_bot_access", Message: "the shared bot needs Reporter or higher on this project to read code and publish review notes"})
}

// sharedBotProjectNotFoundError explains a 404 from the shared bot's project
// lookup to a trusted operator. GitLab hides a private project from a
// non-member, so the address may be wrong or the bot may not be a member with
// Reporter or higher (Guest, Minimal Access and a pending invitation do not
// count). The code and upstream status stay gitlab_rejected / 404 for
// compatibility; only the actionable detail is added.
func sharedBotProjectNotFoundError() error {
	err := upstreamError(http.StatusNotFound)
	err.Details = []Detail{{Field: "shared_bot_access", Message: "the shared bot cannot see this project; check the project address and add the shared bot to the project with Reporter or higher (Guest, Minimal Access or a pending invitation is not enough)"}}
	return err
}

// verifySharedRegistrantMembership checks the registrant's own GitLab id with
// the shared bot's read access. The bot is never treated as the registrant, so
// registering a project still requires a real Reporter+ membership.
func (s *ProjectService) verifySharedRegistrantMembership(ctx context.Context, projectID, ownerUserID int64) error {
	if ownerUserID <= 0 {
		return validationError("registration identity is unavailable",
			Detail{Field: "token", Message: "sign in with a GitLab account or provide a project access token"})
	}
	token := s.tokens.Shared()
	key := registrantMembershipCacheKey(projectID, ownerUserID, token)
	if _, ok := s.registrantCache.get(key); ok {
		return nil
	}
	access, err := s.gitlab.GetMemberAccess(ctx, token, projectID, ownerUserID)
	if err != nil {
		if gitlab.IsNotFound(err) {
			return validationError("access level is insufficient",
				Detail{Field: "access_level", Message: "Reporter or higher is required to register this project"})
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		status := gitlab.StatusOf(err)
		s.logger.Warn("GitLab registrant member lookup failed", "status", status)
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return sharedBotCredentialError(status)
		}
		return upstreamError(status)
	}
	if access < reporterAccessLevel {
		return validationError("access level is insufficient",
			Detail{Field: "access_level", Message: "Reporter or higher is required to register this project"})
	}
	s.registrantCache.put(key, struct{}{})
	return nil
}

// precheckFailure keeps membership and project identity details for trusted
// operators while giving every non-trusted caller the same sanitized text. The
// fine-grained reason is written to the audit log, never to the response:
// otherwise any signed-in user could enumerate shared-bot-visible projects and
// their access state by comparing errors.
//
// These checks run only after the project lookup succeeded, so any answer
// that differs from the invisible-project denial reveals that the credential
// can see the project. That includes GitLab rejections of a member lookup: a
// 403 or 5xx is returned for one specific project and is therefore unified
// with the rest. Two cases stay distinguishable:
//   - context cancellation and deadline errors, which describe the caller's
//     own request rather than anything GitLab said about the project;
//   - a 401, which GitLab returns when it rejects the credential itself,
//     before it resolves any project. An invalid shared credential answers 401
//     for every project alike (the project lookup fails the same way first),
//     so it reveals nothing project-specific and keeps its actionable
//     shared_bot_credential detail.
//
// The shared credential's own checks (token self-lookup, scope, expiry and
// active state) are instance-wide, but they too run only after a successful
// project lookup, so a misconfigured credential would otherwise answer
// differently for visible and invisible projects; they are unified as well.
// The project lookup itself is not routed here: its 403 (a scope rejection of
// the shared credential) and 5xx answers come before visibility is known and
// are treated as instance-wide or transient failures.
func (s *ProjectService) precheckFailure(trusted bool, projectID int64, reason string, err error) error {
	s.logger.Warn("project precheck denied", "project_id", projectID, "reason", reason, "status", precheckStatus(err))
	if trusted {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var appErr *Error
	if errors.As(err, &appErr) && appErr.Code == "gitlab_rejected" && appErr.Upstream == http.StatusUnauthorized {
		return err
	}
	return registrationPrecheckDenied()
}

// precheckStatus reports the upstream GitLab status for the audit log, whether
// err is a raw GitLab error or an already translated *Error.
func precheckStatus(err error) int {
	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr.Upstream
	}
	return gitlab.StatusOf(err)
}

// precheckProjectID returns the looked-up project ID for the audit log; a
// malformed lookup result may not carry one.
func precheckProjectID(project *gitlab.Project) int64 {
	if project == nil {
		return 0
	}
	return project.ID
}

// registrationPrecheckDenied is the single denial text non-trusted registrants
// see for every precheck failure, whatever the real reason.
func registrationPrecheckDenied() *Error {
	return validationError("project registration is not permitted",
		Detail{Field: "project", Message: "the project cannot be registered by this account"})
}

// padPrecheckDenial makes a non-trusted caller's unified denial last at least
// denialFloor from start. Unifying the response text is not enough on its own:
// a project the credential cannot see is denied after one GitLab lookup, while
// a visible project the registrant is not a member of takes several (and
// faster ones on a cache hit), so the elapsed time would still reveal whether
// the shared bot can see the project. Trusted callers, successes and every
// non-unified error keep their natural timing. The wait ends early when ctx
// does; the denial is returned unchanged either way.
func (s *ProjectService) padPrecheckDenial(ctx context.Context, trusted bool, start time.Time, err error) {
	if trusted || s.denialFloor <= 0 || s.sleep == nil || !isPrecheckDenied(err) {
		return
	}
	// The wait never exceeds the floor, even if the injected clock stepped back
	// while the prechecks ran.
	if remaining := min(s.denialFloor-s.now().Sub(start), s.denialFloor); remaining > 0 {
		s.sleep(ctx, remaining)
	}
}

// isPrecheckDenied reports whether err is exactly the unified denial built by
// registrationPrecheckDenied.
func isPrecheckDenied(err error) bool {
	var appErr *Error
	if !errors.As(err, &appErr) {
		return false
	}
	want := registrationPrecheckDenied()
	return appErr.Code == want.Code && appErr.Message == want.Message &&
		appErr.Upstream == want.Upstream && slices.Equal(appErr.Details, want.Details)
}

// sharedBotCredentialError names the instance-wide credential when GitLab
// rejects the shared token itself. The message never contains the token.
func sharedBotCredentialError(status int) error {
	err := upstreamError(status)
	switch status {
	case http.StatusUnauthorized:
		err.Details = []Detail{{Field: "shared_bot_credential", Message: "the shared bot credential is invalid, expired or revoked; update the credential referenced by gitlab.bot_token_env and restart the service"}}
	case http.StatusForbidden:
		err.Details = []Detail{{Field: "shared_bot_credential", Message: "the shared bot credential is not permitted; check its scopes and the shared bot's project role"}}
	}
	return err
}

// validateSharedBotTokenInfo applies the project-token scope and expiry rules
// to the shared credential with shared-specific field names, before anything
// is persisted or a webhook is created.
func validateSharedBotTokenInfo(info *gitlab.TokenInfo, now time.Time) error {
	if info == nil {
		return upstreamError(0)
	}
	if !info.Active || info.Revoked {
		return validationError("shared bot credential is not active",
			Detail{Field: "shared_bot_credential", Message: "must be active and not revoked"})
	}
	if info.ExpiresAt != nil && now.UTC().Format("2006-01-02") > info.ExpiresAt.UTC().Format("2006-01-02") {
		return validationError("shared bot credential is expired",
			Detail{Field: "shared_bot_credential", Message: "must not be expired"})
	}
	if scope := missingTokenScope(info); scope != "" {
		return validationError("shared bot credential scopes are insufficient",
			Detail{Field: "shared_bot_credential", Message: scope + " scope is required"})
	}
	return nil
}

// validateProvisioningCredential proves the platform webhook credential is
// configured, active and has the api scope before a shared registration
// creates a hook. read_repository is not required: provisioning never reads
// repository content.
func (s *ProjectService) validateProvisioningCredential(ctx context.Context) error {
	if !s.tokens.HasProvisioning() {
		return provisioningCredentialRequiredError()
	}
	token := s.tokens.Provisioning()
	key := provisioningCredentialCacheKey(token)
	if _, ok := s.provisioningCache.get(key); ok {
		return nil
	}
	info, err := s.gitlab.GetTokenInfo(ctx, token)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		status := gitlab.StatusOf(err)
		s.logger.Warn("GitLab provisioning token lookup failed", "status", status)
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return validationError("provisioning credential was rejected",
				Detail{Field: "provisioning_credential", Message: "must be valid; update the credential referenced by gitlab.provisioning_token_env and restart the service"})
		}
		return upstreamError(status)
	}
	if err := validateProvisioningTokenInfo(info, s.now()); err != nil {
		return err
	}
	s.provisioningCache.put(key, struct{}{})
	return nil
}

// provisioningCredentialRequiredError is the actionable failure for a shared
// registration that asked for automatic webhook creation without the platform
// credential. It happens before persistence and hook creation.
func provisioningCredentialRequiredError() error {
	return validationError("provisioning credential is required for automatic webhook creation",
		Detail{Field: "provisioning_credential", Message: "configure gitlab.provisioning_token_env with a token that can manage project webhooks, then restart the service"})
}

// validateProvisioningTokenInfo applies the webhook-lifecycle requirements:
// active, unexpired and api scope. read_repository is intentionally not
// required because this credential never reads repository content.
func validateProvisioningTokenInfo(info *gitlab.TokenInfo, now time.Time) error {
	if info == nil {
		return upstreamError(0)
	}
	if !info.Active || info.Revoked {
		return validationError("provisioning credential is not active",
			Detail{Field: "provisioning_credential", Message: "must be active and not revoked"})
	}
	if info.ExpiresAt != nil && now.UTC().Format("2006-01-02") > info.ExpiresAt.UTC().Format("2006-01-02") {
		return validationError("provisioning credential is expired",
			Detail{Field: "provisioning_credential", Message: "must not be expired"})
	}
	for _, scope := range info.Scopes {
		if scope == "api" {
			return nil
		}
	}
	return validationError("provisioning credential scopes are insufficient",
		Detail{Field: "provisioning_credential", Message: "api scope is required to manage webhooks"})
}

// hookToken resolves the stored project's webhook credential and converts a
// credential configuration gap into an actionable client error instead of an
// internal 500.
func (s *ProjectService) hookToken(project *store.Project) (string, error) {
	token, err := resolveHookToken(s.tokens, s.cipher, project)
	if errors.Is(err, ErrProvisioningCredentialUnavailable) {
		return "", provisioningCredentialRequiredError()
	}
	if errors.Is(err, ErrSharedBotCredentialUnavailable) {
		return "", validationError("shared bot credential is unavailable",
			Detail{Field: "shared_bot_credential", Message: "configure gitlab.bot_token_env and restart the service"})
	}
	if err != nil {
		return "", internalError()
	}
	return token, nil
}

// Validate performs a read-only connection check. It does not persist the
// project, encrypt the token, create a webhook, enqueue a job, or call a model.
// In shared-credential mode an empty AccessToken validates the shared bot and
// the caller's membership through the same prechecks Register performs.
func (s *ProjectService) Validate(ctx context.Context, in ValidateProjectInput) (*ProjectValidation, error) {
	start := s.now()
	validation, err := s.validate(ctx, in)
	s.padPrecheckDenial(ctx, in.TrustedPlatformAdmin, start, err)
	return validation, err
}

func (s *ProjectService) validate(ctx context.Context, in ValidateProjectInput) (*ProjectValidation, error) {
	if s.gitLabOrigin == nil || s.probeRemote == nil {
		return nil, ErrProjectValidationUnavailable
	}
	ref, err := s.parseProjectRef(in.Project)
	if err != nil {
		return nil, validationError("invalid project", Detail{Field: "project", Message: "must be a positive numeric ID, namespace/path, or URL under the configured GitLab root"})
	}
	sharedMode := strings.TrimSpace(in.AccessToken) == "" && s.tokens.HasShared()
	if strings.TrimSpace(in.AccessToken) == "" && !sharedMode {
		return nil, validationError("access token is required", Detail{Field: "token", Message: "must not be empty"})
	}
	credential := in.AccessToken
	if sharedMode {
		credential = s.tokens.Shared()
	}
	// Identical shared-mode validation requests reuse one short-lived result;
	// a project or credential write invalidates it. Project-token validation
	// always probes so a revoked project token is noticed immediately.
	validationKey := ""
	if sharedMode {
		validationKey = validationCacheKey(strings.TrimSpace(in.Project), in.OwnerUserID, in.TrustedPlatformAdmin, credential)
		if cached, ok := s.validationCache.get(validationKey); ok {
			result := copyValidationResult(cached.result)
			return &result, nil
		}
	}

	ctx, cancel := context.WithTimeout(ctx, s.validationTimeout)
	defer cancel()

	project, err := s.gitlab.GetProject(ctx, credential, projectRefString(ref))
	if err != nil {
		if sharedMode {
			status := gitlab.StatusOf(err)
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				return nil, sharedBotCredentialError(status)
			}
			if !in.TrustedPlatformAdmin && gitlab.IsNotFound(err) {
				s.logger.Warn("validation precheck denied", "reason", "project_lookup", "status", status)
				return nil, registrationPrecheckDenied()
			}
			if gitlab.IsNotFound(err) {
				s.logger.Warn("GitLab validation request failed", "operation", "get_project", "status", status)
				return nil, sharedBotProjectNotFoundError()
			}
		}
		return nil, s.validationUpstreamError(ctx, "get_project", err)
	}
	if err := s.verifyProject(project, ref, true); err != nil {
		// Same reasoning as Register: the identity check runs only for a
		// project the credential can see, so its error must not differ.
		return nil, s.precheckFailure(in.TrustedPlatformAdmin, precheckProjectID(project), "project_identity", err)
	}

	var (
		username string
		access   int
		info     *gitlab.TokenInfo
		warnings []ProjectWarning
	)
	if sharedMode {
		info, err = s.sharedTokenInfo(ctx)
		if err != nil {
			status := gitlab.StatusOf(err)
			var tokenErr error
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				tokenErr = sharedBotCredentialError(status)
			} else {
				tokenErr = s.validationUpstreamError(ctx, "get_token", err)
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				// Cancellation and the validation deadline keep their existing
				// mapping; they describe this request, not the project.
				return nil, tokenErr
			}
			return nil, s.precheckFailure(in.TrustedPlatformAdmin, project.ID, "shared_token_info", tokenErr)
		}
		if err := validateSharedBotTokenInfo(info, s.now()); err != nil {
			return nil, s.precheckFailure(in.TrustedPlatformAdmin, project.ID, "shared_token_info", err)
		}
		user, botAccess, err := s.sharedBotMembership(ctx, project.ID)
		if err != nil {
			return nil, s.precheckFailure(in.TrustedPlatformAdmin, project.ID, "shared_bot_membership", err)
		}
		if !in.TrustedPlatformAdmin {
			if err := s.verifySharedRegistrantMembership(ctx, project.ID, in.OwnerUserID); err != nil {
				return nil, s.precheckFailure(in.TrustedPlatformAdmin, project.ID, "registrant_membership", err)
			}
		}
		username, access = user.Username, botAccess
	} else {
		user, err := s.gitlab.CurrentUser(ctx, credential)
		if err != nil {
			return nil, s.validationUpstreamError(ctx, "current_user", err)
		}
		if user == nil || user.ID <= 0 || strings.TrimSpace(user.Username) == "" {
			return nil, upstreamError(0)
		}
		var memberErr error
		access, memberErr = s.gitlab.GetMemberAccess(ctx, credential, project.ID, user.ID)
		if memberErr != nil {
			if !in.TrustedPlatformAdmin {
				if gitlab.IsNotFound(memberErr) {
					return nil, validationError("access level is insufficient",
						Detail{Field: "access_level", Message: "Reporter or higher is required"})
				}
				return nil, s.validationUpstreamError(ctx, "get_member", memberErr)
			}
			access = 0
		} else if access < reporterAccessLevel && !in.TrustedPlatformAdmin {
			return nil, validationError("access level is insufficient",
				Detail{Field: "access_level", Message: "Reporter or higher is required"})
		}
		info, err = s.gitlab.GetTokenInfo(ctx, credential)
		if err != nil {
			return nil, s.validationUpstreamError(ctx, "get_token", err)
		}
		if err := validateTokenInfo(info, s.now()); err != nil {
			return nil, err
		}
		username = user.Username
		warnings = validationWarnings(access, in.TrustedPlatformAdmin)
	}

	head, err := s.probeRemote(ctx, project.HTTPURLToRepo, credential)
	if err != nil {
		if errors.Is(err, context.Canceled) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, err
		}
		s.logger.Warn("repository HEAD probe failed")
		return nil, upstreamError(0)
	}
	if repo.ValidateSHA(head) != nil {
		s.logger.Warn("repository HEAD probe returned an invalid object ID")
		return nil, upstreamError(0)
	}

	result := &ProjectValidation{
		ProjectID:         project.ID,
		PathWithNamespace: project.PathWithNamespace,
		WebURL:            project.WebURL,
		DefaultBranch:     project.DefaultBranch,
		Username:          username,
		AccessLevel:       access,
		TokenScopes:       append([]string(nil), info.Scopes...),
		TokenExpiresAt:    info.ExpiresAt,
		GitHead:           strings.ToLower(head),
		Warnings:          warnings,
		SharedCredential:  sharedMode,
	}
	if sharedMode {
		s.validationCache.put(validationKey, cachedValidation{projectID: result.ProjectID, result: copyValidationResult(*result)})
	}
	return result, nil
}

// validationUpstreamError keeps GitLab and timeout failures sanitized. A
// caller cancellation propagates unchanged.
func (s *ProjectService) validationUpstreamError(ctx context.Context, op string, err error) error {
	if errors.Is(err, context.Canceled) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return err
	}
	status := gitlab.StatusOf(err)
	s.logger.Warn("GitLab validation request failed", "operation", op, "status", status)
	return upstreamError(status)
}

// parseProjectRef accepts the original ID/namespace/path forms plus a full
// URL under the trusted GitLab root. The URL is reduced to a project path; it
// is never used as an API base or Git remote directly.
func (s *ProjectService) parseProjectRef(raw string) (gitlab.ProjectRef, error) {
	if !strings.Contains(raw, "://") {
		return gitlab.ParseProjectRef(raw)
	}
	if s.gitLabOrigin == nil {
		return gitlab.ProjectRef{}, errors.New("app: full project URLs are not configured")
	}
	path, err := s.gitLabOrigin.projectPath(raw, true)
	if err != nil {
		return gitlab.ProjectRef{}, err
	}
	return gitlab.ParseProjectRef(path)
}

// verifyProject rejects mismatched project metadata. Web and clone URLs must
// stay under the trusted GitLab root before any consumer turns the stored web
// URL into a Git remote. requireClone also demands a clone URL for probing.
func (s *ProjectService) verifyProject(project *gitlab.Project, ref gitlab.ProjectRef, requireClone bool) error {
	if project == nil || project.ID <= 0 || project.PathWithNamespace == "" ||
		project.WebURL == "" || project.DefaultBranch == "" {
		return upstreamError(0)
	}
	if requireClone && project.HTTPURLToRepo == "" {
		return upstreamError(0)
	}
	if ref.ID > 0 && project.ID != ref.ID {
		return upstreamError(0)
	}
	if ref.ID == 0 && project.PathWithNamespace != ref.Path {
		return upstreamError(0)
	}
	targetPath, err := gitlab.ParseProjectRef(project.PathWithNamespace)
	if err != nil || targetPath.ID != 0 || targetPath.Path != project.PathWithNamespace {
		return upstreamError(0)
	}
	if s.gitLabOrigin == nil {
		// Legacy configurations without a trusted root cannot check URLs.
		// Validation, which performs a Git read, still refuses to run.
		if requireClone {
			return upstreamError(0)
		}
		return nil
	}
	webPath, err := s.gitLabOrigin.projectPath(project.WebURL, false)
	if err != nil || webPath != project.PathWithNamespace {
		return upstreamError(0)
	}
	if project.HTTPURLToRepo != "" {
		clonePath, err := s.gitLabOrigin.projectPath(project.HTTPURLToRepo, true)
		if err != nil || clonePath != project.PathWithNamespace {
			return upstreamError(0)
		}
	}
	return nil
}

// parseGitLabOrigin validates the operator-configured GitLab root. A missing
// root disables URL input but leaves ID/path registration working.
func parseGitLabOrigin(raw string) (*gitLabOrigin, error) {
	if raw == "" {
		return nil, nil
	}
	if strings.TrimSpace(raw) != raw || len(raw) > 2048 ||
		strings.ContainsAny(raw, "\\%#") || hasControlChar(raw) {
		return nil, errors.New("gitlab root is malformed")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Host == "" || u.Hostname() == "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("gitlab root is malformed")
	}
	base := strings.TrimRight(u.Path, "/")
	if strings.Contains(u.Path, "//") {
		return nil, errors.New("gitlab root is malformed")
	}
	if base != "" {
		if !strings.HasPrefix(base, "/") || strings.Contains(base, "//") {
			return nil, errors.New("gitlab root is malformed")
		}
		for _, segment := range strings.Split(strings.TrimPrefix(base, "/"), "/") {
			if segment == "." || segment == ".." || !projectPathSegmentRE.MatchString(segment) {
				return nil, errors.New("gitlab root is malformed")
			}
		}
	}
	return &gitLabOrigin{scheme: u.Scheme, host: strings.ToLower(u.Host), basePath: base}, nil
}

// hasControlChar rejects ASCII controls, including ones URL parsing accepts.
func hasControlChar(raw string) bool {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// projectPath extracts a validated repository path from a URL under the
// trusted root. trimGitSuffix is used for clone URLs.
func (o *gitLabOrigin) projectPath(raw string, trimGitSuffix bool) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || len(raw) > 2048 ||
		strings.ContainsAny(raw, " \\%#") || hasControlChar(raw) ||
		!strings.Contains(raw, "://") {
		return "", errors.New("project URL is malformed")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil ||
		!strings.EqualFold(u.Scheme, o.scheme) || !strings.EqualFold(u.Host, o.host) ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("project URL is outside the configured GitLab root")
	}
	rawPath := strings.TrimRight(u.Path, "/")
	prefix := o.basePath + "/"
	if !strings.HasPrefix(rawPath, prefix) {
		return "", errors.New("project URL is outside the configured GitLab root")
	}
	rel := strings.TrimPrefix(rawPath, prefix)
	if trimGitSuffix && strings.HasSuffix(rel, ".git") {
		rel = strings.TrimSuffix(rel, ".git")
		if rel == "" || strings.HasSuffix(rel, "/") {
			return "", errors.New("project URL has no project path")
		}
	}
	rel = strings.TrimRight(rel, "/")
	if rel == "" || strings.HasPrefix(rel, "/") {
		return "", errors.New("project URL has no project path")
	}
	return rel, nil
}

// List returns registered projects. Encrypted fields are never serialized.
func (s *ProjectService) List(ctx context.Context) ([]store.Project, error) {
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return nil, internalError()
	}
	return projects, nil
}

// ListFiltered returns projects matching the admin list selector.
func (s *ProjectService) ListFiltered(ctx context.Context, filter ProjectListFilter) ([]store.Project, error) {
	query := strings.TrimSpace(filter.Query)
	if len(query) > 200 {
		return nil, validationError("query is too long", Detail{Field: "q", Message: "must be at most 200 bytes"})
	}
	projects, err := s.store.ListProjectsFiltered(ctx, store.ProjectFilter{
		Query: query, Enabled: filter.Enabled, AccessUserID: filter.AccessUserID,
	})
	if err != nil {
		return nil, internalError()
	}
	return projects, nil
}

// projectPageStore is the optional bounded-read capability. The full
// ProjectStore interface stays unchanged for existing fakes.
type projectPageStore interface {
	ListProjectsFilteredPage(ctx context.Context, filter store.ProjectFilter, cursor string, limit int) ([]store.Project, string, error)
}

// ListFilteredPage returns one project page. Production SQLite implements
// the bounded method; a store without it fails instead of silently returning
// a truncated-looking full list.
func (s *ProjectService) ListFilteredPage(ctx context.Context, filter ProjectListFilter, cursor string, limit int) ([]store.Project, string, error) {
	query := strings.TrimSpace(filter.Query)
	if len(query) > 200 {
		return nil, "", validationError("query is too long", Detail{Field: "q", Message: "must be at most 200 bytes"})
	}
	paged, ok := s.store.(projectPageStore)
	if !ok {
		return nil, "", internalError()
	}
	projects, next, err := paged.ListProjectsFilteredPage(ctx,
		store.ProjectFilter{Query: query, Enabled: filter.Enabled, AccessUserID: filter.AccessUserID},
		cursor, limit)
	if err != nil {
		if errors.Is(err, store.ErrInvalidCursor) {
			return nil, "", err
		}
		return nil, "", internalError()
	}
	return projects, next, nil
}

// Update changes the profile, settings or enabled state of a project.
func (s *ProjectService) Update(ctx context.Context, id int64, in UpdateProjectInput) (*store.Project, error) {
	if id <= 0 {
		return nil, validationError("invalid project id", Detail{Field: "id", Message: "must be positive"})
	}
	if in.Profile == nil && in.Settings == nil && in.Enabled == nil {
		return nil, validationError("at least one project field is required",
			Detail{Field: "body", Message: "provide profile, settings or enabled"})
	}
	if in.Revision != nil && *in.Revision <= 0 {
		return nil, validationError("invalid project revision", Detail{Field: "revision", Message: "must be positive"})
	}
	update := store.ProjectUpdate{Enabled: in.Enabled, Revision: in.Revision}
	if in.Profile != nil {
		profile := strings.TrimSpace(*in.Profile)
		if !isReviewProfile(s.profiles, profile) {
			return nil, validationError("unknown profile", Detail{Field: "profile", Message: "profile is not defined"})
		}
		update.Profile = &profile
	}
	if in.Settings != nil {
		canonical, err := ParseSettings(*in.Settings, s.profiles)
		if err != nil {
			return nil, err
		}
		update.Settings = canonical
	}
	ws := s.workspaces.Get(id)
	unlock, err := ws.LifecycleRLock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	var project *store.Project
	write := func(ctx context.Context) error {
		var err error
		project, err = s.store.UpdateProject(ctx, id, update)
		return err
	}
	err = ws.ChangeOutboundIf(ctx, func(ctx context.Context) (bool, error) {
		var err error
		project, err = s.store.GetProject(ctx, id)
		if err != nil {
			return false, err
		}
		if update.Profile != nil && *update.Profile != project.Profile ||
			update.Enabled != nil && *update.Enabled != project.Enabled {
			return true, nil
		}
		if in.Settings != nil {
			current, err := ParseSettings(project.Settings, s.profiles)
			if err != nil || !bytes.Equal(current, update.Settings) {
				return true, nil
			}
		}
		return false, nil
	}, write)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFoundError("project not registered")
		}
		// The handler maps this to the 409 stale_revision contract; it is an
		// expected conflict, not an internal failure.
		if errors.Is(err, store.ErrStaleRevision) {
			return nil, err
		}
		s.logger.Warn("project update failed", "project_id", id)
		return nil, internalError()
	}
	if in.Enabled != nil {
		// Enabling or disabling changes whether cached validation and precheck
		// results still describe the active project.
		s.InvalidatePrecheckCache(id)
	}
	return project, nil
}

// RotateToken revalidates access and scopes, then re-encrypts the new token.
// An empty token is accepted only when the instance configures the shared bot:
// it switches the project to that credential. Shared-credential validity is
// carried by the health probe and the registration precheck rather than
// re-checked here, so projects can be switched while a rotated bot token is
// still propagating; a broken shared credential surfaces as the dedicated
// shared-credential error at call time.
func (s *ProjectService) RotateToken(ctx context.Context, id int64, token string) (*TokenRotation, error) {
	if id <= 0 {
		return nil, validationError("invalid project id", Detail{Field: "id", Message: "must be positive"})
	}
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	if strings.TrimSpace(token) == "" {
		if !s.tokens.HasShared() {
			return nil, validationError("access token is required", Detail{Field: "token", Message: "must not be empty"})
		}
		return s.switchToSharedCredential(ctx, id)
	}
	project, err := s.gitlab.GetProject(ctx, token, fmt.Sprintf("%d", id))
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		s.logger.Warn("GitLab project lookup failed during token rotation", "project_id", id, "status", gitlab.StatusOf(err))
		return nil, upstreamError(gitlab.StatusOf(err))
	}
	if project.ID != id {
		return nil, upstreamError(0)
	}
	user, err := s.gitlab.CurrentUser(ctx, token)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		s.logger.Warn("GitLab user lookup failed during token rotation", "project_id", id, "status", gitlab.StatusOf(err))
		return nil, upstreamError(gitlab.StatusOf(err))
	}
	if user == nil || user.ID <= 0 {
		return nil, upstreamError(0)
	}
	access, err := s.gitlab.GetMemberAccess(ctx, token, id, user.ID)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		s.logger.Warn("GitLab member lookup failed during token rotation", "project_id", id, "status", gitlab.StatusOf(err))
		return nil, upstreamError(gitlab.StatusOf(err))
	}
	if access < reporterAccessLevel {
		return nil, validationError("access level is insufficient",
			Detail{Field: "access_level", Message: "Reporter or higher is required"})
	}
	info, err := s.gitlab.GetTokenInfo(ctx, token)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		s.logger.Warn("GitLab token lookup failed during rotation", "project_id", id, "status", gitlab.StatusOf(err))
		return nil, upstreamError(gitlab.StatusOf(err))
	}
	if err := validateTokenInfo(info, s.now()); err != nil {
		return nil, err
	}
	tokenEnc, err := s.cipher.Seal([]byte(token), secret.TokenAAD(id))
	if err != nil {
		return nil, internalError()
	}
	if err := s.store.UpdateProjectToken(ctx, id, store.ProjectTokenUpdate{
		TokenEnc:  tokenEnc,
		ExpiresAt: info.ExpiresAt,
		Scopes:    append([]string(nil), info.Scopes...),
	}); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFoundError("project not registered")
		}
		s.logger.Warn("project token persistence failed", "project_id", id)
		return nil, internalError()
	}
	// The credential changed; drop prechecks even if the follow-up read fails.
	s.InvalidatePrecheckCache(id)
	saved, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return &TokenRotation{Project: saved, Warnings: tokenRoleWarnings(access)}, nil
}

// switchToSharedCredential stores the shared-credential sentinel. It makes no
// GitLab call and does not modify the managed hook: the hook still belongs to
// the project, and the periodic health scan re-verifies it with the
// provisioning credential, converging the pending state to enabled or failed.
// The switch itself cannot prove the shared bot is a member of this project or
// that its credential is currently valid, so the result says so explicitly.
func (s *ProjectService) switchToSharedCredential(ctx context.Context, id int64) (*TokenRotation, error) {
	if err := s.store.SwitchProjectToSharedCredential(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFoundError("project not registered")
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		s.logger.Warn("project shared credential switch failed", "project_id", id)
		return nil, internalError()
	}
	// The credential mode changed; drop prechecks even if the read-back fails.
	s.InvalidatePrecheckCache(id)
	saved, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return &TokenRotation{Project: saved, Warnings: sharedSwitchWarnings(s.tokens, saved)}, nil
}

// sharedSwitchWarnings describes what the switch intentionally did not verify.
// The first warning always applies because the switch performs no GitLab call;
// the second only applies when a managed hook exists but its health cannot be
// monitored at all. A hook-less project has nothing to monitor (#497).
func sharedSwitchWarnings(tokens *projectTokenResolver, project *store.Project) []ProjectWarning {
	warnings := []ProjectWarning{{
		Code:    WarningSharedCredentialUnverified,
		Message: "the shared bot's membership and credential validity in this project were not checked; run POST /api/v1/projects/validate with an empty token before switching",
	}}
	if project != nil && project.HookID != nil && !tokens.HasProvisioning() {
		warnings = append(warnings, ProjectWarning{
			Code:    WarningSharedHookHealthUnmonitored,
			Message: "gitlab.provisioning_token_env is not configured, so this shared project's hook health is no longer monitored; configure the provisioning credential or verify the hook manually",
		})
	}
	return warnings
}

// CreateWebhook explicitly enables the managed GitLab webhook. Repeated calls
// reuse only the recorded hook ID; an unrecorded same-URL hook belongs to the
// user and is never adopted, updated or removed. It marks the project pending
// before the API call, records enabled or failed afterwards, and never returns
// the secret or an upstream response body.
func (s *ProjectService) CreateWebhook(ctx context.Context, id int64) (*WebhookRegistration, error) {
	return s.provisionWebhook(ctx, id, false)
}

// RebuildWebhook re-provisions the managed hook with a fresh secret. It still
// reuses the recorded hook when that hook exists, so rebuild is not an
// unconditional create.
func (s *ProjectService) RebuildWebhook(ctx context.Context, id int64) (*WebhookRegistration, error) {
	return s.provisionWebhook(ctx, id, true)
}

func (s *ProjectService) provisionWebhook(ctx context.Context, id int64, rotateSecret bool) (*WebhookRegistration, error) {
	if id <= 0 {
		return nil, validationError("invalid project id", Detail{Field: "id", Message: "must be positive"})
	}
	if err := s.validatePublicURL(); err != nil {
		return nil, err
	}

	// Serialize provisioning per service, matching registration: concurrent
	// enable or rebuild requests must not create duplicate hooks.
	s.mu.Lock()
	defer s.mu.Unlock()

	project, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	token, err := s.hookToken(project)
	if err != nil {
		return nil, err
	}

	secret, secretEnc, err := s.webhookSecret(project, rotateSecret)
	if err != nil {
		return nil, err
	}
	if err := s.store.UpdateProjectWebhook(ctx, id, store.ProjectWebhookUpdate{
		State:  store.WebhookStatePending,
		Events: project.WebhookEvents,
	}); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFoundError("project not registered")
		}
		s.logger.Warn("webhook pending state persistence failed", "project_id", id)
		return nil, internalError()
	}

	hooks, err := s.gitlab.ListProjectHooks(ctx, token, id)
	if err != nil {
		return nil, s.failWebhook(ctx, project, "list", err)
	}
	hookID, found := recordedHookID(hooks, project.HookID)
	reused := found
	if !found {
		created, err := s.gitlab.CreateProjectHook(ctx, token, id, s.hookSpec(secret))
		if err != nil {
			return nil, s.failWebhook(ctx, project, "create", err)
		}
		hookID = created
	} else if err := s.gitlab.UpdateProjectHook(ctx, token, id, hookID, s.hookSpec(secret)); err != nil {
		return nil, s.failWebhook(ctx, project, "update", err)
	}

	// A hook GitLab automatically disabled may stay disabled across a
	// configuration update, so an unconditional enabled write would advertise a
	// hook that drops every event until the next health scan. Only a hook the
	// earlier list already reported as disabled is re-checked; a freshly created
	// hook has no delivery history.
	state, message := store.WebhookStateEnabled, ""
	if reused && hookAlertDisabledIn(hooks, hookID) && s.hookStillDisabled(ctx, token, id, hookID) {
		state, message = store.WebhookStateFailed, webhookDisabledMessage
	}

	if err := s.store.UpdateProjectWebhook(ctx, id, store.ProjectWebhookUpdate{
		HookID:    &hookID,
		SecretEnc: secretEnc,
		State:     state,
		Error:     message,
		Events:    append([]string(nil), managedWebhookEvents...),
		ManagedBy: store.WebhookManagedByService,
	}); err != nil {
		s.markWebhookFailed(ctx, project, "webhook state persistence failed")
		if !reused {
			if delErr := s.gitlab.DeleteProjectHook(context.WithoutCancel(ctx), token, id, hookID); delErr != nil {
				s.logger.Warn("webhook compensation failed", "project_id", id)
				return nil, &Error{Code: "internal", Message: "webhook update failed and cleanup failed", Compensate: true}
			}
		}
		s.logger.Warn("webhook state persistence failed", "project_id", id)
		return nil, internalError()
	}
	return s.webhookResult(ctx, project, hookID, secretEnc, state, message), nil
}

// hookAlertDisabledIn reports whether the listed hook is disabled in GitLab.
func hookAlertDisabledIn(hooks []gitlab.Hook, hookID int64) bool {
	for _, hook := range hooks {
		if hook.ID == hookID {
			return hookAlertDisabled(hook.AlertStatus)
		}
	}
	return false
}

// hookStillDisabled re-reads the managed hook after a configuration update,
// because GitLab may or may not clear an automatic disable on update. A failed
// read keeps the earlier disabled observation instead of claiming a recovery
// nobody saw; the health scan corrects either way.
func (s *ProjectService) hookStillDisabled(ctx context.Context, token string, projectID, hookID int64) bool {
	hooks, err := s.gitlab.ListProjectHooks(ctx, token, projectID)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Warn("webhook alert status read failed", "project_id", projectID, "error_class", errclass.Of(err))
		}
		return true
	}
	for _, hook := range hooks {
		if hook.ID == hookID {
			return hookAlertDisabled(hook.AlertStatus)
		}
	}
	// The hook vanished from the list after the update; keep the earlier
	// disabled observation rather than claiming it is enabled.
	return true
}

// webhookSecret returns the plain secret and its ciphertext. Rebuild always
// rotates. Enable keeps the stored secret so reusing a hook does not interrupt
// delivery; a stored secret that cannot be decrypted is an internal error
// instead of a silent rotation that would leave the old hook broken.
func (s *ProjectService) webhookSecret(project *store.Project, rotate bool) (string, []byte, error) {
	if !rotate && len(project.WebhookSecretEnc) > 0 {
		plain, err := s.cipher.Open(project.WebhookSecretEnc, secret.WebhookSecretAAD(project.ID))
		if err != nil {
			return "", nil, internalError()
		}
		return string(plain), nil, nil
	}
	value, err := newWebhookSecret()
	if err != nil {
		return "", nil, internalError()
	}
	enc, err := s.cipher.Seal([]byte(value), secret.WebhookSecretAAD(project.ID))
	if err != nil {
		return "", nil, internalError()
	}
	return value, enc, nil
}

// recordedHookID returns the recorded hook only when it still exists. Hooks at
// the same URL without a recorded ID are owned by another party.
func recordedHookID(hooks []gitlab.Hook, recorded *int64) (int64, bool) {
	if recorded == nil {
		return 0, false
	}
	for _, hook := range hooks {
		if hook.ID == *recorded {
			return hook.ID, true
		}
	}
	return 0, false
}

// DisableWebhook removes only the recorded service hook. A missing hook is
// already disabled; the encrypted secret is kept for a later re-enable.
func (s *ProjectService) DisableWebhook(ctx context.Context, id int64) (*store.Project, error) {
	if id <= 0 {
		return nil, validationError("invalid project id", Detail{Field: "id", Message: "must be positive"})
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	project, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if project.HookID != nil {
		token, err := s.hookToken(project)
		if err != nil {
			return nil, err
		}
		if err := s.gitlab.DeleteProjectHook(context.WithoutCancel(ctx), token, id, *project.HookID); err != nil {
			if gitlab.StatusOf(err) != 404 {
				return nil, s.failWebhook(ctx, project, "delete", err)
			}
		}
	}
	if err := s.store.UpdateProjectWebhook(ctx, id, store.ProjectWebhookUpdate{
		ClearHookID: true,
		State:       store.WebhookStateDisabled,
		Events:      project.WebhookEvents,
	}); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFoundError("project not registered")
		}
		s.logger.Warn("webhook disable state persistence failed", "project_id", id)
		return nil, internalError()
	}
	return s.Get(ctx, id)
}

func (s *ProjectService) hookSpec(secret string) gitlab.HookSpec {
	return gitlab.HookSpec{
		URL:                   s.hookURL,
		Secret:                secret,
		PushEvents:            true,
		MergeRequestsEvents:   true,
		NoteEvents:            true,
		EnableSSLVerification: true,
	}
}

// failWebhook records a bounded, sanitized failure and returns the usual
// upstream error. A caller cancellation leaves the pending state untouched.
func (s *ProjectService) failWebhook(ctx context.Context, project *store.Project, operation string, cause error) error {
	if errors.Is(cause, context.Canceled) {
		return cause
	}
	status := gitlab.StatusOf(cause)
	message := fmt.Sprintf("GitLab webhook %s failed", operation)
	if status > 0 {
		message = fmt.Sprintf("GitLab webhook %s failed (status %d)", operation, status)
	}
	switch status {
	case http.StatusUnauthorized:
		if s.tokens.UsesShared(project) {
			message += ": provisioning credential rejected"
		} else {
			message += ": project token rejected"
		}
	case http.StatusForbidden:
		if s.tokens.UsesShared(project) {
			message += ": provisioning credential lacks the Maintainer role"
		} else {
			message += ": Maintainer role required"
		}
	}
	s.markWebhookFailed(ctx, project, message)
	s.logger.Warn("GitLab webhook provisioning failed", "project_id", project.ID, "operation", operation, "status", status)
	return webhookUpstreamError(status, s.tokens.UsesShared(project))
}

// webhookUpstreamError adds the actionable cause for the two statuses a token
// problem produces; the error code stays gitlab_rejected for compatibility.
// sharedCredential selects the platform provisioning credential, which owns
// the webhook lifecycle in shared mode.
func webhookUpstreamError(status int, sharedCredential bool) error {
	err := upstreamError(status)
	switch status {
	case http.StatusUnauthorized:
		if sharedCredential {
			err.Details = []Detail{{Field: "provisioning_credential", Message: "the provisioning credential is invalid, expired or revoked; update the credential referenced by gitlab.provisioning_token_env and restart the service"}}
		} else {
			err.Details = []Detail{{Field: "token", Message: "the project token is invalid, expired or revoked; replace it"}}
		}
	case http.StatusForbidden:
		if sharedCredential {
			err.Details = []Detail{{Field: "provisioning_credential", Message: "managing project webhooks requires the provisioning credential to hold Maintainer on this project; grant the role or have a Maintainer manage the webhook in GitLab"}}
		} else {
			err.Details = []Detail{{Field: "access_level", Message: "managing project webhooks requires the Maintainer role; use a Maintainer token or have a Maintainer manage the webhook in GitLab"}}
		}
	case http.StatusNotFound:
		// GitLab hides a private project from a non-member; in shared mode the
		// project was already read by the shared bot, so the provisioning
		// account's membership is the actionable cause.
		if sharedCredential {
			err.Details = []Detail{{Field: "provisioning_credential", Message: "the provisioning credential cannot see this project; add its account to the project with Maintainer or have a Maintainer manage the webhook in GitLab"}}
		}
	}
	return err
}

// markWebhookFailed is best-effort: the original provisioning error is the
// useful one, so a failed state write is only logged.
func (s *ProjectService) markWebhookFailed(ctx context.Context, project *store.Project, message string) {
	if err := s.store.UpdateProjectWebhook(context.WithoutCancel(ctx), project.ID, store.ProjectWebhookUpdate{
		State:  store.WebhookStateFailed,
		Error:  message,
		Events: project.WebhookEvents,
	}); err != nil {
		s.logger.Warn("webhook failure state persistence failed", "project_id", project.ID)
	}
}

// webhookResult reads the committed row back, falling back to the known values
// when the diagnostic read fails.
func (s *ProjectService) webhookResult(ctx context.Context, fallback *store.Project, hookID int64, secretEnc []byte, state, message string) *WebhookRegistration {
	saved, err := s.Get(ctx, fallback.ID)
	if err != nil {
		copy := *fallback
		copy.HookID = &hookID
		if len(secretEnc) > 0 {
			copy.WebhookSecretEnc = secretEnc
		}
		copy.WebhookState = state
		copy.WebhookEvents = append([]string(nil), managedWebhookEvents...)
		copy.WebhookError = message
		copy.WebhookManagedBy = store.WebhookManagedByService
		s.logger.Warn("project read-back after webhook update failed", "project_id", fallback.ID)
		saved = &copy
	}
	return &WebhookRegistration{Project: saved, HookID: hookID}
}

// Delete commits the registration deletion before removing local project data.
func (s *ProjectService) Delete(ctx context.Context, id int64) error {
	if id <= 0 {
		return validationError("invalid project id", Detail{Field: "id", Message: "must be positive"})
	}
	ws := s.workspaces.Get(id)
	// Drain before taking locks held by reviews, then fence new sends before
	// deletion without acquiring a content lock inside the gate callback. The
	// drain is bounded by ChangeOutbound; lifecycle and content waits stay
	// under the caller's context.
	if err := ws.ChangeOutbound(ctx, func(context.Context) error { return nil }); err != nil {
		return err
	}
	// Serialize with enable/disable/register only after the per-project drain.
	s.mu.Lock()
	defer s.mu.Unlock()
	// Lock order: lifecycle first, content second, then the outbound gate.
	unlockLifecycle, err := ws.LifecycleLock(ctx)
	if err != nil {
		return err
	}
	defer unlockLifecycle()
	unlock, err := ws.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	err = ws.ChangeOutbound(ctx, func(ctx context.Context) error {
		return s.deleteProjectLocked(ctx, id)
	})
	return err
}

func (s *ProjectService) deleteProjectLocked(ctx context.Context, id int64) error {
	project, err := s.store.GetProject(ctx, id)
	missing := errors.Is(err, store.ErrNotFound)
	if err != nil && !missing {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return internalError()
	}
	exists, err := s.projectDataExists(id)
	if err != nil {
		s.logger.Warn("project data inspection failed", "project_id", id)
		return internalError()
	}
	if missing {
		if exists {
			return conflictError("local project data remains; manual cleanup is required")
		}
		return notFoundError("project not registered")
	}
	if s.projectExtensions != nil {
		if err := s.projectExtensions.CloseProject(id); err != nil {
			s.logger.Warn("project extensions close failed", "project_id", id)
			return internalError()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if project.HookID != nil {
		if token, decErr := resolveHookToken(s.tokens, s.cipher, project); decErr != nil {
			s.logger.Warn("webhook credential resolution failed during delete", "project_id", id)
		} else {
			hookCtx, cancel := context.WithTimeout(ctx, defaultValidationTimeout)
			delErr := s.gitlab.DeleteProjectHook(hookCtx, token, id, *project.HookID)
			cancel()
			if delErr != nil {
				s.logger.Warn("webhook removal failed during project delete", "project_id", id, "status", gitlab.StatusOf(delErr))
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.store.DeleteProject(ctx, id); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if errors.Is(err, store.ErrNotFound) {
			return notFoundError("project not registered")
		}
		s.logger.Warn("project delete failed", "project_id", id)
		return internalError()
	}
	// The registration is gone even if workspace cleanup below fails, so cached
	// prechecks must not survive the Compensate error path either.
	s.InvalidatePrecheckCache(id)
	if err := s.removeProjectData(id); err != nil {
		s.logger.Warn("project workspace cleanup failed after registration deletion", "project_id", id)
		return &Error{Code: "internal", Message: "project registration deleted but local cleanup is incomplete", Compensate: true}
	}
	return nil
}

// projectDataExists checks both targets without following symlinked parents.
func (s *ProjectService) projectDataExists(id int64) (bool, error) {
	exists := false
	for _, path := range s.projectDataPaths(id) {
		found, err := inspectPathUnder(s.workspace, path)
		if err != nil {
			return false, err
		}
		exists = exists || found
	}
	return exists, nil
}

func (s *ProjectService) projectDataPaths(id int64) []string {
	return []string{
		filepath.Join(s.workspace, strconv.FormatInt(id, 10)),
		projectSkillsContainer(s.workspace, id),
	}
}

// removeProjectData removes the project workspace and its managed skill
// directory. It refuses to follow symlinked workspace roots.
func (s *ProjectService) removeProjectData(id int64) error {
	for _, path := range s.projectDataPaths(id) {
		if err := removePathUnder(s.workspace, path); err != nil {
			return err
		}
	}
	return nil
}

// removePathUnder removes target only when every existing component from root
// to its parent is a real directory. A symlinked workspace root or parent
// must never redirect cleanup outside the configured workspace.
func removePathUnder(root, target string) error {
	if _, err := inspectPathUnder(root, target); err != nil {
		return err
	}
	return removePath(target)
}

func inspectPathUnder(root, target string) (bool, error) {
	if !filepath.IsAbs(root) {
		return false, errors.New("app: workspace root is not absolute")
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, errors.New("app: cleanup path is outside the workspace")
	}
	current := root
	parts := strings.Split(rel, string(filepath.Separator))
	parents := parts[:len(parts)-1]
	for i := 0; i <= len(parents); i++ {
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false, errors.New("app: cleanup parent is not a real directory")
		}
		if i < len(parents) {
			current = filepath.Join(current, parents[i])
		}
	}
	_, err = os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func removePath(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return os.Remove(path)
	}
	return os.RemoveAll(path)
}

// Get returns one registered project.
func (s *ProjectService) Get(ctx context.Context, id int64) (*store.Project, error) {
	if id <= 0 {
		return nil, validationError("invalid project id", Detail{Field: "id", Message: "must be positive"})
	}
	project, err := s.store.GetProject(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFoundError("project not registered")
		}
		return nil, internalError()
	}
	return project, nil
}

func (s *ProjectService) validatePublicURL() error {
	if s.publicURL == "" {
		return validationError("server.public_url is required for auto_webhook", Detail{Field: "auto_webhook", Message: "public_url is not configured"})
	}
	u, err := url.Parse(s.publicURL)
	if err != nil || u.Host == "" || u.User != nil ||
		(u.Scheme != "http" && u.Scheme != "https") ||
		u.RawQuery != "" || u.Fragment != "" {
		return validationError("server.public_url is invalid", Detail{Field: "auto_webhook", Message: "public_url is not usable"})
	}
	return nil
}

func validateTokenInfo(info *gitlab.TokenInfo, now time.Time) error {
	if info == nil {
		return upstreamError(0)
	}
	if !info.Active || info.Revoked {
		return validationError("access token is not active", Detail{Field: "token", Message: "must be active and not revoked"})
	}
	if info.ExpiresAt != nil {
		// GitLab returns a date, not a timestamp: a token remains valid through
		// the whole UTC day named by expires_at.
		if now.UTC().Format("2006-01-02") > info.ExpiresAt.UTC().Format("2006-01-02") {
			return validationError("access token is expired", Detail{Field: "token", Message: "must not be expired"})
		}
	}
	scopes := make(map[string]bool, len(info.Scopes))
	for _, scope := range info.Scopes {
		scopes[scope] = true
	}
	var missing []Detail
	if !scopes["api"] {
		missing = append(missing, Detail{Field: "token.scopes", Message: "api scope is required"})
	}
	if !scopes["read_repository"] {
		missing = append(missing, Detail{Field: "token.scopes", Message: "read_repository scope is required"})
	}
	if len(missing) > 0 {
		return validationError("access token scopes are insufficient", missing...)
	}
	return nil
}

func projectRefString(ref gitlab.ProjectRef) string {
	if ref.ID > 0 {
		return fmt.Sprintf("%d", ref.ID)
	}
	return ref.Path
}

func newWebhookSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("app: generate webhook secret: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// sleepContext waits for d or until ctx ends, whichever comes first.
func sleepContext(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}
