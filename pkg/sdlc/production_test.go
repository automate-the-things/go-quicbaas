package sdlc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// productionCommit is the commit the fake forge reports for the merged pull
// request of these tests.
const productionCommit = "0d1f2e3c4b5a69788796a5b4c3d2e1f00f1e2d3c"

// productionLine is the line that authorizes productionCommit.
const productionLine = "authorize production " + productionCommit

// productionRun is a delivery under the production tier, driven by the real
// runner in the background while the test plays the forge.
type productionRun struct {
	*runnerRig
	cancel context.CancelFunc
	ended  chan error
}

// newProductionRig is a rig whose binding names the production tier and whose
// polls are a millisecond apart.
func newProductionRig(t *testing.T) *runnerRig {
	t.Helper()
	rig := newRunnerRig(t)
	rig.workflow = testJob(1).Workflow
	if err := rig.rebind(context.Background(), func(b *ProjectBinding) {
		b.Verification = []string{"true"}
		b.Autonomy = AutonomyProduction
	}); err != nil {
		t.Fatal(err)
	}
	return rig
}

// approved leaves the rig with an approved pull request, so a job started in
// completing merges it.
func (r *runnerRig) approved(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := r.hooks.Prepare(ctx, testJob(1)); err != nil {
		t.Fatal(err)
	}
	r.publishHead(t, ctx, testPublishedHead)
	if err := r.hooks.Reviewable(ctx, testJob(1)); err != nil {
		t.Fatal(err)
	}
	r.approveOpenPullRequests()
	r.forge.mu.Lock()
	defer r.forge.mu.Unlock()
	r.forge.prs[100].MergeSHA = productionCommit
}

// start runs job in the background.
func (r *runnerRig) start(t *testing.T, job *orchestration.JobRun) *productionRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	run := &productionRun{runnerRig: r, cancel: cancel, ended: make(chan error, 1)}
	go func() { run.ended <- r.runner.Run(ctx, job) }()
	t.Cleanup(cancel)
	return run
}

// waitingProduction is a run that has merged and is waiting.
func waitingProduction(t *testing.T) *productionRun {
	t.Helper()
	rig := newProductionRig(t)
	rig.approved(t)
	job := rig.job(t)
	job.StartState = orchestration.JobStateCompleting
	run := rig.start(t, job)
	run.stillWaiting(t)
	return run
}

// eventually polls cond, failing the test when the run ends first or nothing
// happens in time.
func (p *productionRun) eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		select {
		case err := <-p.ended:
			t.Fatalf("the run ended (err = %v) before %s", err, what)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// reads counts the reads and writes of issue threads so far.
func (p *productionRun) reads() int {
	p.forge.mu.Lock()
	defer p.forge.mu.Unlock()
	return len(p.forge.issueDiscussions)
}

// stillWaiting lets the step judge the thread as it stands now, more than
// once, and then requires that it has recorded no authorization and that the
// run has not ended.
func (p *productionRun) stillWaiting(t *testing.T) {
	t.Helper()
	p.eventually(t, "the request to be recorded", func() bool { return p.record(t) != nil })
	from := p.reads()
	p.eventually(t, "three more rounds", func() bool { return p.reads() >= from+3 })
	if record := p.record(t); record.Authorization != nil {
		t.Fatalf("authorization = %+v, want the step still waiting", record.Authorization)
	}
}

// finished waits for the run to end and requires that it completed.
func (p *productionRun) finished(t *testing.T) *ProductionRecord {
	t.Helper()
	select {
	case err := <-p.ended:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not end after the authorization")
	}
	return p.record(t)
}

// stop ends the process under the run.
func (p *productionRun) stop(t *testing.T) {
	t.Helper()
	p.cancel()
	select {
	case err := <-p.ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the wait outlived its context")
	}
}

// record is the delivery's production record, nil until it has one.
func (r *runnerRig) record(t *testing.T) *ProductionRecord {
	t.Helper()
	delivery, err := r.store.GetDelivery(context.Background(), testTenant, testTask)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return delivery.Production
}

// say puts a person's comment on the issue and returns its id.
func (r *runnerRig) say(author, body string) int64 {
	r.forge.mu.Lock()
	defer r.forge.mu.Unlock()
	id := r.forge.nextCommentID
	r.forge.nextCommentID++
	r.forge.comments[25] = append(r.forge.comments[25],
		ForgeComment{ID: id, Author: author, Body: body, Created: time.Now()})
	return id
}

// requests are the comments that asked for an authorization.
func (r *runnerRig) requests() []string {
	r.forge.mu.Lock()
	defer r.forge.mu.Unlock()
	var asked []string
	for _, comment := range r.forge.comments[25] {
		if strings.Contains(comment.Body, productionRequestMarker) {
			asked = append(asked, comment.Body)
		}
	}
	return asked
}

// TestRunner_ProductionStepWaitsForTheAuthorization drives a whole delivery:
// the change merges, the job waits with no worker, and it completes only once
// the repository's owner has authorized the merged commit.
func TestRunner_ProductionStepWaitsForTheAuthorization(t *testing.T) {
	rig := newProductionRig(t)
	rig.workerWrote()
	rig.verdictOnPublish("APPROVED", "lgtm")
	run := rig.start(t, rig.job(t))
	run.stillWaiting(t)

	commit := run.record(t).Commit
	pulls := rig.forge.pullRequests()
	if len(pulls) != 1 || !pulls[0].Merged || commit != pulls[0].MergeSHA || commit == "" {
		t.Fatalf("waiting on %q for %+v, want the merged commit", commit, pulls)
	}
	asked := rig.requests()
	if len(asked) != 1 || !strings.Contains(asked[0], "\nauthorize production "+commit+"\n") {
		t.Fatalf("requests = %q, want one with the authorizing line", asked)
	}
	if len(rig.snapshotsIn(JobStateProduction)) == 0 {
		t.Fatal("the job never said it was waiting for production")
	}
	if len(rig.auditDetails("sdlc:post_merge_step")) != 0 {
		t.Fatal("the step was audited as done while it waited")
	}

	id := rig.say(fixtureOwner, "Looks right in staging.\n\n  Authorize production "+commit+"\r\n")
	record := run.finished(t)
	if record.Authorization == nil || record.Authorization.CommentID != id ||
		record.Authorization.Ruler != fixtureOwner || record.Authorization.At.IsZero() || record.Commit != commit {
		t.Fatalf("record = %+v, want the owner's authorization", record)
	}
	if got := rig.auditDetails("sdlc:post_merge_step"); len(got) != 1 ||
		!strings.HasPrefix(got[0], "kind=production commit="+commit+" ruler="+fixtureOwner) {
		t.Fatalf("audit = %q", got)
	}
	if got := rig.requests(); len(got) != 1 {
		t.Fatalf("asked %d times, want once", len(got))
	}
}

// TestRunner_ProductionStepIgnoresAnUnauthorizedLogin: the right words from a
// login the policy does not name are only a comment.
func TestRunner_ProductionStepIgnoresAnUnauthorizedLogin(t *testing.T) {
	run := waitingProduction(t)
	run.say("stranger", productionLine)
	// The factory's own login, quoting its own request.
	run.say(fixtureOwner, productionRequestComment(100, productionCommit))
	run.stillWaiting(t)

	id := run.say(fixtureOwner, productionLine)
	if record := run.finished(t); record.Authorization.CommentID != id {
		t.Fatalf("authorized by comment %d, want %d", record.Authorization.CommentID, id)
	}
}

// TestRunner_ProductionStepIgnoresAnAuthorizationOfAnotherCommit: a ruler's
// comment counts for the commit it names in full, on a line of its own.
func TestRunner_ProductionStepIgnoresAnAuthorizationOfAnotherCommit(t *testing.T) {
	run := waitingProduction(t)
	for _, body := range []string{
		"authorize production " + strings.Repeat("a", 40),
		"authorize production " + productionCommit[:12],
		"authorize production",
		"authorize production " + productionCommit + "0",
		"> " + productionLine,
		"do not " + productionLine,
		productionLine + " after the freeze",
	} {
		run.say(fixtureOwner, body)
	}
	run.stillWaiting(t)
	run.stop(t)
	if record := run.record(t); record.Authorization != nil {
		t.Fatalf("authorization = %+v, want none", record.Authorization)
	}
}

// TestRunner_ProductionStepIgnoresAnAuthorizationFromBeforeTheMerge: a
// fast-forward lands a commit whose name was known, so an early comment can
// name it. It was not an answer to a change that had landed.
func TestRunner_ProductionStepIgnoresAnAuthorizationFromBeforeTheMerge(t *testing.T) {
	rig := newProductionRig(t)
	rig.approved(t)
	rig.say(fixtureOwner, productionLine)
	job := rig.job(t)
	job.StartState = orchestration.JobStateCompleting
	run := rig.start(t, job)
	run.stillWaiting(t)
	run.say(fixtureOwner, productionLine)
	run.finished(t)
}

// TestRunner_ProductionStepKeepsWaitingWhenTheCommentsCannotBeRead: a failed
// read is not an answer, and the wait outlasts it.
func TestRunner_ProductionStepKeepsWaitingWhenTheCommentsCannotBeRead(t *testing.T) {
	run := waitingProduction(t)
	run.forge.mu.Lock()
	run.forge.listCommentsErr = errors.New("forge down")
	run.forge.mu.Unlock()
	run.say(fixtureOwner, productionLine)
	run.stillWaiting(t)
	if got := run.auditDetails(auditProductionWait); len(got) != 1 || !strings.Contains(got[0], "forge down") {
		t.Fatalf("audit = %q, want the fault reported once", got)
	}

	run.forge.mu.Lock()
	run.forge.listCommentsErr = nil
	run.forge.mu.Unlock()
	if record := run.finished(t); record.Authorization == nil {
		t.Fatal("completed with no authorization recorded")
	}
}

// TestRunner_ProductionStepWaitsUntilTheRequestIsPosted: nothing can answer a
// request nobody was sent.
func TestRunner_ProductionStepWaitsUntilTheRequestIsPosted(t *testing.T) {
	rig := newProductionRig(t)
	rig.approved(t)
	// The merge closes the issue itself, so the first post is the request.
	rig.forge.mu.Lock()
	rig.forge.issues[25].State = "closed"
	rig.forge.postFailures = 2
	rig.forge.mu.Unlock()
	job := rig.job(t)
	job.StartState = orchestration.JobStateCompleting
	run := rig.start(t, job)
	run.stillWaiting(t)
	if got := run.requests(); len(got) != 1 {
		t.Fatalf("asked %d times, want once", len(got))
	}
	run.say(fixtureOwner, productionLine)
	run.finished(t)
}

// TestRunner_ProductionStepSurvivesARestart: the daemon stops during the wait
// and the resumed job waits for the same answer, without a worker and without
// asking again. An authorization given while it was down counts.
func TestRunner_ProductionStepSurvivesARestart(t *testing.T) {
	run := waitingProduction(t)
	run.stop(t)
	before := run.record(t)

	resumed := run.start(t, run.resumedJob(t, run.interruptedStatus(JobStateProduction)))
	resumed.stillWaiting(t)
	if after := resumed.record(t); *after != *before {
		t.Fatalf("record = %+v after the restart, want %+v", after, before)
	}
	resumed.stop(t)

	resumed.say(fixtureOwner, productionLine)
	last := run.start(t, run.resumedJob(t, run.interruptedStatus(JobStateProduction)))
	if record := last.finished(t); record.Authorization == nil {
		t.Fatal("completed with no authorization recorded")
	}
	if got := run.requests(); len(got) != 1 {
		t.Fatalf("asked %d times, want once", len(got))
	}
	if got := run.agents.sessionCount(); got != 0 {
		t.Fatalf("the wait held %d worker session(s), want none", got)
	}
	if len(run.forge.merges) != 1 {
		t.Fatalf("merges = %d, want one", len(run.forge.merges))
	}
}

// TestRunner_ProductionStepEndsWithTheTask: a cancelled task has nothing left
// to authorize.
func TestRunner_ProductionStepEndsWithTheTask(t *testing.T) {
	run := waitingProduction(t)
	task := testTaskRecord(25)
	task.Status = orchestration.TaskStatusCancelled
	run.tasks.replace(task)
	select {
	case err := <-run.ended:
		if !errors.Is(err, ErrAttemptWithdrawn) {
			t.Fatalf("err = %v, want ErrAttemptWithdrawn", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the wait outlived its task")
	}
	if record := run.record(t); record.Authorization != nil {
		t.Fatalf("authorization = %+v, want none", record.Authorization)
	}
}

// TestRunner_ProductionStepEndsWhenTheTierIsWithdrawn: the binding is what
// asks for the wait. Without the tier the job ends, and it records no
// authorization that nobody gave.
func TestRunner_ProductionStepEndsWhenTheTierIsWithdrawn(t *testing.T) {
	run := waitingProduction(t)
	if err := run.rebind(context.Background(), func(b *ProjectBinding) { b.Autonomy = AutonomyMerge }); err != nil {
		t.Fatal(err)
	}
	if record := run.finished(t); record.Authorization != nil {
		t.Fatalf("authorization = %+v, want none", record.Authorization)
	}
}

// TestRunner_ProductionStepReadsTheRulerPolicy: the node's rulers and the
// binding's own authorize beside the owner, and a policy that names nobody
// else leaves the default ruler out.
func TestRunner_ProductionStepReadsTheRulerPolicy(t *testing.T) {
	record := &ProductionRecord{Commit: productionCommit, RequestCommentID: 7}
	binding := testBinding()
	binding.Rulers = []string{"release-manager"}
	policy := RulerPolicy{Default: []string{"node-ruler"}, Tenants: map[string][]string{"quiet": {}}}
	for _, tc := range []struct {
		author, tenant string
		want           bool
	}{
		{fixtureOwner, testTenant, true},
		{"Release-Manager", testTenant, true},
		{"node-ruler", testTenant, true},
		{"node-ruler", "quiet", false},
		{DefaultRulers[0], testTenant, false},
		{"stranger", testTenant, false},
		{"", testTenant, false},
	} {
		got := record.authorizationIn([]ForgeComment{{ID: 8, Author: tc.author, Body: productionLine, Created: time.Now()}},
			rulerSet(binding, policy.For(tc.tenant)))
		if (got != nil) != tc.want {
			t.Errorf("author %q in tenant %q: authorization = %+v, want %v", tc.author, tc.tenant, got, tc.want)
		}
	}

	rig := newRunnerRig(t)
	_, err := NewRunner(RunnerConfig{
		Hooks: rig.hooks, Tokens: rig.tokens, Signing: rig.signing, Guard: testRepoGuard(t),
		SocketsRoot: testSocketsRoot(t), Rulers: RulerPolicy{Tenants: map[string][]string{" ": {"x"}}},
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Errorf("NewRunner with a malformed ruler policy: %v, want ErrInvalidInput", err)
	}
}

// TestLabelReconciler_LandedLiveTaskKeepsItsMergedLabel: during the production
// wait the task is in progress and its issue says merged. The sweep must not
// read that as a lost hand-over. An earlier attempt's merge is no excuse for
// the attempt that is running now.
func TestLabelReconciler_LandedLiveTaskKeepsItsMergedLabel(t *testing.T) {
	for _, tc := range []struct {
		attempt int
		verdict LabelReconcileVerdict
		label   string
	}{
		{1, LabelReconcileConsistent, "factory:merged"},
		{2, LabelReconcileRestored, "factory:in-progress"},
	} {
		task := testTaskRecord(reconcileIssue)
		task.Attempts = tc.attempt
		rig := newReconcileRig(t, []string{"factory:merged"}, task)
		if err := rig.store.PutDelivery(context.Background(), testTenant, &Delivery{
			TaskID: testTask, ProjectID: testProject, Attempt: 1, Branch: "issue/25", Base: "main", Target: "main",
			RequiresPullRequest: true, HeadSHA: "head-1",
			PullRequest: DeliveryPullRequest{Number: 100, URL: "http://forge.test/acme/api/pulls/100", State: PullRequestMerged},
		}); err != nil {
			t.Fatal(err)
		}
		if finding := only(t, rig.sweep(t)); finding.Verdict != tc.verdict {
			t.Errorf("attempt %d: verdict = %q (%s), want %q", tc.attempt, finding.Verdict, finding.Evidence, tc.verdict)
		}
		if got := rig.forge.issueLabels(reconcileIssue); !hasAll(got, []string{tc.label}) {
			t.Errorf("attempt %d: labels = %v, want %s", tc.attempt, got, tc.label)
		}
	}
}
