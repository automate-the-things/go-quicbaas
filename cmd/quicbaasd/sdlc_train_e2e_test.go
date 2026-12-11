//go:build integration

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	xkmsssh "github.com/jeremyhahn/go-xkms/sdk/go/client/ssh"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The merge train through the daemon on the fake forge: the loop rig's
// tenant, signing key, scripted worker and container runtime, bound to a
// project of its own on a forge that trains (trainForge) with a counting
// reviewer seat, so approved cars board one queue/<n> train instead of
// merging one at a time.
const (
	trainE2EForge             = "train-e2e-forge"
	trainE2EProject           = "sdlc-train-e2e"
	trainE2EReviewBackendName = "e2e-train-seat"
	trainE2EReviewAgent       = "e2e-train-seat"
	// trainE2EReviewModel is in the OpenAI family, independent of the
	// Anthropic worker; CheckAgents refuses an Anthropic reviewer.
	trainE2EReviewModel     = "gpt-5"
	trainE2EReviewerLogin   = "codex"
	trainE2EReviewerToken   = "train-e2e-reviewer-token"
	trainE2EEjectedLabel    = "factory:ejected"
	trainE2EWorkContent     = "done by the e2e train worker\n"
	trainE2EDeadline        = 3 * time.Minute
	trainE2EPoll            = 100 * time.Millisecond
	trainE2ECarFilePrefix   = "car-"
	trainE2ECarFileSuffix   = ".md"
	trainE2EIssueFirstCar   = 81
	trainE2EIssueSecondCar  = 82
	trainE2EIssueTitleFirst = "Train car A"
)

var (
	registerTrainForgeOnce sync.Once
	// trainForgeNow is the forge the registered factory hands the node; each
	// test installs its own before the node starts.
	trainForgeNow atomic.Pointer[trainForge]

	trainE2EIssueLine = regexp.MustCompile(`Issue: #(\d+)`)
)

// trainForge is the loop's fake forge with what a merge train needs of a
// real one: branches that report their SHA and can be created at one, a
// merge that moves the base in the bare repository, a CI verdict on queue
// heads, and the reviewer's commit status reported as a check run.
type trainForge struct {
	*e2eForge

	tmu sync.Mutex
	// published is what SetCommitStatus recorded: sha -> context -> status.
	published map[string]map[string]sdlc.CheckStatus
	// breaker is a path; a queue head whose tree holds it fails "ci".
	breaker string
	// mergeSHA is the commit each merged pull request left its base at.
	mergeSHA map[int]string
	// prLabels is what AddPullRequestLabels put on each pull request; the
	// embedded forge keeps labels for issues only.
	prLabels map[int][]string

	// gmu guards the approval gate approveTogether sets (see ListReviews).
	gmu sync.Mutex
	// held are the pull requests approved together whose approval is not
	// shown until every one of them has asked for its reviews; asked are
	// those that have; together is closed when the last one asks.
	held, asked map[int]bool
	together    chan struct{}
	// queuing are the cars the gate released and the queue does not yet
	// hold; inQueue reports whether it holds them all (the rig reads the
	// node's store). See awaitQueued.
	queuing []int
	inQueue func(numbers []int) bool
}

func newTrainForge(repo string) *trainForge {
	f := &trainForge{e2eForge: newE2EForge(), published: map[string]map[string]sdlc.CheckStatus{}, mergeSHA: map[int]string{}, prLabels: map[int][]string{}}
	f.reset(repo)
	f.mu.Lock()
	// A red queue head is read for its log: the failure is genuine, so the
	// train bisects rather than re-running the check.
	f.checkLogs = true
	f.mu.Unlock()
	return f
}

// AddPullRequestLabels records the labels the train puts on a pull request,
// which the embedded forge would only keep on an issue of the same number.
func (f *trainForge) AddPullRequestLabels(ctx context.Context, repo sdlc.RepoRef, number int, labels []string) error {
	if err := f.e2eForge.AddPullRequestLabels(ctx, repo, number, labels); err != nil {
		return err
	}
	f.tmu.Lock()
	defer f.tmu.Unlock()
	f.prLabels[number] = append(f.prLabels[number], labels...)
	return nil
}

// pullRequestLabels returns the labels put on pull request number.
func (f *trainForge) pullRequestLabels(number int) []string {
	f.tmu.Lock()
	defer f.tmu.Unlock()
	return append([]string(nil), f.prLabels[number]...)
}

func registerTrainForge(t *testing.T, f *trainForge) {
	t.Helper()
	trainForgeNow.Store(f)
	registerTrainForgeOnce.Do(func() {
		sdlc.RegisterForgeFactory(trainE2EForge, func(sdlc.ForgeConfig, sdlc.ForgeCredentials, sdlc.ForgeTransport) (sdlc.ForgeBackend, error) {
			f := trainForgeNow.Load()
			f.awaitQueued()
			return f, nil
		})
	})
}

// Capabilities adds review submission to the loop forge's: the counting
// seat reviews the queue pull request and posts its verdict.
func (f *trainForge) Capabilities() sdlc.ForgeCapabilities {
	caps := f.e2eForge.Capabilities()
	caps.SubmitReviews = true
	return caps
}

// git runs git against the bare repository the forge fronts.
func (f *trainForge) git(args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", f.repoDir}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}

// GetBranch reports the branch's real head, and not found for a branch the
// repository does not hold.
func (f *trainForge) GetBranch(_ context.Context, repo sdlc.RepoRef, name string) (*sdlc.ForgeBranch, error) {
	sha := f.headOf(name)
	if sha == "" {
		return nil, &sdlc.NotFoundError{Entity: "branch", ID: repo.String() + "@" + name}
	}
	return &sdlc.ForgeBranch{Name: name, SHA: sha}, nil
}

// CreateBranch points a new branch at sha in the bare repository.
func (f *trainForge) CreateBranch(_ context.Context, _ sdlc.RepoRef, name, sha string) (*sdlc.ForgeBranch, error) {
	commit, err := f.git("rev-parse", "--verify", "--quiet", sha+"^{commit}")
	if err != nil || commit == "" {
		return &sdlc.ForgeBranch{Name: name}, nil
	}
	if _, err := f.git("update-ref", "refs/heads/"+name, commit); err != nil {
		return nil, err
	}
	return &sdlc.ForgeBranch{Name: name, SHA: commit}, nil
}

// MergePullRequest merges as the loop forge does, then moves the base to
// the merged head: a train is built on the base it lands on, so the merge
// fast-forwards it.
func (f *trainForge) MergePullRequest(ctx context.Context, repo sdlc.RepoRef, number int, spec sdlc.MergeSpec, expectedHead string) error {
	if err := f.e2eForge.MergePullRequest(ctx, repo, number, spec, expectedHead); err != nil {
		return err
	}
	f.mu.Lock()
	base, head := f.prs[number].BaseRef, f.prs[number].HeadSHA
	f.mu.Unlock()
	if base == "" {
		base = "main"
	}
	if _, err := f.git("merge-base", "--is-ancestor", "refs/heads/"+base, head); err != nil {
		return &sdlc.HeadMovedError{Subject: strconv.Itoa(number) + " into " + base, Reviewed: expectedHead, Current: f.headOf(base)}
	}
	if _, err := f.git("update-ref", "refs/heads/"+base, head); err != nil {
		return err
	}
	f.tmu.Lock()
	f.mergeSHA[number] = head
	f.tmu.Unlock()
	return nil
}

// GetPullRequest is the loop forge's, with the merge commit of a merged one.
func (f *trainForge) GetPullRequest(ctx context.Context, repo sdlc.RepoRef, number int) (*sdlc.ForgePullRequest, error) {
	pr, err := f.e2eForge.GetPullRequest(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	f.tmu.Lock()
	pr.MergeSHA = f.mergeSHA[number]
	f.tmu.Unlock()
	return pr, nil
}

// SetCommitStatus records the status as the loop forge does and keeps it,
// so ListCheckRuns reports it as the run a forge would show.
func (f *trainForge) SetCommitStatus(ctx context.Context, repo sdlc.RepoRef, sha string, status sdlc.CommitStatus) error {
	if err := f.e2eForge.SetCommitStatus(ctx, repo, sha, status); err != nil {
		return err
	}
	f.tmu.Lock()
	defer f.tmu.Unlock()
	if f.published[sha] == nil {
		f.published[sha] = map[string]sdlc.CheckStatus{}
	}
	f.published[sha][status.Context] = status.Status
	return nil
}

// ListCheckRuns is the loop forge's "ci" run, with a verdict on queue heads
// (red when the head's tree holds the breaker, green otherwise), plus the
// reviewer's status: a run for every published status, and a success under
// the review context on a head the forge recorded an approval of.
func (f *trainForge) ListCheckRuns(ctx context.Context, repo sdlc.RepoRef, sha string) ([]sdlc.ForgeCheckRun, error) {
	if f.isTrainHead(sha) {
		red := f.breaks(sha)
		f.mu.Lock()
		if _, known := f.red[sha]; !known && !f.green[sha] {
			if red {
				f.red[sha] = e2eLogGenuine
			} else {
				f.green[sha] = true
			}
		}
		f.mu.Unlock()
	}
	runs, err := f.e2eForge.ListCheckRuns(ctx, repo, sha)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	f.tmu.Lock()
	for name, status := range f.published[sha] {
		runs = append(runs, trainE2ERun(name, sha, status, now))
	}
	_, reviewed := f.published[sha][sdlc.DefaultReviewStatusContext]
	f.tmu.Unlock()
	if !reviewed && f.approvedAt(sha) {
		runs = append(runs, trainE2ERun(sdlc.DefaultReviewStatusContext, sha, sdlc.CheckSuccess, now))
	}
	return runs, nil
}

func trainE2ERun(name, sha string, status sdlc.CheckStatus, now time.Time) sdlc.ForgeCheckRun {
	run := sdlc.ForgeCheckRun{ID: "review-" + name, Name: name, HeadSHA: sha, Started: now.Add(-time.Minute)}
	switch status {
	case sdlc.CheckSuccess, sdlc.CheckFailure:
		run.Status, run.Conclusion, run.Completed = "completed", status.String(), now.Add(-time.Second)
	default:
		run.Status = "in_progress"
	}
	return run
}

// approvedAt reports whether some pull request is approved at sha.
func (f *trainForge) approvedAt(sha string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, head := range f.approved {
		if head == sha {
			return true
		}
	}
	return false
}

// isTrainHead reports whether a queue/ branch points at sha.
func (f *trainForge) isTrainHead(sha string) bool {
	if sha == "" {
		return false
	}
	refs, err := f.git("for-each-ref", "--points-at", sha, "--format=%(refname)", "refs/heads/"+sdlc.TrainBranchPrefix)
	return err == nil && refs != ""
}

// breaks reports whether sha's tree holds the breaker path.
func (f *trainForge) breaks(sha string) bool {
	f.tmu.Lock()
	breaker := f.breaker
	f.tmu.Unlock()
	if breaker == "" {
		return false
	}
	_, err := f.git("cat-file", "-e", sha+":"+breaker)
	return err == nil
}

func (f *trainForge) setBreaker(path string) {
	f.tmu.Lock()
	defer f.tmu.Unlock()
	f.breaker = path
}

// approveTogether approves pull requests as one reviewer pass would, and
// shows each approval only once every one of them has asked for its
// reviews.
//
// WITHOUT THE GATE THE CARS RACE THE TRAIN. Each car's job reads its reviews
// on its own timer (the 30s review poll), and the first car to see its
// approval queues and wakes the train, which forms at once from whatever is
// queued. A car whose read came just before the approval saw nothing and
// slept a whole poll, so the train left with one car and the second rode a
// train of its own: two queue pull requests, alone or in the full set.
func (f *trainForge) approveTogether(numbers ...int) {
	f.gmu.Lock()
	defer f.gmu.Unlock()
	f.together = make(chan struct{})
	f.held, f.asked = map[int]bool{}, map[int]bool{}
	for _, number := range numbers {
		f.held[number] = true
		f.approve(number)
	}
}

// ListReviews is the loop forge's, held at approveTogether's gate: a car
// approved with others waits here until the last of them asks, and then all
// read their approvals at once.
func (f *trainForge) ListReviews(ctx context.Context, repo sdlc.RepoRef, number int) ([]sdlc.ForgeReview, error) {
	if gate := f.gateFor(number); gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.e2eForge.ListReviews(ctx, repo, number)
}

// gateFor records that number asked for its reviews and returns the gate it
// waits on, or nil when it need not wait.
func (f *trainForge) gateFor(number int) chan struct{} {
	f.gmu.Lock()
	defer f.gmu.Unlock()
	if f.together == nil || !f.held[number] {
		return nil
	}
	f.asked[number] = true
	if len(f.asked) < len(f.held) {
		return f.together
	}
	close(f.together)
	f.queuing = f.queuing[:0]
	for held := range f.held {
		f.queuing = append(f.queuing, held)
	}
	f.together, f.held, f.asked = nil, nil, nil
	return nil
}

// trainE2EQueueWait bounds awaitQueued: a forge handed out after it only
// lets a train form with fewer cars, never stalls the daemon.
const trainE2EQueueWait = 10 * time.Second

// awaitQueued holds a forge being handed out until the queue holds every
// car the gate released.
//
// THE GATE ALONE STILL RACES THE TRAIN. The cars leave the gate together,
// but the first to queue wakes the train, and a train forms in tens of
// milliseconds: the other car, a few store writes behind, rode a train of
// its own in a full run. The train resolves its forge as it forms, before
// it picks its cars, so it is held here until both are queued. Only the
// train is held: a car's job asks for a forge between the gate and its queue
// entry too, and holding it held the very entry the train waits on.
func (f *trainForge) awaitQueued() {
	if !trainResolving() {
		return
	}
	deadline := time.Now().Add(trainE2EQueueWait)
	for {
		f.gmu.Lock()
		queuing, inQueue := append([]int(nil), f.queuing...), f.inQueue
		f.gmu.Unlock()
		if len(queuing) == 0 || inQueue == nil || inQueue(queuing) || time.Now().After(deadline) {
			f.gmu.Lock()
			f.queuing = nil
			f.gmu.Unlock()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// trainSolveFrame is the train runner's frame that resolves its forge as a
// train forms.
const trainSolveFrame = "/pkg/sdlc.(*trainRun).resolve"

// trainResolving reports whether the train runner is the one asking for a
// forge: the factory is handed no caller, so the stack names it.
func trainResolving() bool {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, trainSolveFrame) {
			return true
		}
		if !more {
			return false
		}
	}
}

// trainPullRequests lists the queue/ pull requests the forge was asked to open.
func (f *trainForge) trainPullRequests() []*sdlc.ForgePullRequest {
	var out []*sdlc.ForgePullRequest
	for _, pr := range f.pullRequests() {
		if sdlc.IsTrainBranch(pr.HeadRef) {
			out = append(out, pr)
		}
	}
	return out
}

// carPullRequests lists the pull requests that are not trains.
func (f *trainForge) carPullRequests() []*sdlc.ForgePullRequest {
	var out []*sdlc.ForgePullRequest
	for _, pr := range f.pullRequests() {
		if !sdlc.IsTrainBranch(pr.HeadRef) {
			out = append(out, pr)
		}
	}
	return out
}

// onMain reports whether main's tree in the bare repository holds path.
func (f *trainForge) onMain(path string) bool {
	_, err := f.git("cat-file", "-e", "refs/heads/main:"+path)
	return err == nil
}

// trainWorkerBackend is the scripted worker with content two cars can both
// carry: WORK.md is the same on every car, so two cars merge without a
// conflict, and each car adds a file named after its issue.
type trainWorkerBackend struct {
	*e2eAgentBackend
}

func (b *trainWorkerBackend) Prompt(ctx context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	resp, err := b.e2eAgentBackend.Prompt(ctx, req)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	workDir := b.sessions[req.SessionID]
	b.mu.Unlock()
	if err := os.WriteFile(filepath.Join(workDir, "WORK.md"), []byte(trainE2EWorkContent), 0o600); err != nil {
		return nil, err
	}
	if match := trainE2EIssueLine.FindStringSubmatch(req.Prompt); match != nil {
		issue, _ := strconv.Atoi(match[1])
		if err := os.WriteFile(filepath.Join(workDir, trainCarFile(issue)), []byte("car "+match[1]+"\n"), 0o600); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// trainCarFile is the file the scripted worker adds for issue.
func trainCarFile(issue int) string {
	return trainE2ECarFilePrefix + strconv.Itoa(issue) + trainE2ECarFileSuffix
}

// trainSeatBackend is the counting reviewer seat's scripted backend: it
// writes nothing and answers with one findings line and an approve verdict.
type trainSeatBackend struct {
	*e2eAgentBackend
}

func (b *trainSeatBackend) Prompt(_ context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	b.mu.Lock()
	b.prompts = append(b.prompts, req.Prompt)
	b.mu.Unlock()
	text := "the change is the scripted car content; nothing to fix\n" + sdlc.ReviewVerdictMarker + " " + sdlc.ReviewCodeApprove
	return &orchestration.PromptResponse{SessionID: req.SessionID, Content: []orchestration.ContentBlock{{Type: "text", Text: text}}}, nil
}

func (b *trainSeatBackend) ListModels(context.Context) ([]string, error) {
	return []string{trainE2EReviewModel}, nil
}

// trainRig is one node bound to the training forge.
type trainRig struct {
	srv       *server.Server
	backend   *e2eAgentBackend
	forge     *trainForge
	projectID string
	repo      string
}

// startTrainFactory seeds the training forge with issues, starts the node
// and binds the train project.
func startTrainFactory(t *testing.T, issues map[int]string) *trainRig {
	t.Helper()
	repo := bareFactoryRepo(t)
	forge := newTrainForge(repo)
	for number, title := range issues {
		forge.putIssue(number, title)
	}
	registerTrainForge(t, forge)
	srv := startFactoryNode(t, t.TempDir(), true, time.Hour, 1)
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	backend := newE2EBackend()
	projectID := registerTrainProject(t, srv, backend, repo)
	forge.gmu.Lock()
	forge.inQueue = func(numbers []int) bool {
		entries, err := srv.SDLCService().Store().ListTrainEntries(factoryCtx(), loopE2ETenant, projectID)
		if err != nil {
			return false
		}
		held := map[int]bool{}
		for _, entry := range entries {
			held[entry.PullRequest] = true
		}
		for _, number := range numbers {
			if !held[number] {
				return false
			}
		}
		return true
	}
	forge.gmu.Unlock()
	return &trainRig{srv: srv, backend: backend, forge: forge, projectID: projectID, repo: repo}
}

// registerTrainProject is registerFactoryProject for the train project: the
// same tenant, signing key, worker and runtime, on the training forge, with
// a counting reviewer seat and the merge train on.
func registerTrainProject(t *testing.T, srv *server.Server, backend *e2eAgentBackend, repo string) string {
	t.Helper()
	ctx := tenantctx.WithTenant(context.Background(), loopE2ETenant)
	orchCtx := orchestration.ContextWithTenant(ctx, loopE2ETenant)
	ensureFactoryTenant(t, srv)
	secrets := srv.Service().Secrets()
	require.NotNil(t, secrets)
	for ref, value := range map[string]string{e2eWebhookRef: e2eSecretValue, e2eTokenRef: "a-forge-api-token", trainE2EReviewerToken: "a-reviewer-token"} {
		_, err := secrets.StoreSecret(ctx, &service.StoreSecretRequest{SecretID: ref, Data: []byte(value)})
		require.NoError(t, err)
	}

	sshClient := srv.Service().SSHClient()
	require.NotNil(t, sshClient, "the node has no SSH key store to mint the signing key in")
	if _, err := sshClient.Keys().Get(ctx, xkmsssh.GetKeyRequest{Scope: loopE2EKeyScope, Owner: loopE2EKeyOwner, Name: loopE2EKeyName}); err != nil {
		_, err := sshClient.Keys().Generate(ctx, xkmsssh.GenerateRequest{
			Scope: loopE2EKeyScope, Owner: loopE2EKeyOwner, Name: loopE2EKeyName, Algorithm: "ed25519", Comment: "sdlc train e2e",
		})
		require.NoError(t, err, "minting the signing key")
	}

	agents := srv.Service().Agent()
	require.NotNil(t, agents)
	worker := &trainWorkerBackend{backend}
	require.NoError(t, agents.RegisterBackend(orchCtx, &orchestration.RegisterBackendRequest{Name: loopE2EBackend, Backend: worker}))
	workerRef := defineFactoryWorker(t, orchCtx, agents)
	// The seat shares the worker backend's container runtime: the agent
	// service holds one runtime, and both backends' containers resolve in it.
	seat := &trainSeatBackend{&e2eAgentBackend{sessions: map[string]string{}, runtime: backend.runtime, idPrefix: "e2e-seat"}}
	require.NoError(t, agents.RegisterBackend(orchCtx, &orchestration.RegisterBackendRequest{Name: trainE2EReviewBackendName, Backend: seat}))
	reviewAgent := defineTrainSeat(t, orchCtx, agents)
	runtimeSetter, ok := agents.(interface {
		SetContainerRuntime(orchestration.ContainerRuntime)
	})
	require.True(t, ok, "the agent service does not accept a container runtime")
	runtimeSetter.SetContainerRuntime(backend.runtime)

	projects := srv.Service().Project()
	require.NotNil(t, projects)
	created, err := projects.CreateProject(ctx, &service.CreateProjectRequest{
		TenantID: loopE2ETenant, Name: trainE2EProject,
		WorkspacePath: factoryProjectWorkspace(t),
		GitRepoURL:    factoryRepoURL(t, repo), GitDefaultBranch: "main",
		GitAuthorName: "agent-" + trainE2EProject, GitAuthorEmail: "agent-" + trainE2EProject + "@example.com",
		GitSigningEnabled: true, GitSigningKeyName: loopE2EKeyName, GitSigningKeyScope: loopE2EKeyScope, GitSigningKeyOwner: loopE2EKeyOwner,
	})
	require.NoError(t, err, "creating the train project")

	_, err = srv.SDLCService().Bind(ctx, loopE2ETenant, &sdlc.ProjectBinding{
		ProjectID: created.Project.ID,
		Forge: sdlc.ForgeConfig{
			Type: trainE2EForge, BaseURL: "http://forge.e2e", Owner: e2eOwner, Repo: e2eRepo,
			TriggerLabel: "task:ready",
			Labels: map[string]string{
				sdlc.LabelInProgress: "factory:in-progress", sdlc.LabelInReview: "factory:in-review",
				sdlc.LabelMerged: "factory:merged", sdlc.LabelEscalated: "factory:escalated",
				sdlc.LabelTrainEjected: trainE2EEjectedLabel,
			},
			WebhookSecretRef: e2eWebhookRef, TokenSecretRef: e2eTokenRef,
		},
		Strategy:     sdlc.GitHubFlowName,
		Worker:       workerRef,
		Verification: []string{"test -f WORK.md"},
		Review: sdlc.ReviewPolicy{RequiredApprovals: 1, RequireIndependentReviewer: true, RequireGreenChecks: true,
			Reviewers: map[string]string{trainE2EReviewerLogin: sdlc.ModelFamilyOpenAI}},
		MaxReviewRounds: 3,
		MergeTrain:      sdlc.MergeTrainPolicy{MaxSize: 4},
		Reviewer: sdlc.ReviewerConfig{
			Agent: reviewAgent, Login: trainE2EReviewerLogin, TokenSecretRef: trainE2EReviewerToken,
		},
	}, service.BindOptions{})
	require.NoError(t, err, "binding the train project")
	binding, err := srv.SDLCService().Binding(ctx, loopE2ETenant, created.Project.ID)
	require.NoError(t, err, "reading the binding back")
	require.True(t, binding.TrainEnabled(), "the binding merges cars one at a time: %s", binding.TrainOffReason())
	return created.Project.ID
}

// defineTrainSeat defines the review-role Agent the seat names.
func defineTrainSeat(t *testing.T, ctx context.Context, agents orchestration.AgentService) string {
	t.Helper()
	accessor, ok := agents.(orchestration.AgentDirectoryAccessor)
	require.True(t, ok, "the agent service does not expose its agent catalog")
	directory := accessor.AgentDirectory()
	require.NotNil(t, directory, "the agent catalog is not wired")
	if _, err := directory.GetAgent(ctx, loopE2ETenant, trainE2EReviewAgent); err == nil {
		return trainE2EReviewAgent
	}
	_, err := directory.CreateAgent(ctx, loopE2ETenant, &orchestration.Agent{
		ID: trainE2EReviewAgent, Name: "Train e2e reviewer",
		Roles:   []orchestration.AgentRole{orchestration.AgentRoleReview},
		Backend: trainE2EReviewBackendName, Model: trainE2EReviewModel,
	})
	require.NoError(t, err, "defining the reviewer Agent")
	return trainE2EReviewAgent
}

// awaitCars waits until n car pull requests are open with a head, and
// approves each at its own head in one pass.
func (r *trainRig) awaitCars(t *testing.T, n int) []*sdlc.ForgePullRequest {
	t.Helper()
	var cars []*sdlc.ForgePullRequest
	require.Eventually(t, func() bool {
		cars = r.forge.carPullRequests()
		if len(cars) < n {
			return false
		}
		for _, car := range cars {
			if car.HeadSHA == "" {
				return false
			}
		}
		return true
	}, trainE2EDeadline, trainE2EPoll, "the daemon never opened %d car pull requests", n)
	require.Len(t, cars, n, "one pull request per car")
	numbers := make([]int, 0, len(cars))
	for _, car := range cars {
		numbers = append(numbers, car.Number)
	}
	r.forge.approveTogether(numbers...)
	return cars
}

// awaitSettled waits until every car's train entry is landed or ejected (or
// gone, with its pull request closed), and returns the entries.
func (r *trainRig) awaitSettled(t *testing.T, cars []*sdlc.ForgePullRequest) map[int]*sdlc.TrainEntry {
	t.Helper()
	settled := map[int]*sdlc.TrainEntry{}
	numbers := make([]int, 0, len(cars))
	for _, car := range cars {
		numbers = append(numbers, car.Number)
	}
	var lastErr error
	var entries []*sdlc.TrainEntry
	deadline := time.Now().Add(trainE2EDeadline)
	for time.Now().Before(deadline) {
		var err error
		entries, err = r.srv.SDLCService().Store().ListTrainEntries(factoryCtx(), loopE2ETenant, r.projectID)
		if err == nil {
			var done bool
			done, err = settleTrainCars(settled, numbers, entries, func(pr int) (bool, error) {
				got, err := r.forge.GetPullRequest(context.Background(), sdlc.RepoRef{}, pr)
				return err == nil && got.State == "closed", err
			})
			if err == nil && done {
				return settled
			}
		}
		if err != nil {
			lastErr = err
		}
		time.Sleep(trainE2EPoll)
	}
	for _, entry := range entries {
		t.Logf("TRAIN ENTRY #%d state=%s train=%d ejection=%+v", entry.PullRequest, entry.State, entry.TrainPullRequest, entry.Ejection)
	}
	for _, pr := range r.forge.pullRequests() {
		t.Logf("PULL REQUEST #%d %s head=%s state=%s merged=%v labels=%v", pr.Number, pr.HeadRef, pr.HeadSHA, pr.State, pr.Merged, r.forge.issueLabels(pr.Number))
	}
	r.forge.mu.Lock()
	t.Logf("STATUSES %v APPROVED %v", r.forge.statuses, r.forge.approved)
	r.forge.mu.Unlock()
	t.Fatalf("the cars never settled within %s (last error: %v)", trainE2EDeadline, lastErr)
	return nil
}

// awaitClosed waits until the car's own delivery closes its landed pull
// request: the train lands it, and its job closes it on its next pass.
func (r *trainRig) awaitClosed(t *testing.T, number int) {
	t.Helper()
	require.Eventually(t, func() bool {
		got, err := r.forge.GetPullRequest(context.Background(), sdlc.RepoRef{}, number)
		return err == nil && got.State == "closed"
	}, trainE2EDeadline, trainE2EPoll, "car #%d is closed once it lands", number)
}

// TestSDLCTrain_TwoApprovedCarsLandThroughOneQueuePullRequest: two triggered
// issues are delivered by two workers and approved at their own heads; one
// queue/<n> pull request carries both, the counting seat approves it, and
// it lands, putting both cars on main.
func TestSDLCTrain_TwoApprovedCarsLandThroughOneQueuePullRequest(t *testing.T) {
	rig := startTrainFactory(t, map[int]string{trainE2EIssueFirstCar: trainE2EIssueTitleFirst, trainE2EIssueSecondCar: "Train car B"})
	cars := rig.awaitCars(t, 2)
	settled := rig.awaitSettled(t, cars)

	trains := rig.forge.trainPullRequests()
	require.Len(t, trains, 1, "one queue/<n> pull request carries both cars")
	require.True(t, trains[0].Merged, "the queue pull request is merged")
	for _, car := range cars {
		entry := settled[car.Number]
		require.Equal(t, sdlc.TrainEntryLanded, entry.State, "car #%d lands", car.Number)
		if entry.TrainPullRequest != 0 {
			require.Equal(t, trains[0].Number, entry.TrainPullRequest, "car #%d rode the one train", car.Number)
		}
		rig.awaitClosed(t, car.Number)
	}
	require.True(t, rig.forge.onMain("WORK.md"), "main holds WORK.md")
	for _, issue := range []int{trainE2EIssueFirstCar, trainE2EIssueSecondCar} {
		require.True(t, rig.forge.onMain(trainCarFile(issue)), "main holds issue #%d's car", issue)
	}
	require.Equal(t, 2, rig.backend.workerSpawnCount(), "one worker per car; the train builder is not counted")
}

// TestSDLCTrain_ACarThatBreaksTheTrainIsEjectedAndTheRestLand: of two
// approved cars, car B's change fails "ci" on every queue head that holds
// it, with a genuine failure log. The train bisects, ejects car B with the
// binding's ejected label, and car A lands alone.
func TestSDLCTrain_ACarThatBreaksTheTrainIsEjectedAndTheRestLand(t *testing.T) {
	rig := startTrainFactory(t, map[int]string{trainE2EIssueFirstCar: trainE2EIssueTitleFirst, trainE2EIssueSecondCar: "Train car B"})
	rig.forge.setBreaker(trainCarFile(trainE2EIssueSecondCar))
	cars := rig.awaitCars(t, 2)
	carA, carB := cars[0], cars[1]
	if strings.HasPrefix(carA.HeadRef, "issue/"+strconv.Itoa(trainE2EIssueSecondCar)+"-") {
		carA, carB = carB, carA
	}
	require.True(t, strings.HasPrefix(carB.HeadRef, "issue/"+strconv.Itoa(trainE2EIssueSecondCar)+"-"), "car B is issue #%d's: %s", trainE2EIssueSecondCar, carB.HeadRef)
	settled := rig.awaitSettled(t, cars)

	ejected := settled[carB.Number]
	require.Equal(t, sdlc.TrainEntryEjected, ejected.State, "the car that breaks the train is ejected")
	require.NotNil(t, ejected.Ejection)
	require.Equal(t, sdlc.TrainEjectChecksFailed, ejected.Ejection.Reason)
	require.Contains(t, ejected.Ejection.Detail+ejected.Ejection.Findings, "ci", "the ejection names the failed check")
	require.Contains(t, rig.forge.pullRequestLabels(carB.Number), trainE2EEjectedLabel, "car B carries the binding's ejected label")

	require.Equal(t, sdlc.TrainEntryLanded, settled[carA.Number].State, "car A lands")
	rig.awaitClosed(t, carA.Number)
	require.True(t, rig.forge.onMain(trainCarFile(trainE2EIssueFirstCar)), "main holds car A's change")
	require.False(t, rig.forge.onMain(trainCarFile(trainE2EIssueSecondCar)), "main does not hold car B's change")
}
