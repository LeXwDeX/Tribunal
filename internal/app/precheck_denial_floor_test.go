package app

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/LeXwDeX/tribunal/internal/config"
	"github.com/LeXwDeX/tribunal/internal/gitlab"
	"github.com/LeXwDeX/tribunal/internal/repo"
	"github.com/LeXwDeX/tribunal/internal/workspace"
)

const testDenialFloor = 2 * time.Second

// denialClock is a manual clock shared by the service, the timed GitLab fake
// and the recording sleep, so elapsed time is fully deterministic.
type denialClock struct {
	mu  sync.Mutex
	now time.Time
}

func newDenialClock() *denialClock {
	return &denialClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *denialClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *denialClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// timedSharedBotAPI charges a fixed duration on the manual clock for every
// project and member lookup, modelling GitLab round trips.
type timedSharedBotAPI struct {
	*sharedBotAPI
	clock *denialClock
	step  time.Duration
}

func (f *timedSharedBotAPI) GetProject(ctx context.Context, token, ref string) (*gitlab.Project, error) {
	f.clock.Advance(f.step)
	return f.sharedBotAPI.GetProject(ctx, token, ref)
}

func (f *timedSharedBotAPI) GetMemberAccess(ctx context.Context, token string, projectID, userID int64) (int, error) {
	f.clock.Advance(f.step)
	return f.sharedBotAPI.GetMemberAccess(ctx, token, projectID, userID)
}

// recordingSleep advances the manual clock instead of waiting.
type recordingSleep struct {
	mu    sync.Mutex
	clock *denialClock
	calls []time.Duration
}

func (r *recordingSleep) sleep(_ context.Context, d time.Duration) {
	r.mu.Lock()
	r.calls = append(r.calls, d)
	r.mu.Unlock()
	r.clock.Advance(d)
}

func (r *recordingSleep) recorded() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.calls...)
}

type denialFloorFixture struct {
	service *ProjectService
	api     *timedSharedBotAPI
	clock   *denialClock
	sleeper *recordingSleep
}

func newDenialFloorFixture(t *testing.T, step time.Duration, configure func(*sharedBotAPI)) *denialFloorFixture {
	t.Helper()
	clock := newDenialClock()
	inner := newSharedBotAPI()
	configureSharedBot(inner)
	if configure != nil {
		configure(inner)
	}
	api := &timedSharedBotAPI{sharedBotAPI: inner, clock: clock, step: step}
	service := newSharedBotProjectService(t, openTestStore(t), api, sharedBotToken, clock.Now)
	sleeper := &recordingSleep{clock: clock}
	service.denialFloor = testDenialFloor
	service.sleep = sleeper.sleep
	return &denialFloorFixture{service: service, api: api, clock: clock, sleeper: sleeper}
}

func projectInvisible(api *sharedBotAPI) {
	api.fakeGitLab.mu.Lock()
	api.projectErr = &gitlab.Error{Op: "get_project", Status: http.StatusNotFound}
	api.fakeGitLab.mu.Unlock()
}

func registrantNotMember(api *sharedBotAPI) {
	api.setAccess(sharedBotToken, registrantUserID, 10)
}

type precheckCall func(ctx context.Context, s *ProjectService, trusted bool) error

func registerCall(ctx context.Context, s *ProjectService, trusted bool) error {
	_, err := s.Register(ctx, RegisterInput{Project: "42", OwnerUserID: registrantUserID, AutoWebhook: true, TrustedPlatformAdmin: trusted})
	return err
}

func validateCall(ctx context.Context, s *ProjectService, trusted bool) error {
	_, err := s.Validate(ctx, ValidateProjectInput{Project: "42", OwnerUserID: registrantUserID, TrustedPlatformAdmin: trusted})
	return err
}

var precheckCalls = []struct {
	name string
	call precheckCall
}{
	{"register", registerCall},
	{"validate", validateCall},
}

// A non-admin's unified denial takes the same total time whether the shared
// bot cannot see the project (one lookup) or sees it but the registrant is
// not a member (several lookups), so timing does not reveal visibility.
func TestPrecheckDenialPaddedToFloorForNonAdmin(t *testing.T) {
	paths := []struct {
		name      string
		configure func(*sharedBotAPI)
	}{
		{"project invisible", projectInvisible},
		{"registrant not member", registrantNotMember},
	}
	for _, op := range precheckCalls {
		for _, path := range paths {
			t.Run(op.name+" "+path.name, func(t *testing.T) {
				f := newDenialFloorFixture(t, 100*time.Millisecond, path.configure)
				start := f.clock.Now()

				err := op.call(context.Background(), f.service, false)
				assertUnifiedPrecheckDenial(t, err)
				if calls := f.sleeper.recorded(); len(calls) != 1 || calls[0] <= 0 {
					t.Fatalf("sleep calls = %v, want one positive wait", calls)
				}
				if total := f.clock.Now().Sub(start); total != testDenialFloor {
					t.Fatalf("total denial time = %v, want floor %v", total, testDenialFloor)
				}
			})
		}
	}
}

// When the prechecks themselves already took longer than the floor, the
// denial is returned without any extra wait.
func TestPrecheckDenialSkipsWaitPastFloor(t *testing.T) {
	for _, op := range precheckCalls {
		t.Run(op.name, func(t *testing.T) {
			f := newDenialFloorFixture(t, testDenialFloor+time.Second, registrantNotMember)

			err := op.call(context.Background(), f.service, false)
			assertUnifiedPrecheckDenial(t, err)
			if calls := f.sleeper.recorded(); len(calls) != 0 {
				t.Fatalf("sleep calls = %v, want none past the floor", calls)
			}
		})
	}
}

// A clock that steps back while the prechecks run must not stretch the wait
// beyond the floor.
func TestPrecheckDenialWaitCappedAtFloorWhenClockStepsBack(t *testing.T) {
	for _, op := range precheckCalls {
		t.Run(op.name, func(t *testing.T) {
			f := newDenialFloorFixture(t, -3*time.Second, projectInvisible)

			err := op.call(context.Background(), f.service, false)
			assertUnifiedPrecheckDenial(t, err)
			if calls := f.sleeper.recorded(); len(calls) != 1 || calls[0] != testDenialFloor {
				t.Fatalf("sleep calls = %v, want one wait of the floor %v", calls, testDenialFloor)
			}
		})
	}
}

// The production runtime must hand the default floor to the project service;
// without it the padding silently turns off.
func TestRuntimeWiresDefaultPrecheckDenialFloor(t *testing.T) {
	cfg := &config.Config{
		Workspace: config.WorkspaceConfig{Root: t.TempDir(), RunCleanupAfter: time.Hour},
		Storage: config.StorageConfig{
			LLMCallRetention:  time.Hour,
			DeliveryRetention: time.Hour,
			JobRetention:      time.Hour,
			ContextVersions:   1,
		},
		Engine:   config.EngineConfig{MaxConcurrentNodes: 1, DefaultNodeTimeout: time.Minute},
		Profiles: testProfiles(),
	}
	runtime, err := NewRuntime(context.Background(), cfg, RuntimeDeps{
		Store:  openTestStore(t),
		Cipher: newTestCipher(t),
		GitLab: newRuntimeTestGitLab(),
		LLM:    runtimeTestClients{},
		Git:    repoGit{git: &repo.Git{}},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(func() { _ = runtime.Close() })

	if got := runtime.Projects().denialFloor; got != DefaultPrecheckDenialFloor {
		t.Fatalf("runtime project service denialFloor = %v, want %v", got, DefaultPrecheckDenialFloor)
	}
}

// Only the non-admin unified denial is padded: admin answers, successes and a
// rejected credential (401) keep their natural timing.
func TestPrecheckDenialFloorNotAppliedToOtherOutcomes(t *testing.T) {
	cases := []struct {
		name      string
		trusted   bool
		configure func(*sharedBotAPI)
		check     func(t *testing.T, err error)
	}{
		{name: "admin invisible project", trusted: true, configure: projectInvisible, check: func(t *testing.T, err error) {
			assertAppError(t, err, "gitlab_rejected", "shared_bot_access")
		}},
		{name: "admin bot below reporter", trusted: true, configure: func(api *sharedBotAPI) {
			api.setAccess(sharedBotToken, botUserID, 10)
		}, check: func(t *testing.T, err error) {
			if err == nil {
				t.Fatal("admin precheck failure returned nil")
			}
		}},
		{name: "non-admin success", configure: nil, check: func(t *testing.T, err error) {
			if err != nil {
				t.Fatalf("success path: %v", err)
			}
		}},
		{name: "non-admin credential rejected", configure: func(api *sharedBotAPI) {
			api.infoErrs[sharedBotToken] = &gitlab.Error{Op: "token_info", Status: http.StatusUnauthorized}
		}, check: func(t *testing.T, err error) {
			assertAppError(t, err, "gitlab_rejected", "shared_bot_credential")
		}},
	}
	for _, op := range precheckCalls {
		for _, tc := range cases {
			t.Run(op.name+" "+tc.name, func(t *testing.T) {
				f := newDenialFloorFixture(t, 100*time.Millisecond, tc.configure)

				err := op.call(context.Background(), f.service, tc.trusted)
				tc.check(t, err)
				if calls := f.sleeper.recorded(); len(calls) != 0 {
					t.Fatalf("sleep calls = %v, want none", calls)
				}
			})
		}
	}
}

// Cancelling the caller's request ends the padding early and still returns
// the original unified denial rather than a context error.
func TestPrecheckDenialFloorWaitEndsOnCancel(t *testing.T) {
	for _, op := range precheckCalls {
		t.Run(op.name, func(t *testing.T) {
			f := newDenialFloorFixture(t, 0, projectInvisible)
			f.service.denialFloor = time.Hour
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			waited := 0
			f.service.sleep = func(ctx context.Context, d time.Duration) {
				waited++
				cancel()
				sleepContext(ctx, d)
			}

			done := make(chan error, 1)
			go func() { done <- op.call(ctx, f.service, false) }()
			select {
			case err := <-done:
				assertUnifiedPrecheckDenial(t, err)
				if errors.Is(err, context.Canceled) {
					t.Fatalf("error = %v, want the unified denial", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("denial padding ignored cancellation")
			}
			if waited != 1 {
				t.Fatalf("sleep calls = %d, want 1", waited)
			}
		})
	}
}

// The floor comes from ProjectServiceConfig; zero leaves it disabled.
func TestNewProjectServiceDenialFloorFromConfig(t *testing.T) {
	base := func(floor time.Duration) ProjectServiceConfig {
		cfg := ProjectServiceConfig{
			Store:       openTestStore(t),
			GitLab:      newSharedBotAPI(),
			Cipher:      newTestCipher(t),
			Profiles:    testProfiles(),
			Workspace:   workspace.NewManager(t.TempDir(), nil),
			DenialFloor: floor,
		}
		return cfg
	}
	for _, floor := range []time.Duration{0, DefaultPrecheckDenialFloor} {
		service, err := NewProjectService(base(floor))
		if err != nil {
			t.Fatalf("NewProjectService: %v", err)
		}
		if service.denialFloor != floor || service.sleep == nil {
			t.Fatalf("denialFloor = %v (sleep set %v), want %v", service.denialFloor, service.sleep != nil, floor)
		}
	}
	if DefaultPrecheckDenialFloor != 2*time.Second {
		t.Fatalf("DefaultPrecheckDenialFloor = %v, want 2s", DefaultPrecheckDenialFloor)
	}
}
