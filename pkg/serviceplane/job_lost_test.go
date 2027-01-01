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

package serviceplane_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// unreadablePlacer fails its first GetPlacement, and its first Release.
type unreadablePlacer struct {
	serviceplane.Placer
	reads, releases atomic.Int32
}

func (p *unreadablePlacer) GetPlacement(ctx context.Context, tenant, id string) (*placement.Placement, error) {
	if p.reads.Add(1) == 1 {
		return nil, errors.New("store unavailable")
	}
	return p.Placer.GetPlacement(ctx, tenant, id)
}

func (p *unreadablePlacer) Release(ctx context.Context, tenant, id string) error {
	if p.releases.Add(1) == 1 {
		return errors.New("store unavailable")
	}
	return p.Placer.Release(ctx, tenant, id)
}

// waitFor polls cond until it holds or ten seconds pass.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// TestRunJob_NodeLost loses the node an instance runs on: the instance
// fails saying so, its retry is placed on another node under either restart
// policy, and the lost node halts what it still runs when it returns,
// without changing the run.
func TestRunJob_NodeLost(t *testing.T) {
	for _, policy := range []serviceplane.RestartPolicy{serviceplane.RestartOnFailure, serviceplane.RestartNever} {
		t.Run(string(policy), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			g := newJobRig(t, jobNode)
			planes := g.rt.JobPlanes(t, &unreadablePlacer{Placer: g.placer}, jobNode, "node-b")
			lost, other := planes[0], planes[1]
			g.plane = other
			job := g.deploy(t, "moved", func(j *serviceplane.JobManifest) {
				j.BackoffLimit, j.RestartPolicy = ptr(1), policy
			})
			// The instance on the lost node never exits by itself.
			g.rt.Launcher.Exits(func(svc *serviceplane.Service, _ int) serviceplane.ExitStatus {
				return serviceplane.ExitStatus{Exited: svc.Node == "node-b"}
			})

			type outcome struct {
				run *serviceplane.JobRun
				err error
			}
			ended := make(chan outcome, 1)
			go func() {
				run, err := other.RunJob(ctx, jobTenant, "moved")
				ended <- outcome{run, err}
			}()
			waitFor(t, "the first node to launch the instance", func() bool {
				if err := lost.ReconcileJobs(ctx); err != nil {
					t.Fatal(err)
				}
				return g.rt.Launcher.Active() == 1
			})

			if _, err := g.placer.RegisterNode(ctx, jobTenant, &placement.NodeFacts{NodeID: "node-b", Capacity: map[string]int64{
				serviceplane.PlacementResourceCPU: 8000, serviceplane.PlacementResourceMemory: 8 << 30,
			}}, time.Hour); err != nil {
				t.Fatal(err)
			}
			if err := g.placer.DeregisterNode(ctx, jobTenant, jobNode); err != nil {
				t.Fatal(err)
			}
			var got outcome
			waitFor(t, "the run to end on the other node", func() bool {
				if err := other.ReconcileJobs(ctx); err != nil {
					t.Fatal(err)
				}
				select {
				case got = <-ended:
					return true
				default:
					return false
				}
			})

			if got.err != nil {
				t.Fatalf("RunJob: %v", got.err)
			}
			run := got.run
			if run.Phase != "succeeded" || run.Succeeded != 1 || run.Failed != 1 || len(run.Instances) != 2 {
				t.Fatalf("run = %+v, want succeeded with the lost instance failed and its retry succeeded", run)
			}
			first, retry := run.Instances[0], run.Instances[1]
			if first.Node != jobNode || first.Phase != "failed" || first.Reason != "the instance's node was lost" || !first.Lost {
				t.Fatalf("lost instance = %+v, want it failed on %s for the lost node", first, jobNode)
			}
			if retry.Node != "node-b" || retry.Attempt != 1 {
				t.Fatalf("retry = %+v, want attempt 1 on node-b", retry)
			}
			if ps := g.placements(t, job.Manifest.FullName()); len(ps) != 0 {
				t.Fatalf("%d placements outlive the run", len(ps))
			}

			if n := g.rt.Launcher.Active(); n != 1 {
				t.Fatalf("%d instances run before the lost node returns, want its one", n)
			}
			if err := lost.ReconcileJobs(ctx); err != nil {
				t.Fatalf("the returning node's ReconcileJobs: %v", err)
			}
			if n := g.rt.Launcher.Active(); n != 0 {
				t.Fatalf("the returning node still runs %d instances", n)
			}
			if n := len(g.rt.Launcher.Launched()); n != 2 {
				t.Fatalf("%d launches, want 2: a returning node launches nothing again", n)
			}
		})
	}
}

// TestRunJob_NodeLostBeyondTheLimit counts a lost node's instance against
// the backoff limit: with none left, the run fails.
func TestRunJob_NodeLostBeyondTheLimit(t *testing.T) {
	g := newJobRig(t, jobNode, "node-b")
	g.deploy(t, "once", func(j *serviceplane.JobManifest) { j.BackoffLimit = ptr(0) })
	g.rt.Launcher.Exits(func(*serviceplane.Service, int) serviceplane.ExitStatus { return serviceplane.ExitStatus{} })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan error, 1)
	var run *serviceplane.JobRun
	go func() {
		var err error
		run, err = g.plane.RunJob(ctx, jobTenant, "once")
		ended <- err
	}()
	var held []*placement.Placement
	waitFor(t, "the instance to be placed", func() bool {
		held = g.placements(t, "")
		return len(held) == 1
	})
	if err := g.placer.DeregisterNode(ctx, jobTenant, held[0].NodeID); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; !errors.Is(err, serviceplane.ErrRunFailed) {
		t.Fatalf("RunJob = %v, want ErrRunFailed", err)
	}
	if run.Failed != 1 || len(run.Instances) != 1 || run.Instances[0].Reason != "the instance's node was lost" {
		t.Fatalf("run = %+v, want its one instance failed for the lost node", run)
	}
	if run.Instances[0].Lost {
		t.Fatal("an instance never launched is marked for its node to halt")
	}
}

// TestReconcileJobs_LostNodeReturnsAfterUndeploy returns a lost node once
// its run failed and the job is undeployed: a halt that fails is reported
// and tried again at the next tick, and one that succeeds is the last.
func TestReconcileJobs_LostNodeReturnsAfterUndeploy(t *testing.T) {
	g := newJobRig(t, jobNode)
	g.deploy(t, "left", func(j *serviceplane.JobManifest) { j.BackoffLimit = ptr(0) })
	g.rt.Launcher.Exits(func(*serviceplane.Service, int) serviceplane.ExitStatus { return serviceplane.ExitStatus{} })
	ctx := context.Background()
	done := g.startRun("left")
	waitFor(t, "the node to launch the instance", func() bool {
		if err := g.plane.ReconcileJobs(ctx); err != nil {
			t.Fatal(err)
		}
		return g.rt.Launcher.Active() == 1
	})
	if err := g.placer.DeregisterNode(ctx, jobTenant, jobNode); err != nil {
		t.Fatal(err)
	}
	waitRunFailed(t, done)
	if err := g.plane.UndeployJob(ctx, jobTenant, "left"); err != nil {
		t.Fatalf("UndeployJob: %v", err)
	}

	refused := errors.New("the engine is unavailable")
	g.rt.Launcher.FailHalt(refused)
	if err := g.plane.ReconcileJobs(ctx); !errors.Is(err, refused) {
		t.Fatalf("ReconcileJobs = %v, want the failed halt", err)
	}
	if n := g.rt.Launcher.Active(); n != 1 {
		t.Fatalf("%d instances run after the failed halt, want the lost one", n)
	}
	g.rt.Launcher.FailHalt(nil)
	if err := g.plane.ReconcileJobs(ctx); err != nil {
		t.Fatalf("ReconcileJobs after the failed halt: %v", err)
	}
	if n := g.rt.Launcher.Active(); n != 0 {
		t.Fatalf("the returned node still runs %d instances", n)
	}
	// A halt tried again would fail.
	g.rt.Launcher.FailHalt(refused)
	if err := g.plane.ReconcileJobs(ctx); err != nil {
		t.Fatalf("ReconcileJobs once the lost instance is halted: %v", err)
	}
}
