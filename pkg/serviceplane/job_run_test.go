package serviceplane_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

const (
	jobTenant = "acme"
	jobNode   = "node-a"
)

// jobRig is a plane that runs jobs on jobNode, over a real placement engine.
type jobRig struct {
	rt     *serviceplanetest.Runtime
	plane  *serviceplane.Plane
	placer *placement.Placer
}

func newJobRig(t *testing.T, nodes ...string) *jobRig {
	t.Helper()
	rt := serviceplanetest.NewRuntime(t)
	placer := placement.New(placementtest.New())
	for _, n := range nodes {
		facts := &placement.NodeFacts{NodeID: n, Capacity: map[string]int64{
			serviceplane.PlacementResourceCPU: 8000, serviceplane.PlacementResourceMemory: 8 << 30,
		}}
		if _, err := placer.RegisterNode(context.Background(), jobTenant, facts, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	return &jobRig{rt: rt, plane: rt.JobPlane(t, placer, jobNode), placer: placer}
}

// deploy deploys the job edit makes of a valid manifest.
func (g *jobRig) deploy(t *testing.T, name string, edit func(*serviceplane.JobManifest)) *serviceplane.Job {
	t.Helper()
	j := serviceplanetest.JobManifest(jobTenant, name)
	if edit != nil {
		edit(j)
	}
	job, err := g.plane.DeployJob(context.Background(), jobTenant, g.rt.SignJob(t, j))
	if err != nil {
		t.Fatalf("DeployJob: %v", err)
	}
	return job
}

// reconcile runs the node's ReconcileJobs every millisecond until the
// returned stop is called; stop then runs one last tick.
func (g *jobRig) reconcile(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			_ = g.plane.ReconcileJobs(ctx)
			time.Sleep(time.Millisecond)
		}
	}()
	return func() {
		cancel()
		wg.Wait()
		if err := g.plane.ReconcileJobs(context.Background()); err != nil {
			t.Errorf("last ReconcileJobs: %v", err)
		}
	}
}

func (g *jobRig) run(t *testing.T, name string) (*serviceplane.JobRun, error) {
	t.Helper()
	stop := g.reconcile(t)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return g.plane.RunJob(ctx, jobTenant, name)
}

func (g *jobRig) placements(t *testing.T, group string) []*placement.Placement {
	t.Helper()
	ps, err := g.placer.ListPlacements(context.Background(), jobTenant, &placement.PlacementFilter{Group: group})
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func ptr[T any](v T) *T { return &v }

// exitAfter exits each instance with code at its waits-th Wait.
func exitAfter(waits, code int) func(*serviceplane.Service, int) serviceplane.ExitStatus {
	return func(_ *serviceplane.Service, n int) serviceplane.ExitStatus {
		return serviceplane.ExitStatus{Exited: n >= waits, Code: code}
	}
}

func TestRunJob_CompletionsWithParallelism(t *testing.T) {
	g := newJobRig(t, jobNode)
	g.deploy(t, "batch", func(j *serviceplane.JobManifest) {
		j.Completions, j.Parallelism = ptr(5), ptr(2)
	})
	g.rt.Launcher.Exits(exitAfter(3, 0))
	run, err := g.run(t, "batch")
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if run.Phase != "succeeded" || run.Succeeded != 5 || run.Failed != 0 {
		t.Fatalf("run = %s succeeded %d failed %d, want succeeded 5 failed 0", run.Phase, run.Succeeded, run.Failed)
	}
	if n := len(g.rt.Launcher.Launched()); n != 5 {
		t.Fatalf("launched %d instances, want 5", n)
	}
	if got := g.rt.Launcher.MaxActive(); got != 2 {
		t.Fatalf("at most %d instances ran at once, want the parallelism, 2", got)
	}
	if got := g.rt.Launcher.Active(); got != 0 {
		t.Fatalf("%d instances still run after the run succeeded", got)
	}
	seen := map[int]bool{}
	for _, in := range run.Instances {
		if in.ExitCode == nil || *in.ExitCode != 0 || in.Node != jobNode {
			t.Fatalf("instance %+v, want exit 0 on %s", in, jobNode)
		}
		seen[in.Index] = true
	}
	if len(seen) != 5 {
		t.Fatalf("the run completed indexes %v, want 0 to 4", seen)
	}
}

func TestRunJob_RetryLimit(t *testing.T) {
	for _, policy := range []serviceplane.RestartPolicy{serviceplane.RestartOnFailure, serviceplane.RestartNever} {
		t.Run(string(policy), func(t *testing.T) {
			g := newJobRig(t, jobNode)
			job := g.deploy(t, "flaky", func(j *serviceplane.JobManifest) {
				j.BackoffLimit, j.RestartPolicy = ptr(2), policy
			})
			g.rt.Launcher.Exits(exitAfter(0, 3))
			run, err := g.run(t, "flaky")
			if !errors.Is(err, serviceplane.ErrRunFailed) {
				t.Fatalf("RunJob = %v, want ErrRunFailed", err)
			}
			if run == nil || run.Phase != "failed" || run.Failed != 3 || run.Succeeded != 0 {
				t.Fatalf("run = %+v, want failed with 3 failed instances (backoff limit 2)", run)
			}
			if !strings.Contains(run.Reason, "backoff limit") {
				t.Fatalf("reason %q names no backoff limit", run.Reason)
			}
			ids := map[string]bool{}
			for i, in := range run.Instances {
				if in.Index != 0 || in.Attempt != i || in.ExitCode == nil || *in.ExitCode != 3 {
					t.Fatalf("instance %d = %+v, want index 0 attempt %d exit 3", i, in, i)
				}
				ids[in.ID] = true
			}
			want := 1
			if policy == serviceplane.RestartNever {
				want = 3
			}
			if len(ids) != want {
				t.Fatalf("the attempts ran under %d workload ids, want %d", len(ids), want)
			}
			if ps := g.placements(t, job.Manifest.FullName()); len(ps) != 0 {
				t.Fatalf("%d placements outlive the failed run", len(ps))
			}
		})
	}
}

func TestRunJob_ActiveDeadline(t *testing.T) {
	g := newJobRig(t, jobNode)
	job := g.deploy(t, "slow", func(j *serviceplane.JobManifest) {
		j.ActiveDeadlineSeconds = ptr(int64(1))
	})
	g.rt.Launcher.Exits(func(*serviceplane.Service, int) serviceplane.ExitStatus { return serviceplane.ExitStatus{} })
	start := time.Now()
	run, err := g.run(t, "slow")
	if !errors.Is(err, serviceplane.ErrRunFailed) {
		t.Fatalf("RunJob = %v, want ErrRunFailed", err)
	}
	if took := time.Since(start); took < time.Second {
		t.Fatalf("the run concluded after %v, before its deadline", took)
	}
	if run.Phase != "failed" || !strings.Contains(run.Reason, "deadline") {
		t.Fatalf("run = %s %q, want failed at its deadline", run.Phase, run.Reason)
	}
	// The node halts the instance once it reads the run's conclusion.
	if got := g.rt.Launcher.Active(); got != 0 {
		t.Fatalf("%d instances still run after the deadline", got)
	}
	if ps := g.placements(t, job.Manifest.FullName()); len(ps) != 0 {
		t.Fatalf("%d placements outlive the run", len(ps))
	}
	got, err := g.plane.GetJob(context.Background(), jobTenant, "slow")
	if err != nil {
		t.Fatal(err)
	}
	if got.Runs != 1 {
		t.Fatalf("the job counts %d runs, want 1", got.Runs)
	}
}

// TestRunJob_ClassNoLongerEnforced: an instance of a stored confidential-vm
// job placed on a node whose launcher does not enforce the class fails and is
// never launched.
func TestRunJob_ClassNoLongerEnforced(t *testing.T) {
	g := newJobRig(t, jobNode)
	g.rt.Launcher.Enforce(serviceplane.IsolationConfidentialVM)
	g.deploy(t, "sealed", func(j *serviceplane.JobManifest) {
		j.IsolationClass, j.BackoffLimit = serviceplane.IsolationConfidentialVM, ptr(0)
	})
	g.rt.Launcher.Enforce()
	run, err := g.run(t, "sealed")
	if !errors.Is(err, serviceplane.ErrRunFailed) {
		t.Fatalf("RunJob = %v, want ErrRunFailed", err)
	}
	if len(run.Instances) != 1 || !strings.Contains(run.Instances[0].Reason, "does not enforce class") {
		t.Errorf("instances %+v, want one refused for its class", run.Instances)
	}
	if got := g.rt.Launcher.Launched(); len(got) != 0 {
		t.Errorf("launched %v, want nothing", got)
	}
}

func TestRunJob_PlacedWithJobAsGroup(t *testing.T) {
	g := newJobRig(t, jobNode)
	job := g.deploy(t, "grouped", func(j *serviceplane.JobManifest) {
		j.Completions, j.Parallelism = ptr(2), ptr(2)
	})
	var release atomic.Bool
	g.rt.Launcher.Exits(func(*serviceplane.Service, int) serviceplane.ExitStatus {
		return serviceplane.ExitStatus{Exited: release.Load()}
	})
	done := make(chan error, 1)
	go func() {
		_, err := g.run(t, "grouped")
		done <- err
	}()
	group := job.Manifest.FullName()
	var ps []*placement.Placement
	for deadline := time.Now().Add(10 * time.Second); len(ps) < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the run placed %d instances in group %s, want 2", len(ps), group)
		}
		ps = g.placements(t, group)
	}
	for _, p := range ps {
		if p.Group != group || p.NodeID != jobNode || !strings.HasPrefix(p.WorkloadID, group+"-") {
			t.Fatalf("placement %+v, want group %s on %s", p, group, jobNode)
		}
		if p.Resources[serviceplane.PlacementResourceCPU] != 250 {
			t.Fatalf("placement reserves %v, want the manifest's 250 millicpu", p.Resources)
		}
	}
	release.Store(true)
	if err := <-done; err != nil {
		t.Fatalf("RunJob: %v", err)
	}
}

func TestRunJob_ReleasesPlacements(t *testing.T) {
	g := newJobRig(t, jobNode)
	job := g.deploy(t, "tidy", func(j *serviceplane.JobManifest) {
		j.Completions, j.Parallelism = ptr(3), ptr(3)
	})
	g.rt.Launcher.Exits(exitAfter(1, 0))
	if _, err := g.run(t, "tidy"); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if ps := g.placements(t, job.Manifest.FullName()); len(ps) != 0 {
		t.Fatalf("%d placements outlive the run: %+v", len(ps), ps)
	}
	// A second run places afresh.
	run, err := g.run(t, "tidy")
	if err != nil {
		t.Fatalf("second RunJob: %v", err)
	}
	if run.ID == "" || run.Succeeded != 3 {
		t.Fatalf("second run = %+v", run)
	}
	if ps := g.placements(t, job.Manifest.FullName()); len(ps) != 0 {
		t.Fatalf("%d placements outlive the second run", len(ps))
	}
}

func TestRunJob_NoFeasibleNode(t *testing.T) {
	g := newJobRig(t) // no node registered
	g.deploy(t, "homeless", nil)
	run, err := g.run(t, "homeless")
	var nf *placement.NoFeasibleNodeError
	if !errors.Is(err, serviceplane.ErrRunFailed) || !errors.As(err, &nf) {
		t.Fatalf("RunJob = %v, want ErrRunFailed wrapping the engine's NoFeasibleNodeError", err)
	}
	if run == nil || run.Phase != "failed" || len(run.Instances) != 0 {
		t.Fatalf("run = %+v, want failed with no instance", run)
	}
	if n := len(g.rt.Launcher.Launched()); n != 0 {
		t.Fatalf("launched %d instances with no node to run them", n)
	}
}

// An instance placed on another node is that node's to launch: this
// node's tick leaves it.
func TestReconcileJobs_LeavesOtherNodes(t *testing.T) {
	g := newJobRig(t, "node-b")
	g.deploy(t, "elsewhere", func(j *serviceplane.JobManifest) {
		j.ActiveDeadlineSeconds = ptr(int64(1))
	})
	run, err := g.run(t, "elsewhere")
	if !errors.Is(err, serviceplane.ErrRunFailed) {
		t.Fatalf("RunJob = %v, want ErrRunFailed at the deadline", err)
	}
	if n := len(g.rt.Launcher.Launched()); n != 0 {
		t.Fatalf("node-a launched %d instances placed on node-b", n)
	}
	if len(run.Instances) != 1 || run.Instances[0].Node != "node-b" || run.Instances[0].Phase != "failed" {
		t.Fatalf("run instances %+v, want one on node-b, failed unlaunched", run.Instances)
	}
}

func TestRunJob_UndeployedMidRun(t *testing.T) {
	g := newJobRig(t, jobNode)
	g.deploy(t, "doomed", nil)
	g.rt.Launcher.Exits(func(*serviceplane.Service, int) serviceplane.ExitStatus { return serviceplane.ExitStatus{} })
	done := make(chan error, 1)
	go func() {
		_, err := g.run(t, "doomed")
		done <- err
	}()
	for deadline := time.Now().Add(10 * time.Second); g.rt.Launcher.Active() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the instance never launched")
		}
	}
	if err := g.plane.UndeployJob(context.Background(), jobTenant, "doomed"); err != nil {
		t.Fatalf("UndeployJob: %v", err)
	}
	if err := <-done; !errors.Is(err, serviceplane.ErrRunFailed) {
		t.Fatalf("RunJob = %v, want ErrRunFailed once the job is undeployed", err)
	}
	if got := g.rt.Launcher.Active(); got != 0 {
		t.Fatalf("%d instances of the undeployed job still run", got)
	}
	if _, err := g.plane.GetJob(context.Background(), jobTenant, "doomed"); !errors.Is(err, serviceplane.ErrNotFound) {
		t.Fatalf("GetJob after undeploy = %v, want ErrNotFound", err)
	}
}

func TestJobVerbs_TenantBound(t *testing.T) {
	g := newJobRig(t, jobNode)
	g.deploy(t, "mine", nil)
	ctx := context.Background()
	if _, err := g.plane.GetJob(ctx, "other", "mine"); !errors.Is(err, serviceplane.ErrNotFound) {
		t.Fatalf("another tenant's GetJob = %v, want ErrNotFound", err)
	}
	if _, err := g.plane.RunJob(ctx, "other", "mine"); !errors.Is(err, serviceplane.ErrNotFound) {
		t.Fatalf("another tenant's RunJob = %v, want ErrNotFound", err)
	}
	if err := g.plane.UndeployJob(ctx, "other", "mine"); !errors.Is(err, serviceplane.ErrNotFound) {
		t.Fatalf("another tenant's UndeployJob = %v, want ErrNotFound", err)
	}
	if jobs, err := g.plane.ListJobs(ctx, "other"); err != nil || len(jobs) != 0 {
		t.Fatalf("another tenant's ListJobs = %v, %v, want none", jobs, err)
	}
	sj := g.rt.SignJob(t, serviceplanetest.JobManifest(jobTenant, "theirs"))
	if _, err := g.plane.DeployJob(ctx, "other", sj); !errors.Is(err, serviceplane.ErrTenant) {
		t.Fatalf("DeployJob of acme's job under another tenant = %v, want ErrTenant", err)
	}
	if _, err := g.plane.GetJob(ctx, "", "mine"); !errors.Is(err, serviceplane.ErrTenant) {
		t.Fatalf("GetJob with no tenant = %v, want ErrTenant", err)
	}
	if _, err := g.plane.DeployJob(ctx, jobTenant, sj); err != nil {
		t.Fatalf("DeployJob: %v", err)
	}
	if _, err := g.plane.DeployJob(ctx, jobTenant, sj); !errors.Is(err, serviceplane.ErrExists) {
		t.Fatalf("a second DeployJob = %v, want ErrExists", err)
	}
	forged := *sj
	forged.Signature = append([]byte(nil), sj.Signature...)
	forged.Signature[0] ^= 1
	if _, err := g.plane.DeployJob(ctx, jobTenant, &forged); !errors.Is(err, serviceplane.ErrSignature) {
		t.Fatalf("DeployJob of a forged job = %v, want ErrSignature", err)
	}
}

func TestJobVerbs_PlaneWithoutPlacer(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	plane := rt.Plane(t)
	ctx := context.Background()
	if _, err := plane.RunJob(ctx, jobTenant, "x"); !errors.Is(err, serviceplane.ErrConfig) {
		t.Fatalf("RunJob on a plane with no placer = %v, want ErrConfig", err)
	}
	if err := plane.ReconcileJobs(ctx); err != nil {
		t.Fatalf("ReconcileJobs on a plane with no placer = %v, want nil", err)
	}
}

type launchOnly struct{}

func (launchOnly) Launch(context.Context, *serviceplane.Service) error { return nil }
func (launchOnly) Halt(context.Context, *serviceplane.Service) error   { return nil }

func TestNewPlane_JobConfig(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	placer := placement.New(placementtest.New())
	base := serviceplane.Config{Verifier: rt.Verifier, Grants: rt.Grants, Placer: placer, Scheduler: &rt.Scheduler}
	cases := map[string]serviceplane.Config{
		"no node":            withNode(withLauncher(base, rt.Launcher), ""),
		"node not a segment": withNode(withLauncher(base, rt.Launcher), "a/b"),
		"launcher no waiter": withNode(withLauncher(base, launchOnly{}), jobNode),
		"no scheduler":       withNode(withLauncher(serviceplane.Config{Verifier: rt.Verifier, Grants: rt.Grants, Placer: placer}, rt.Launcher), jobNode),
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			cfg.Store = serviceplanetest.Store(t)
			if _, err := serviceplane.NewPlane(cfg); !errors.Is(err, serviceplane.ErrConfig) {
				t.Fatalf("NewPlane = %v, want ErrConfig", err)
			}
		})
	}
}

func withNode(c serviceplane.Config, node string) serviceplane.Config { c.Node = node; return c }

func withLauncher(c serviceplane.Config, l serviceplane.Launcher) serviceplane.Config {
	c.Launcher = l
	return c
}
