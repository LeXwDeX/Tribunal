package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LeXwDeX/tribunal/internal/agent"
	"github.com/LeXwDeX/tribunal/internal/config"
	"github.com/LeXwDeX/tribunal/internal/gitlab"
	"github.com/LeXwDeX/tribunal/internal/jobs"
	"github.com/LeXwDeX/tribunal/internal/llm"
	"github.com/LeXwDeX/tribunal/internal/repo"
	"github.com/LeXwDeX/tribunal/internal/review"
	"github.com/LeXwDeX/tribunal/internal/store"
	"github.com/LeXwDeX/tribunal/internal/store/sqlite"
	"github.com/LeXwDeX/tribunal/internal/workspace"
	"github.com/LeXwDeX/tribunal/pkg/dag"
	"github.com/LeXwDeX/tribunal/prompts"
)

// reviewGitLab is a small in-memory GitLab fake for F1/F7/F8 tests.
type reviewGitLab struct {
	mu      sync.Mutex
	project *gitlab.Project

	mr      *gitlab.MergeRequest
	version *gitlab.Version
	diffs   []gitlab.FileDiff
	docs    map[string]string
	rawErr  map[string]error
	mrErr   error
	noteErr error

	notes         []gitlab.Note
	nextNoteID    int64
	discussions   []gitlab.Discussion
	nextDiscID    int64
	statuses      []gitlab.CommitStatus
	awards        map[int64][]gitlab.Award
	nextAwardID   int64
	awardErr      error
	addAwardErr   error
	delAwardErr   error
	noteUpdateErr error
	noteDeleteErr error
	statusNoteErr error
	noteDeletes   int
	currentUser   *gitlab.User

	pipelines     []gitlab.Pipeline
	jobs          []gitlab.Job
	jobTraces     map[int64]string
	jobTraceErrs  map[int64]error
	jobTraceCalls []int64

	summaryCreates     int
	summaryUpdates     int
	discussionCreates  int
	discussionUpdates  int
	discussionResolves []bool
	statusUpdates      []string
}

func newReviewGitLab(head string) *reviewGitLab {
	return &reviewGitLab{
		project: &gitlab.Project{ID: 42, PathWithNamespace: "group/repo", WebURL: "https://gitlab.example.com/group/repo", HTTPURLToRepo: "https://gitlab.example.com/group/repo.git"},
		mr: &gitlab.MergeRequest{
			IID:             7,
			State:           "opened",
			TargetProjectID: 42,
			SHA:             head,
			Title:           "Add feature",
			SourceBranch:    "feature",
			TargetBranch:    "main",
			Labels:          []string{},
			WebURL:          "https://gitlab.example.com/group/repo/-/merge_requests/7",
			Author:          &gitlab.User{ID: 12, Username: "alice"},
		},
		version: &gitlab.Version{
			ID:       1,
			BaseSHA:  strings.Repeat("1", 40),
			StartSHA: strings.Repeat("2", 40),
			HeadSHA:  head,
		},
		diffs: []gitlab.FileDiff{{
			NewPath: "main.go",
			Diff:    "@@ -1,2 +1,3 @@\n a\n+bad := 1\n b\n",
		}},
		docs:        map[string]string{},
		rawErr:      map[string]error{},
		nextNoteID:  100,
		nextDiscID:  200,
		awards:      map[int64][]gitlab.Award{},
		nextAwardID: 700,
		currentUser: &gitlab.User{ID: 9, Username: "review-bot"},
	}
}

func (f *reviewGitLab) GetProject(context.Context, string, string) (*gitlab.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.project == nil {
		return nil, fmt.Errorf("missing project")
	}
	p := *f.project
	return &p, nil
}

func (f *reviewGitLab) CurrentUser(context.Context, string) (*gitlab.User, error) {
	return f.currentUser, nil
}

func (f *reviewGitLab) GetMergeRequest(context.Context, string, int64, int64) (*gitlab.MergeRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mrErr != nil {
		return nil, f.mrErr
	}
	copy := *f.mr
	return &copy, nil
}

func (f *reviewGitLab) LatestMRVersion(context.Context, string, int64, int64) (*gitlab.Version, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copy := *f.version
	return &copy, nil
}

func (f *reviewGitLab) ListMRDiffs(context.Context, string, int64, int64) ([]gitlab.FileDiff, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gitlab.FileDiff(nil), f.diffs...), nil
}

func (f *reviewGitLab) ListMRPipelines(context.Context, string, int64, int64) ([]gitlab.Pipeline, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gitlab.Pipeline(nil), f.pipelines...), nil
}

func (f *reviewGitLab) ListPipelineJobs(context.Context, string, int64, int64) ([]gitlab.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gitlab.Job(nil), f.jobs...), nil
}

func (f *reviewGitLab) GetJobTrace(_ context.Context, _ string, _, jobID int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobTraceCalls = append(f.jobTraceCalls, jobID)
	if err, ok := f.jobTraceErrs[jobID]; ok {
		return "", err
	}
	return f.jobTraces[jobID], nil
}

func (f *reviewGitLab) traceCallIDs() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int64(nil), f.jobTraceCalls...)
}

func (f *reviewGitLab) ListClosingIssues(context.Context, string, int64, int64) ([]gitlab.Issue, error) {
	return nil, nil
}

func (f *reviewGitLab) GetRawFile(_ context.Context, _ string, _ int64, path, _ string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.rawErr[path]; ok {
		return nil, err
	}
	if body, ok := f.docs[path]; ok {
		return []byte(body), nil
	}
	return nil, &gitlab.Error{Op: "get_raw_file", Status: 404}
}

func (f *reviewGitLab) GetRawFileSized(ctx context.Context, token string, projectID int64, path, ref string, _ int64) ([]byte, error) {
	return f.GetRawFile(ctx, token, projectID, path, ref)
}

func (f *reviewGitLab) ListMRNotes(context.Context, string, int64, int64) ([]gitlab.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gitlab.Note(nil), f.notes...), nil
}

func (f *reviewGitLab) CreateMRNote(_ context.Context, _ string, _, _ int64, body string) (*gitlab.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noteErr != nil {
		return nil, f.noteErr
	}
	if f.statusNoteErr != nil && strings.HasPrefix(body, reviewStatusMarkerPrefix) {
		return nil, f.statusNoteErr
	}
	f.nextNoteID++
	note := gitlab.Note{ID: f.nextNoteID, Body: body, AuthorID: f.currentUser.ID}
	f.notes = append(f.notes, note)
	f.summaryCreates++
	f.recordStatusBody(body)
	return &note, nil
}

func (f *reviewGitLab) UpdateMRNote(_ context.Context, _ string, _, _, noteID int64, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noteUpdateErr != nil {
		return f.noteUpdateErr
	}
	if f.statusNoteErr != nil && strings.HasPrefix(body, reviewStatusMarkerPrefix) {
		return f.statusNoteErr
	}
	for i := range f.notes {
		if f.notes[i].ID == noteID {
			f.notes[i].Body = body
			f.summaryUpdates++
			f.recordStatusBody(body)
			return nil
		}
	}
	// GitLab's note update endpoint also edits finding discussion notes.
	for i := range f.discussions {
		for j := range f.discussions[i].Notes {
			if f.discussions[i].Notes[j].ID == noteID {
				f.discussions[i].Notes[j].Body = body
				f.discussionUpdates++
				return nil
			}
		}
	}
	return &gitlab.Error{Op: "update_note", Status: 404}
}

func (f *reviewGitLab) DeleteMRNote(_ context.Context, _ string, _, _, noteID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noteDeleteErr != nil {
		return f.noteDeleteErr
	}
	for i := range f.notes {
		if f.notes[i].ID == noteID {
			f.notes = append(f.notes[:i], f.notes[i+1:]...)
			f.noteDeletes++
			return nil
		}
	}
	return &gitlab.Error{Op: "delete_note", Status: 404}
}

func (f *reviewGitLab) recordStatusBody(body string) {
	if strings.HasPrefix(body, reviewStatusMarkerPrefix) {
		f.statusUpdates = append(f.statusUpdates, body)
	}
}

func (f *reviewGitLab) ListDiscussions(context.Context, string, int64, int64) ([]gitlab.Discussion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]gitlab.Discussion, len(f.discussions))
	copy(out, f.discussions)
	return out, nil
}

func (f *reviewGitLab) AddDiscussionNote(_ context.Context, _ string, _, _ int64, discussionID, body string) (*gitlab.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextNoteID++
	note := gitlab.Note{ID: f.nextNoteID, Body: body, DiscussionID: discussionID}
	if f.currentUser != nil {
		note.AuthorID = f.currentUser.ID
	}
	for i := range f.discussions {
		if f.discussions[i].ID == discussionID {
			f.discussions[i].Notes = append(f.discussions[i].Notes, note)
			break
		}
	}
	return &note, nil
}

func (f *reviewGitLab) CreateDiscussion(_ context.Context, _ string, _, _ int64, d gitlab.NewDiscussion) (*gitlab.Discussion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextDiscID++
	noteID := f.nextNoteID + 1000 + f.nextDiscID
	discussion := gitlab.Discussion{
		ID:    fmt.Sprintf("discussion-%d", f.nextDiscID),
		Notes: []gitlab.Note{{ID: noteID, Body: d.Body, AuthorID: f.currentUser.ID, Resolvable: true}},
	}
	f.discussions = append(f.discussions, discussion)
	f.discussionCreates++
	return &discussion, nil
}

func (f *reviewGitLab) ResolveDiscussion(_ context.Context, _ string, _, _ int64, discussionID string, resolved bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.discussionResolves = append(f.discussionResolves, resolved)
	for i := range f.discussions {
		if f.discussions[i].ID != discussionID {
			continue
		}
		for j := range f.discussions[i].Notes {
			f.discussions[i].Notes[j].Resolved = resolved
		}
		return nil
	}
	return &gitlab.Error{Op: "resolve_discussion", Status: 404}
}

func (f *reviewGitLab) SetCommitStatus(_ context.Context, _ string, _ int64, _ string, st gitlab.CommitStatus) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, st)
	return nil
}

func (f *reviewGitLab) ListNoteAwards(_ context.Context, _ string, _, _, noteID int64) ([]gitlab.Award, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.awardErr != nil {
		return nil, f.awardErr
	}
	return append([]gitlab.Award(nil), f.awards[noteID]...), nil
}

func (f *reviewGitLab) AddNoteAward(_ context.Context, _ string, _, _, noteID int64, name string) (*gitlab.Award, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addAwardErr != nil {
		return nil, f.addAwardErr
	}
	f.nextAwardID++
	award := gitlab.Award{ID: f.nextAwardID, Name: name, UserID: f.currentUser.ID, Username: f.currentUser.Username}
	f.awards[noteID] = append(f.awards[noteID], award)
	return &award, nil
}

func (f *reviewGitLab) DeleteNoteAward(_ context.Context, _ string, _, _, noteID, awardID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.delAwardErr != nil {
		return f.delAwardErr
	}
	awards := f.awards[noteID]
	for i, award := range awards {
		if award.ID != awardID {
			continue
		}
		f.awards[noteID] = append(append([]gitlab.Award(nil), awards[:i]...), awards[i+1:]...)
		return nil
	}
	return &gitlab.Error{Op: "delete_note_award", Status: 404}
}

func (f *reviewGitLab) noteCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.notes)
}

func (f *reviewGitLab) noteBodies() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.notes))
	for _, note := range f.notes {
		out = append(out, note.Body)
	}
	return out
}

// fakeGitOps implements GitOps without touching a real repository.
type fakeGitOps struct {
	mu          sync.Mutex
	head        string
	ancestor    bool
	changed     []string
	worktrees   map[string]bool
	dirHeads    map[string]string
	addCalls    int
	removeCalls int
	// onFetch runs inside Fetch so a test can change the world while a run
	// is preparing its checkout.
	onFetch func() error
}

func newFakeGitOps(head string) *fakeGitOps {
	return &fakeGitOps{head: head, worktrees: map[string]bool{}, dirHeads: map[string]string{}}
}

func (f *fakeGitOps) EnsureMirror(context.Context, string, string, repo.Auth) error { return nil }
func (f *fakeGitOps) Fetch(context.Context, string, repo.Auth, ...string) error {
	f.mu.Lock()
	hook := f.onFetch
	f.mu.Unlock()
	if hook != nil {
		return hook()
	}
	return nil
}

func (f *fakeGitOps) Resolve(_ context.Context, dir, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if head, ok := f.dirHeads[dir]; ok {
		return head, nil
	}
	return f.head, nil
}

func (f *fakeGitOps) AddWorktree(_ context.Context, _, dir, head string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addCalls++
	f.worktrees[dir] = true
	f.dirHeads[dir] = head
	return writeTestDir(dir)
}

func (f *fakeGitOps) RemoveWorktree(_ context.Context, _, dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeCalls++
	delete(f.worktrees, dir)
	delete(f.dirHeads, dir)
	return nil
}

func (f *fakeGitOps) Checkout(context.Context, string, string) error { return nil }

func (f *fakeGitOps) ChangedFiles(context.Context, string, string, string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.changed...), nil
}

func (f *fakeGitOps) IsAncestor(context.Context, string, string, string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ancestor, nil
}

func (f *fakeGitOps) FileDiff(_ context.Context, _, _, _, path string) (*repo.FileDiff, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, changed := range f.changed {
		if changed == path {
			return &repo.FileDiff{OldPath: path, Deleted: true}, nil
		}
	}
	return nil, nil
}

func writeTestDir(dir string) error {
	return os.MkdirAll(dir, 0o700)
}

type fakeAgentRunner struct {
	mu       sync.Mutex
	calls    int
	block    <-chan struct{}
	started  chan struct{}
	startOne sync.Once
	// findings, when set, replaces the default single finding of every run.
	findings []review.FindingOut
}

func (f *fakeAgentRunner) Run(ctx context.Context, _ agent.RunSpec) (*agent.RunResult, error) {
	f.mu.Lock()
	f.calls++
	started, block := f.started, f.block
	if started != nil {
		f.startOne.Do(func() { close(started) })
	}
	f.mu.Unlock()
	if block != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-block:
		}
	}
	if override := f.findings; override != nil {
		return &agent.RunResult{
			Output: &review.CodeReviewOut{Summary: "issues found", Findings: append([]review.FindingOut(nil), override...)},
			Usage:  llm.Usage{InputTokens: 10, OutputTokens: 5},
		}, nil
	}
	return &agent.RunResult{
		Output: &review.CodeReviewOut{
			Summary: "one issue found",
			Findings: []review.FindingOut{{
				Path:       "main.go",
				Line:       2,
				Side:       "new",
				Severity:   review.SeverityP2,
				Category:   "correctness",
				Title:      "bad assignment",
				Body:       "the assignment is wrong",
				Evidence:   "bad := 1",
				Confidence: review.ConfidenceHigh,
			}},
		},
		Usage: llm.Usage{InputTokens: 10, OutputTokens: 5},
	}, nil
}

// setBlock replaces the start signal and block gate atomically. The run signal
// has one-shot semantics, so a new signal resets its Once before publication.
func (f *fakeAgentRunner) setBlock(block <-chan struct{}, started chan struct{}) {
	f.mu.Lock()
	f.block, f.started = block, started
	f.startOne = sync.Once{}
	f.mu.Unlock()
}

func (f *fakeAgentRunner) startedSignal() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.started
}

func (f *fakeAgentRunner) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func testReviewProfile() config.ProfileConfig {
	return config.ProfileConfig{
		Propose: []config.ProposeConfig{
			{Block: "code-review", Provider: "fake"},
		},
		Challenge:   config.ChallengeConfig{Provider: "fake", Only: []string{"P0", "P1"}},
		OnUncertain: "mark",
		Synthesize:  config.SynthesizeConfig{Mode: "code"},
		Plan:        config.PlanConfig{Mode: "code", PackageTokens: 60000, MaxPackages: 6},
		Budget:      config.BudgetConfig{MaxNodes: 30, Deadline: 5 * time.Minute},
	}
}

type reviewFixture struct {
	db        *sqlite.Store
	dbPath    string
	gitlab    *reviewGitLab
	git       *fakeGitOps
	runner    *fakeAgentRunner
	service   *ReviewService
	engine    *dag.Engine
	executors *executorRegistry
	manager   *workspace.Manager
	publisher *Publisher
	profiles  map[string]config.ProfileConfig
	defaults  config.ProjectSettings
	bundle    prompts.Bundle
	head      string
}

func newReviewFixture(t *testing.T, head string) *reviewFixture {
	t.Helper()
	return newReviewFixtureWithProfile(t, head, func(*config.ProfileConfig) {})
}

// newReviewFixtureWithProfile lets a test adjust the default profile before the
// service is built, so the stored profile hash matches the adjusted profile.
func newReviewFixtureWithProfile(t *testing.T, head string, adjust func(*config.ProfileConfig)) *reviewFixture {
	t.Helper()
	db, dbPath := openTestStorePath(t)
	cipher := newTestCipher(t)
	seedProject(t, db, cipher, 42, "whsec", "{}", "default")
	api := newReviewGitLab(head)
	git := newFakeGitOps(head)
	runner := &fakeAgentRunner{}
	bundle, err := prompts.Load("")
	if err != nil {
		t.Fatalf("prompts.Load: %v", err)
	}
	profile := testReviewProfile()
	adjust(&profile)
	profiles := map[string]config.ProfileConfig{"default": profile}
	defaults := testDefaults()
	defaults.AllowRepoConfig = true
	manager := workspace.NewManager(t.TempDir(), &repo.Git{})
	executors := newExecutorRegistry()
	engine := dag.NewEngine(db, executors, executors, dag.Options{Clock: func() time.Time { return time.Now().UTC() }})
	publisher, err := NewPublisher(PublisherConfig{
		Store:          db,
		Workspace:      manager,
		GitLab:         api,
		Git:            git,
		Cipher:         cipher,
		Engine:         engine,
		ReviewDefaults: defaults,
		Profiles:       profiles,
		PromptsHash:    bundle.Hash,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("NewPublisher: %v", err)
	}
	service, err := NewReviewService(ReviewServiceConfig{
		Store:             db,
		GitLab:            api,
		Cipher:            cipher,
		Workspace:         manager,
		Git:               git,
		Engine:            engine,
		Executors:         executors,
		Profiles:          profiles,
		ReviewDefaults:    defaults,
		Prompts:           bundle,
		AgentRun:          runner.Run,
		Publisher:         publisher,
		AllowedProviders:  []string{"fake"},
		ProviderConfigs:   map[string]config.ProviderConfig{"fake": {Model: "fixture"}},
		ExecutionIdentity: "review-fixture-v1",
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:               time.Now,
		CancelPoll:        10 * time.Millisecond,
		CancelWait:        2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewReviewService: %v", err)
	}
	return &reviewFixture{
		db: db, dbPath: dbPath, gitlab: api, git: git, runner: runner, service: service,
		engine: engine, executors: executors, manager: manager,
		publisher: publisher, profiles: profiles, defaults: defaults,
		bundle: bundle, head: head,
	}
}

// seedReviewControl enqueues a generation-aware review job and returns the
// job payload accepted by the handler.
func (f *reviewFixture) seedReview(t *testing.T, _ string) *jobs.Job {
	t.Helper()
	result, err := f.db.EnqueueReviewLatest(context.Background(), store.ReviewCommand{
		ProjectID:   42,
		MRIID:       7,
		HeadSHA:     f.head,
		Payload:     json.RawMessage(`{"trigger":"mr_open","profile":"default","full":true}`),
		MaxAttempts: 3,
	})
	if err != nil {
		t.Fatalf("EnqueueReviewLatest: %v", err)
	}
	stored, err := f.db.GetJob(context.Background(), result.JobID)
	if err != nil {
		t.Fatalf("GetJob fixture review job: %v", err)
	}
	return stored
}

func (f *reviewFixture) seedCancel(t *testing.T, _ string) *jobs.Job {
	t.Helper()
	result, err := f.db.EnqueueReviewLatest(context.Background(), store.ReviewCommand{
		ProjectID:   42,
		MRIID:       7,
		Cancel:      true,
		Payload:     json.RawMessage(`{"trigger":"command"}`),
		MaxAttempts: 3,
	})
	if err != nil {
		t.Fatalf("EnqueueReviewLatest cancel: %v", err)
	}
	job, err := f.db.GetJob(context.Background(), result.JobID)
	if err != nil {
		t.Fatalf("GetJob fixture cancel job: %v", err)
	}
	return job
}

func mustJSONBody(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testDossier(t *testing.T, head string) *review.Dossier {
	t.Helper()
	dossier, err := review.BuildDossier(review.DossierInput{
		IgnorePolicy:              &review.IgnorePolicy{Version: review.IgnorePolicyVersion, Patterns: append([]string{}, testDefaults().Ignore...)},
		WorkspaceProvenance:       &review.WorkspaceProvenance{Version: review.WorkspaceProvenanceVersion, TargetSHA: strings.Repeat("2", 40)},
		RepositorySkillProvenance: &review.RepositorySkillProvenance{Version: review.RepositorySkillProvenanceVersion, Mode: "none"},
		Project:                   review.ProjectRef{ID: 42, Path: "group/repo"},
		MR: review.MRMeta{
			IID:          7,
			Title:        "Add feature",
			SourceBranch: "feature",
			TargetBranch: "main",
		},
		DiffVersion: gitlab.Version{
			ID:       1,
			BaseSHA:  strings.Repeat("1", 40),
			StartSHA: strings.Repeat("2", 40),
			HeadSHA:  head,
		},
		DiffSummary: review.DiffSummary{Files: 1, Additions: 1},
		Files: []review.FileChange{{
			Path:      "main.go",
			Status:    "modified",
			Diff:      "@@ -1,2 +1,3 @@\n a\n+bad := 1\n b\n",
			Additions: 1,
		}},
		GeneratedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("BuildDossier: %v", err)
	}
	return dossier
}

func testGraph(t *testing.T, dossier *review.Dossier) (dag.GraphSpec, string) {
	t.Helper()
	profile := review.Profile{Name: "default", Config: testReviewProfile()}
	spec, err := review.BuildGraph(profile, dossier, review.GraphConfig{AllowedProviders: []string{"fake"}})
	if err != nil {
		t.Fatalf("BuildGraph: %v", err)
	}
	return spec, "default"
}

// currentReviewHashes returns the configuration and prompt hashes a fresh run
// of the fixture job would record.
func currentReviewHashes(t *testing.T, f *reviewFixture) (string, string) {
	t.Helper()
	project, err := f.db.GetProject(context.Background(), 42)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	cfg := f.service.resolveConfig(project, review.RepoDocs{})
	return reviewConfigHash(cfg), f.bundle.Hash
}

func jobGeneration(t *testing.T, job *jobs.Job) int64 {
	t.Helper()
	var payload struct {
		Generation int64 `json:"generation"`
	}
	if err := json.Unmarshal(job.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return payload.Generation
}

func createPendingReview(t *testing.T, f *reviewFixture, jobID string, generation int64) string {
	t.Helper()
	return createPendingReviewIdentity(t, f, jobID, generation, testExecutionIdentity(t, f))
}

func createPendingReviewIdentity(t *testing.T, f *reviewFixture, jobID string, generation int64, executionIdentity string) string {
	t.Helper()
	project, err := f.db.GetProject(context.Background(), 42)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	configHash := reviewConfigHash(f.service.resolveConfig(project, review.RepoDocs{}))
	dossier := testDossier(t, f.head)
	dossier.Metadata = map[string]string{
		"config_hash": configHash, "prompt_hash": f.bundle.Hash,
		"profile_hash":       f.service.reviewProfileHash(review.Profile{Name: "default", Config: f.profiles["default"]}),
		"workspace_identity": "absent", "requested_profile": "default", "profile_explicit": "false",
		"execution_identity": executionIdentity,
	}
	raw, err := review.MarshalDossier(dossier)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := review.DossierHash(dossier)
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := testGraph(t, dossier)
	wfID, _, err := f.db.CreateReviewWorkflow(context.Background(), sqlite.ReviewWorkflowRequest{
		JobID:              jobID,
		Spec:               spec,
		Meta:               map[string]string{"trigger": "mr_open", "base_sha": dossier.DiffVersion.BaseSHA, "fingerprint": reviewFingerprint(hash, configHash, f.bundle.Hash), "config_hash": configHash, "prompt_hash": f.bundle.Hash, "profile": "default"},
		DossierVersion:     review.DossierSchemaVersion,
		DossierHash:        hash,
		DossierData:        raw,
		ExpectedGeneration: generation,
		ProjectID:          42,
		MRIID:              7,
		HeadSHA:            f.head,
	})
	if err != nil {
		t.Fatalf("CreateReviewWorkflow: %v", err)
	}
	return wfID
}

func testExecutionIdentity(t *testing.T, f *reviewFixture) string {
	t.Helper()
	unlock, err := f.service.workspace.Get(42).RLock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	project, err := f.db.GetProject(context.Background(), 42)
	if err != nil {
		t.Fatal(err)
	}
	execution, err := f.service.resolveReviewExecution(context.Background(), project, "", review.Profile{Name: "default", Config: f.profiles["default"]}, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := f.service.sealReviewExecution(42, execution.digest)
	if err != nil {
		t.Fatal(err)
	}
	return identity
}
