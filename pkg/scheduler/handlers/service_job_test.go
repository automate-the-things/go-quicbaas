// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/handlers"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	schedulerstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

const (
	unitTenant = "acme"
	unitNode   = "node-a"
)

// runScheduled deploys the job edit makes on a real plane whose scheduler
// jobs run on a real engine, and answers the engine's record of the first
// run and how many instances were launched.
func runScheduled(t *testing.T, exit int, edit func(*serviceplane.JobManifest)) (exec *scheduler.JobExecution, status scheduler.JobStatus, launched int) {
	t.Helper()
	ctx := context.Background()
	placer := placement.New(placementtest.New())
	_, err := placer.RegisterNode(ctx, unitTenant, &placement.NodeFacts{NodeID: unitNode, Capacity: map[string]int64{
		serviceplane.PlacementResourceCPU: 8000, serviceplane.PlacementResourceMemory: 8 << 30,
	}}, time.Hour)
	require.NoError(t, err)

	rt := serviceplanetest.NewRuntime(t)
	rt.Launcher.Exits(func(*serviceplane.Service, int) serviceplane.ExitStatus {
		return serviceplane.ExitStatus{Exited: true, Code: exit}
	})
	plane := rt.JobPlane(t, placer, unitNode)

	cfg := scheduler.DefaultConfig()
	cfg.TickInterval = 10 * time.Millisecond
	engine := scheduler.New(cfg, schedulerstorage.NewStorage(kvstore.NewMemory()))
	h := handlers.NewServiceJobHandler(plane)
	require.NoError(t, engine.RegisterHandler(h.Name(), h.Handler()))
	require.NoError(t, engine.Start(ctx))
	t.Cleanup(func() { _ = engine.Stop(ctx) })

	filed := make(chan uint64, 1)
	rt.Scheduler.OnSchedule = func(job *scheduler.Job) error {
		sj := *job
		if err := engine.ScheduleJob(ctx, &sj); err != nil {
			return err
		}
		filed <- sj.ID
		return nil
	}
	m := serviceplanetest.JobManifest(unitTenant, "batch")
	if edit != nil {
		edit(m)
	}
	_, err = plane.DeployJob(ctx, unitTenant, rt.SignJob(t, m))
	require.NoError(t, err)
	id := <-filed

	require.Eventually(t, func() bool {
		_ = plane.ReconcileJobs(ctx)
		job, err := engine.GetJobWithTenant(ctx, id, unitTenant)
		if err != nil || (job.Status != scheduler.JobStatusCompleted && job.Status != scheduler.JobStatusFailed) {
			return false
		}
		history, err := engine.GetJobHistory(ctx, id, unitTenant, 10)
		if err != nil || len(history) == 0 || history[0].EndedAt.IsZero() {
			return false
		}
		require.Len(t, history, 1, "the engine retries no run: the job's backoff limit does")
		exec, status = history[0], job.Status
		return true
	}, 30*time.Second, 5*time.Millisecond, "the scheduler job never concluded")
	return exec, status, len(rt.Launcher.Launched())
}

func TestServiceJobHandler_RecordsUnitResult(t *testing.T) {
	exec, status, launched := runScheduled(t, 0, func(j *serviceplane.JobManifest) {
		n := 3
		j.Completions = &n
	})
	assert.Equal(t, scheduler.JobStatusCompleted, status)
	assert.Equal(t, scheduler.JobStatusCompleted, exec.Status)
	assert.Equal(t, unitTenant, exec.TenantID)
	assert.Contains(t, exec.Output, "3 instances succeeded, 0 failed")
	assert.Equal(t, 3, launched)

	var run serviceplane.JobRun
	require.NoError(t, json.Unmarshal(exec.Result, &run))
	assert.EqualValues(t, "succeeded", run.Phase)
	assert.Equal(t, 3, run.Succeeded)
	require.Len(t, run.Instances, 3)
	for _, in := range run.Instances {
		require.NotNil(t, in.ExitCode)
		assert.Zero(t, *in.ExitCode)
		assert.Equal(t, unitNode, in.Node)
	}
}

func TestServiceJobHandler_FailedUnitFailsRun(t *testing.T) {
	exec, status, launched := runScheduled(t, 7, func(j *serviceplane.JobManifest) {
		limit := 1
		j.BackoffLimit = &limit
	})
	assert.Equal(t, scheduler.JobStatusFailed, status)
	assert.Equal(t, scheduler.JobStatusFailed, exec.Status)
	assert.Contains(t, exec.Error, "0 instances succeeded, 2 failed (exit codes [7 7])")
	assert.Contains(t, exec.Error, "backoff limit")
	assert.Equal(t, 2, launched, "the unit is tried once and retried to its backoff limit, not by the engine")
}

// stubRunner answers a canned run and records what it was asked for.
type stubRunner struct {
	run   *serviceplane.JobRun
	err   error
	calls []string
}

func (s *stubRunner) RunJob(_ context.Context, tenant, name string) (*serviceplane.JobRun, error) {
	s.calls = append(s.calls, tenant+"/"+name)
	return s.run, s.err
}

func tenantJob(payload string) *scheduler.Job {
	return &scheduler.Job{
		OwnerType: scheduler.OwnerTypeTenant, OwnerID: unitTenant, TargetTenantID: unitTenant,
		Handler: handlers.ServiceJobHandlerName, Payload: []byte(payload),
	}
}

func TestServiceJobHandler_RefusesSystemJob(t *testing.T) {
	job := tenantJob(`{"job":"batch"}`)
	job.OwnerType, job.OwnerID = scheduler.OwnerTypeSystem, ""
	runner := &stubRunner{run: &serviceplane.JobRun{Phase: "succeeded"}}

	res, err := handlers.NewServiceJobHandler(runner).Handle(context.Background(), job)
	var refused *handlers.ServiceJobError
	require.ErrorAs(t, err, &refused)
	assert.Nil(t, res)
	assert.Empty(t, runner.calls, "a system job names no tenant to run in")
}

func TestServiceJobHandler_RefusesPayloadNamingNoJob(t *testing.T) {
	for _, payload := range []string{"", "not json", `{}`, `{"job":""}`} {
		runner := &stubRunner{run: &serviceplane.JobRun{Phase: "succeeded"}}
		_, err := handlers.NewServiceJobHandler(runner).Handle(context.Background(), tenantJob(payload))
		var refused *handlers.ServiceJobError
		require.ErrorAs(t, err, &refused, "payload %q", payload)
		assert.Empty(t, runner.calls, "payload %q", payload)
	}
}

// Only a run recorded as succeeded succeeds, whatever the runner answers.
func TestServiceJobHandler_RunThatDidNotSucceedFails(t *testing.T) {
	cause := errors.New("no node")
	for name, runner := range map[string]*stubRunner{
		"no run":         {},
		"still running":  {run: &serviceplane.JobRun{Phase: "running"}},
		"error, no run":  {err: cause},
		"error with run": {run: &serviceplane.JobRun{Phase: "succeeded"}, err: cause},
	} {
		res, err := handlers.NewServiceJobHandler(runner).Handle(context.Background(), tenantJob(`{"job":"batch"}`))
		var failed *handlers.ServiceJobError
		require.ErrorAs(t, err, &failed, name)
		assert.Nil(t, res, name)
		assert.Equal(t, []string{"acme/batch"}, runner.calls, name)
		if runner.err != nil {
			assert.ErrorIs(t, err, cause, name)
		}
	}
}
