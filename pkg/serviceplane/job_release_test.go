package serviceplane_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// releaseWait bounds every wait of the tests of this file.
const releaseWait = 10 * time.Second

var errReleaseUnavailable = errors.New("the placement store is unavailable")

// flakyPlacer is a real placement engine whose next fail Releases fail.
type flakyPlacer struct {
	*placement.Placer
	mu   sync.Mutex
	fail int
}

func (f *flakyPlacer) failNext(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = n
}

func (f *flakyPlacer) Release(ctx context.Context, tenant, id string) error {
	f.mu.Lock()
	failing := f.fail > 0
	if failing {
		f.fail--
	}
	f.mu.Unlock()
	if failing {
		return errReleaseUnavailable
	}
	return f.Placer.Release(ctx, tenant, id)
}

// newFlakyRig is a jobRig on jobNode whose plane releases through the
// flakyPlacer it answers.
func newFlakyRig(t *testing.T) (*jobRig, *flakyPlacer) {
	t.Helper()
	g := newJobRig(t, jobNode)
	flaky := &flakyPlacer{Placer: g.placer}
	g.plane = g.rt.JobPlane(t, flaky, jobNode)
	return g, flaky
}

// startRun runs the job in a goroutine, with no node ticking, and answers
// where its error arrives.
func (g *jobRig) startRun(name string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := g.plane.RunJob(context.Background(), jobTenant, name)
		done <- err
	}()
	return done
}

// waitRunFailed waits for a run startRun started to fail.
func waitRunFailed(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if !errors.Is(err, serviceplane.ErrRunFailed) {
			t.Fatalf("RunJob = %v, want ErrRunFailed at the deadline", err)
		}
	case <-time.After(releaseWait):
		t.Fatal("the run never concluded")
	}
}

// assertNothingHeld fails if the job holds a placement or still runs.
func (g *jobRig) assertNothingHeld(t *testing.T, job *serviceplane.Job) {
	t.Helper()
	if ps := g.placements(t, job.Manifest.FullName()); len(ps) != 0 {
		t.Fatalf("%d placements outlive the run", len(ps))
	}
	if n := g.rt.Launcher.Active(); n != 0 {
		t.Fatalf("%d instances still run after the run concluded", n)
	}
}

func TestReconcileJobs_FailedReleaseIsRetried(t *testing.T) {
	g, flaky := newFlakyRig(t)
	job := g.deploy(t, "stuck", func(j *serviceplane.JobManifest) {
		j.ActiveDeadlineSeconds = ptr(int64(1))
	})
	g.rt.Launcher.Exits(func(*serviceplane.Service, int) serviceplane.ExitStatus { return serviceplane.ExitStatus{} })
	ctx := context.Background()
	done := g.startRun("stuck")
	for deadline := time.Now().Add(releaseWait); g.rt.Launcher.Active() != 1; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the instance never launched")
		}
		if err := g.plane.ReconcileJobs(ctx); err != nil {
			t.Fatalf("ReconcileJobs before the deadline: %v", err)
		}
	}
	waitRunFailed(t, done)

	flaky.failNext(1)
	if err := g.plane.ReconcileJobs(ctx); !errors.Is(err, errReleaseUnavailable) {
		t.Fatalf("ReconcileJobs = %v, want the failed release", err)
	}
	if err := g.plane.ReconcileJobs(ctx); err != nil {
		t.Fatalf("ReconcileJobs after the failed release: %v", err)
	}
	g.assertNothingHeld(t, job)
}

// The node reads an instance's exit in a tick that began before the run
// concluded at its deadline, and records it after.
func TestReconcileJobs_ExitWhileTheRunConcludes(t *testing.T) {
	g, _ := newFlakyRig(t)
	job := g.deploy(t, "racing", func(j *serviceplane.JobManifest) {
		j.ActiveDeadlineSeconds = ptr(int64(1))
	})
	entered, concluded, ticked := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var enter, conclude sync.Once
	closeConcluded := func() { conclude.Do(func() { close(concluded) }) }
	t.Cleanup(closeConcluded)
	// The launcher holds its lock while this waits: no launcher method is
	// called until concluded is closed.
	g.rt.Launcher.Exits(func(*serviceplane.Service, int) serviceplane.ExitStatus {
		enter.Do(func() {
			close(entered)
			<-concluded
		})
		return serviceplane.ExitStatus{Exited: true}
	})
	ctx := context.Background()
	done := g.startRun("racing")
	var tickErr error // read once ticked is closed
	go func() {
		defer close(ticked)
		for deadline := time.Now().Add(releaseWait); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if err := g.plane.ReconcileJobs(ctx); err != nil {
				tickErr = errors.Join(tickErr, err)
			}
			select {
			case <-entered:
				return
			default:
			}
		}
	}()
	select {
	case <-entered:
	case <-time.After(releaseWait):
		t.Fatal("no tick read the instance's exit")
	}
	waitRunFailed(t, done)
	closeConcluded()
	select {
	case <-ticked:
	case <-time.After(releaseWait):
		t.Fatal("the tick that read the exit never ended")
	}
	if tickErr != nil {
		t.Fatalf("ReconcileJobs while the run concluded: %v", tickErr)
	}
	if err := g.plane.ReconcileJobs(ctx); err != nil {
		t.Fatalf("ReconcileJobs after the run concluded: %v", err)
	}
	g.assertNothingHeld(t, job)
}

// With one completion that succeeds, the run's first release is the one
// its controller makes as it finishes.
func TestRunJob_FailedReleaseIsRetried(t *testing.T) {
	g, flaky := newFlakyRig(t)
	job := g.deploy(t, "retried", nil)
	g.rt.Launcher.Exits(exitAfter(1, 0))
	flaky.failNext(3)
	run, err := g.run(t, "retried")
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if run.Phase != "succeeded" || run.Succeeded != 1 {
		t.Fatalf("run = %s succeeded %d, want succeeded 1", run.Phase, run.Succeeded)
	}
	g.assertNothingHeld(t, job)
}
