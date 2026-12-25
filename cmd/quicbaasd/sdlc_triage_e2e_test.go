//go:build integration

package main

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	e2eTriageBackendName = "e2e-triage"
	e2eTriageAgent       = "e2e-triage"
	// e2eNeedsInfoLabel is the forge label the rig maps the needs-info key to.
	e2eNeedsInfoLabel = "factory:needs-info"
	// e2eTriageSweepInterval is how often the node's triage backstop visits
	// the bound project. The backstop is how these tests start a pass: the
	// fake forge has no webhook headers for a delivery to be read by, and the
	// tests add no server hook to reach the scheduler.
	e2eTriageSweepInterval = 250 * time.Millisecond
)

// e2eTriageBackend is the triage agent's scripted backend. It answers each
// triage turn with the reply scripted for the issue the prompt judges, found
// by that issue's title, and writes nothing to the checkout: triage reads.
type e2eTriageBackend struct {
	*e2eAgentBackend
	// replies maps an issue title to the reply the agent gives for it. It is
	// fixed before the node can prompt, so it is read without the lock.
	replies map[string]string
	// judged lists the titles the agent was asked about, in prompt order.
	judged []string
}

// e2eTriageUnscripted is the reply to a prompt for an issue the test scripted
// nothing for: it carries no marker, so it is never a verdict.
const e2eTriageUnscripted = "no reply was scripted for this issue"

func (b *e2eTriageBackend) Prompt(_ context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	// The prompt lists every open issue, so a bare title search is ambiguous;
	// the issue under judgement is the one under its own "### " heading.
	reply, title := e2eTriageUnscripted, ""
	for t, r := range b.replies {
		if strings.Contains(req.Prompt, "\n### "+t+"\n") {
			reply, title = r, t
			break
		}
	}
	b.mu.Lock()
	b.prompts = append(b.prompts, req.Prompt)
	b.judged = append(b.judged, title)
	b.mu.Unlock()
	return &orchestration.PromptResponse{SessionID: req.SessionID, Content: []orchestration.ContentBlock{{Type: "text", Text: reply}}}, nil
}

func (b *e2eTriageBackend) ListModels(context.Context) ([]string, error) {
	return []string{loopE2EModel}, nil
}

// judgedTitles is the titles the agent was prompted about, in order.
func (b *e2eTriageBackend) judgedTitles() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.judged...)
}

// triageRig is a factory whose binding names a scripted triage agent.
type triageRig struct {
	*factoryRig
	triage *e2eTriageBackend
}

// startTriageFactory starts a factory node whose triage backstop runs every
// e2eTriageSweepInterval, registers the project as startSeededFactory does,
// and re-binds it (Bind replaces) with a triage Agent on a scripted backend
// and a needs-info label.
//
// IT DOES NOT USE startSeededFactory, and it seeds NO issue. That helper
// starts the node with the 15-minute default backstop, so no pass would run
// in a test's time; and an issue on the forge before the re-bind could be
// judged by the backstop on the binding registerFactoryProject writes, whose
// triage falls back to the worker. The test puts its issues on the forge
// after this returns, when every pass is the scripted agent's.
func startTriageFactory(t *testing.T, replies map[string]string) *triageRig {
	t.Helper()
	registerLoopForge(t)
	repo := bareFactoryRepo(t)
	loopForge.reset(repo)
	dataDir := t.TempDir()
	srv := startFactoryNodeWith(t, dataDir, true, time.Hour, 1, func(cfg *config.Config) {
		cfg.SDLC.TriageSweepInterval = e2eTriageSweepInterval
	})
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	backend := newE2EBackend()
	projectID := registerFactoryProject(t, srv, backend, repo)

	ctx := tenantctx.WithTenant(context.Background(), loopE2ETenant)
	orchCtx := orchestration.ContextWithTenant(ctx, loopE2ETenant)
	agents := srv.Service().Agent()
	triage := &e2eTriageBackend{
		e2eAgentBackend: &e2eAgentBackend{sessions: map[string]string{}, runtime: backend.runtime, idPrefix: "e2e-triage"},
		replies:         replies,
	}
	require.NoError(t, agents.RegisterBackend(orchCtx, &orchestration.RegisterBackendRequest{Name: e2eTriageBackendName, Backend: triage}))
	triageRef := defineFactoryTriager(t, orchCtx, agents)

	bound, err := srv.SDLCService().Binding(ctx, loopE2ETenant, projectID)
	require.NoError(t, err, "reading the binding back")
	rebound := *bound
	rebound.Triage = triageRef
	labels := make(map[string]string, len(bound.Forge.Labels)+1)
	for key, name := range bound.Forge.Labels {
		labels[key] = name
	}
	labels[sdlc.LabelNeedsInfo] = e2eNeedsInfoLabel
	rebound.Forge.Labels = labels
	_, err = srv.SDLCService().Bind(ctx, loopE2ETenant, &rebound, service.BindOptions{})
	require.NoError(t, err, "re-binding the project with a triage agent")

	return &triageRig{
		factoryRig: &factoryRig{srv: srv, backend: backend, runtime: backend.runtime, projectID: projectID, dataDir: dataDir, repo: repo},
		triage:     triage,
	}
}

// defineFactoryTriager defines the triage Agent on the scripted backend.
func defineFactoryTriager(t *testing.T, ctx context.Context, agents orchestration.AgentService) orchestration.AgentRef {
	t.Helper()
	accessor, ok := agents.(orchestration.AgentDirectoryAccessor)
	require.True(t, ok, "the agent service does not expose its agent catalog")
	directory := accessor.AgentDirectory()
	require.NotNil(t, directory, "the agent catalog is not wired")
	ref := orchestration.AgentRefTo(e2eTriageAgent)
	if _, err := directory.GetAgent(ctx, loopE2ETenant, e2eTriageAgent); err == nil {
		return ref
	}
	_, err := directory.CreateAgent(ctx, loopE2ETenant, &orchestration.Agent{
		ID: e2eTriageAgent, Name: "Factory e2e triager",
		Roles:   []orchestration.AgentRole{orchestration.AgentRoleTriage},
		Backend: e2eTriageBackendName, Model: loopE2EModel,
	})
	require.NoError(t, err, "defining the triage Agent")
	return ref
}

// putUnlabelledIssue opens an issue with no label at all. putIssue cannot:
// it labels an issue given no label with the trigger label.
func putUnlabelledIssue(number int, title string) {
	loopForge.mu.Lock()
	defer loopForge.mu.Unlock()
	loopForge.issues[number] = &sdlc.ForgeIssue{Number: number, Title: title, Body: e2eIssueBody, State: "open",
		URL: "http://forge.e2e/issues/" + strconv.Itoa(number)}
}

// awaitTriageJob waits for a triage job to reach want, and returns it.
func awaitTriageJob(t *testing.T, rig *triageRig, want orchestration.JobState) *orchestration.JobStatus {
	t.Helper()
	var found *orchestration.JobStatus
	require.Eventually(t, func() bool {
		jobs, err := rig.srv.Service().Agent().ListJobs(factoryCtx(), loopE2ETenant, nil)
		if err != nil {
			return false
		}
		for _, job := range jobs {
			if job.Runner == sdlc.TriageRunnerName && job.State == want {
				found = job
				return true
			}
		}
		return false
	}, 90*time.Second, 50*time.Millisecond, "no %s job reached %s", sdlc.TriageRunnerName, want)
	return found
}

// requireNoFailedTriageJob fails the test if any triage job failed.
func requireNoFailedTriageJob(t *testing.T, rig *triageRig) {
	t.Helper()
	jobs, err := rig.srv.Service().Agent().ListJobs(factoryCtx(), loopE2ETenant, nil)
	require.NoError(t, err)
	for _, job := range jobs {
		if job.Runner == sdlc.TriageRunnerName {
			require.NotEqual(t, orchestration.JobStateFailed, job.State, "a triage job failed: %s", job.Description)
		}
	}
}

func TestSDLCTriage_VerdictsLandAsLabelAndComment(t *testing.T) {
	const (
		readyTitle  = "Make the widget report its size"
		askingTitle = "The gadget misbehaves sometimes"
		question    = "Which gadget version shows the fault, and what input triggers it?"
	)
	rig := startTriageFactory(t, map[string]string{
		readyTitle: "The objective is scoped and verifiable against the widget's tests.\n\n" +
			sdlc.TriageDeclarationMarker + " " + "ready",
		askingTitle: "The issue names no version and no reproduction.\n\n" +
			sdlc.TriageQuestionMarker + " " + question + "\n" +
			sdlc.TriageDeclarationMarker + " " + "needs-info",
	})
	putUnlabelledIssue(81, readyTitle)
	putUnlabelledIssue(82, askingTitle)

	// The task source lists only issues that carry the trigger label, so #81 in
	// review shows the ready verdict put that label on. The loop takes the label
	// off when it adopts the issue, so a poll can miss it. No review is scripted
	// in this test, so #81 stays in review.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ready, asking := loopForge.issueLabels(81), loopForge.issueLabels(82)
		assert.True(c, hasLabel(ready, "factory:in-review"), "the ready issue did not reach review: #81 %v", ready)
		assert.True(c, hasLabel(asking, e2eNeedsInfoLabel), "the needs-info verdict did not land: #82 %v", asking)
	}, 90*time.Second, 50*time.Millisecond, "the verdicts did not land")
	prs := loopForge.pullRequests()
	require.Len(t, prs, 1, "expected exactly one pull request, for the ready issue")
	require.True(t, strings.HasPrefix(prs[0].HeadRef, "issue/81-"), "the pull request's branch %q is not the ready issue's", prs[0].HeadRef)
	awaitTriageJob(t, rig, orchestration.JobStateCompleted)
	requireNoFailedTriageJob(t, rig)

	require.NotContains(t, loopForge.issueLabels(81), e2eNeedsInfoLabel, "the ready issue was asked for information")
	require.NotContains(t, loopForge.issueLabels(82), "task:ready", "the issue that lacks facts was admitted to delivery")

	asked := false
	for _, comment := range loopForge.commentsOn(82) {
		if strings.Contains(comment.Body, question) {
			asked = true
		}
	}
	require.True(t, asked, "no comment on #82 carries the triage question: %v", loopForge.commentsOn(82))

	judged := rig.triage.judgedTitles()
	require.Contains(t, judged, readyTitle, "the triage agent never judged #81")
	require.Contains(t, judged, askingTitle, "the triage agent never judged #82")
	require.Positive(t, rig.triage.spawnCount(), "triage did not run on the binding's triage agent")
}

// judgedCount is how many times the triage agent was prompted about title.
func (b *e2eTriageBackend) judgedCount(title string) int {
	n := 0
	for _, judged := range b.judgedTitles() {
		if judged == title {
			n++
		}
	}
	return n
}

func TestSDLCTriage_AReadyIssueIsDeliveredAndAnUndeclaredReplyIsNot(t *testing.T) {
	const (
		readyTitle      = "Fix the widget"
		undeclaredTitle = "The gadget could be nicer"
	)
	rig := startTriageFactory(t, map[string]string{
		readyTitle: "The objective is scoped and verifiable against the widget's tests.\n\n" +
			sdlc.TriageDeclarationMarker + " " + "ready",
		// No marker at all: the reply reads as a verdict to a person, and
		// is none to the runner.
		undeclaredTitle: "I looked at the gadget and this seems fine to start on.",
	})
	loopForge.setVerdictOnOpen("APPROVED")
	putUnlabelledIssue(91, readyTitle)
	putUnlabelledIssue(92, undeclaredTitle)

	job := awaitJob(t, rig.srv, orchestration.JobStateCompleted)
	delivery, err := rig.srv.SDLCService().Delivery(factoryCtx(), loopE2ETenant, taskOfJob(t, rig.srv, job))
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(delivery.Branch, "issue/91-"), "the delivered branch %q is not the ready issue's", delivery.Branch)
	prs := loopForge.pullRequests()
	require.Len(t, prs, 1, "expected exactly one pull request, for the ready issue")
	require.True(t, prs[0].Merged, "the ready issue's pull request was not merged")

	// The undeclared issue is judged again on every pass; two judgements
	// show a pass after the first left it as it was.
	require.Eventually(t, func() bool { return rig.triage.judgedCount(undeclaredTitle) >= 2 },
		90*time.Second, 50*time.Millisecond, "the undeclared issue was not judged again")
	requireNoFailedTriageJob(t, rig)

	require.Empty(t, loopForge.issueLabels(92), "an undeclared reply labelled the issue")
	require.Empty(t, loopForge.commentsOn(92), "an undeclared reply was written to the issue")
	require.Len(t, loopForge.pullRequests(), 1, "an undeclared reply opened a pull request")
	require.Equal(t, 1, rig.backend.spawnCount(), "a worker was spawned for an issue no verdict admitted")
}
