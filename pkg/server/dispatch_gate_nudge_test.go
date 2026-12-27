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

package server

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// gateNudgeSource counts its polls and offers no work.
type gateNudgeSource struct{ polls atomic.Int32 }

func (*gateNudgeSource) Name() string { return "gate-nudge-source" }

func (s *gateNudgeSource) Poll(context.Context, *orchestration.Project) ([]orchestration.TaskSourceSpec, error) {
	s.polls.Add(1)
	return nil, nil
}

// newGateNudgeServer builds a server whose poller and dispatcher sweep one
// project with one queued task, behind the given dispatch gate.
func newGateNudgeServer(t *testing.T, project *orchestration.Project, task *orchestration.Task,
	source orchestration.TaskSource, gate <-chan struct{},
) (*Server, *parkNudgeSpawner) {
	t.Helper()
	ctx := orchestration.ContextWithTenant(context.Background(), parkNudgeTenant)
	log := newGateTestLogger(t)
	logs := logger.NewAdapter(log)

	projects := orchestration.NewInMemoryProjectStore()
	if err := projects.Create(asAPIWriter(ctx), project); err != nil {
		t.Fatalf("create project: %v", err)
	}
	tasks := orchestration.NewInMemoryTaskStore()
	if err := tasks.CreateTask(ctx, task); err != nil {
		t.Fatalf("create task: %v", err)
	}
	leases, err := orchestration.NewProcessJobLeaseStore(time.Minute)
	if err != nil {
		t.Fatalf("leases: %v", err)
	}
	sources := orchestration.NewTaskSourceRegistry()
	if err := sources.Register("gate-nudge-kind", source); err != nil {
		t.Fatalf("register source: %v", err)
	}
	poller, err := orchestration.NewTaskSourcePoller(orchestration.TaskSourcePollerConfig{
		Sources: sources, Tenants: parkNudgeTenants{}, Projects: projects, Tasks: &parkNudgeCreator{},
		Queue: tasks, Leases: leases, LeaseTTL: time.Minute, Logger: logs,
	})
	if err != nil {
		t.Fatalf("poller: %v", err)
	}
	spawner := &parkNudgeSpawner{}
	dispatcher, err := orchestration.NewTaskDispatcher(orchestration.TaskDispatcherConfig{
		Tenants: parkNudgeTenants{}, Projects: projects, Tasks: tasks,
		Leases: leases, LeaseTTL: time.Minute, Spawner: spawner, Logger: logs,
	})
	if err != nil {
		t.Fatalf("dispatcher: %v", err)
	}
	return &Server{logger: log, taskSourcePoller: poller, taskDispatcher: dispatcher, dispatchGate: gate}, spawner
}

// started returns the IDs of the tasks the dispatcher has started so far.
func (s *parkNudgeSpawner) started() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.spawned)
}

// TestNudgeProject_DoesNotDispatchBeforeTheGateOpens: a webhook that arrives
// while resumed jobs are still taking their leases polls the project's
// sources and starts nothing.
func TestNudgeProject_DoesNotDispatchBeforeTheGateOpens(t *testing.T) {
	gate := make(chan struct{})
	source := &gateNudgeSource{}
	s, spawner := newGateNudgeServer(t,
		&orchestration.Project{ID: parkNudgeProject, TenantID: parkNudgeTenant, Name: "gated", Autonomous: true},
		&orchestration.Task{ID: "task-queued", TenantID: parkNudgeTenant, ProjectID: parkNudgeProject,
			Subject: "queued", Status: orchestration.TaskStatusPending, AutoSpawn: true},
		source, gate)

	if err := s.NudgeProject(context.Background(), parkNudgeTenant, parkNudgeProject); err != nil {
		t.Fatalf("nudge before the gate opened: %v", err)
	}
	if source.polls.Load() == 0 {
		t.Error("the nudge did not poll the project's source before the gate opened")
	}
	if got := spawner.started(); len(got) != 0 {
		t.Fatalf("started = %v before the gate opened, want nothing", got)
	}

	close(gate)
	if err := s.NudgeProject(context.Background(), parkNudgeTenant, parkNudgeProject); err != nil {
		t.Fatalf("nudge after the gate opened: %v", err)
	}
	if got := spawner.started(); !slices.Equal(got, []string{"task-queued"}) {
		t.Fatalf("started = %v after the gate opened, want only task-queued", got)
	}
}

// TestNudgeProject_AParkedProjectIsStillRefusedBeforeTheGateOpens: skipping
// the dispatch sweep must not hide the poller's refusal from the caller.
func TestNudgeProject_AParkedProjectIsStillRefusedBeforeTheGateOpens(t *testing.T) {
	gate := make(chan struct{})
	project := &orchestration.Project{ID: parkNudgeProject, TenantID: parkNudgeTenant, Name: "parked", Autonomous: true}
	project.Park("ops", time.Now())
	s, spawner := newGateNudgeServer(t, project,
		&orchestration.Task{ID: "task-started", TenantID: parkNudgeTenant, ProjectID: parkNudgeProject,
			Subject: "in flight", Status: orchestration.TaskStatusPending, AutoSpawn: true, Attempts: 1},
		parkNudgeSource{}, gate)

	err := s.NudgeProject(context.Background(), parkNudgeTenant, parkNudgeProject)
	if !errors.Is(err, orchestration.ErrProjectParked) {
		t.Fatalf("err = %v before the gate opened, want the park refusal", err)
	}
	if got := spawner.started(); len(got) != 0 {
		t.Fatalf("started = %v before the gate opened, want nothing", got)
	}

	close(gate)
	err = s.NudgeProject(context.Background(), parkNudgeTenant, parkNudgeProject)
	if !errors.Is(err, orchestration.ErrProjectParked) {
		t.Fatalf("err = %v after the gate opened, want the park refusal", err)
	}
	if got := spawner.started(); !slices.Equal(got, []string{"task-started"}) {
		t.Fatalf("started = %v after the gate opened, want only task-started", got)
	}
}
