package server

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

var _ serviceplane.ContainerRestarter = (*containerLauncher)(nil)

// createdEngine is a sandboxEngine whose containers were created and never
// started: none runs, and none answers an exit code.
type createdEngine struct{ *sandboxEngine }

func (createdEngine) IsRunning(context.Context, string) (bool, error) { return false, nil }

// launchedUnit is a fullUnit whose web sets a liveness probe, launched on a
// probed engine whose events were cleared since.
func launchedUnit(t *testing.T, plane servicePlaneHealth) (*containerLauncher, *probedEngine, *serviceplane.Service) {
	t.Helper()
	svc := fullUnit()
	svc.Manifest.Containers[0].LivenessProbe = probedOnce()
	engine := newProbedEngine(svc)
	l := probingLauncher(t, engine, plane)
	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	engine.events = nil
	return l, engine, svc
}

// TestContainerLauncher_RestartsOneContainer: a restart replaces the one
// container in the instance's sandbox, and nothing else of the instance. What
// a restart cannot do is answered, and stops nothing it need not.
func TestContainerLauncher_RestartsOneContainer(t *testing.T) {
	ctx := context.Background()

	t.Run("in its sandbox", func(t *testing.T) {
		l, engine, svc := launchedUnit(t, &healthPlane{})
		endpoint, monitor := svc.Endpoint, monitorOf(l.health, svc)
		mounted, err := os.Stat(l.credentialDir(svc))
		if err != nil {
			t.Fatal(err)
		}
		if err := l.RestartContainer(ctx, svc, "web"); err != nil {
			t.Fatalf("RestartContainer: %v", err)
		}
		want := []string{"pull registry.example/web@sha256:web", "stop web", "remove web", "run web"}
		if !reflect.DeepEqual(engine.events, want) {
			t.Fatalf("events %v, want %v", engine.events, want)
		}
		if got := engine.joined["web"]; got != serviceInstanceName(svc) {
			t.Fatalf("web joined sandbox %q, want its instance's", got)
		}
		spec := engine.specs["web"]
		if spec.Network != "" || spec.Ports != nil || spec.Volumes != nil || spec.MemoryBytes != 0 || spec.MilliCPU != 0 {
			t.Fatalf("spec %+v holds what is the sandbox's", spec)
		}
		if !spec.ReadOnlyRootfs || !reflect.DeepEqual(spec.CapDrop, []string{"ALL"}) || spec.ImageDigest != "sha256:web" {
			t.Fatalf("spec %+v lost the manifest's isolation or its pinned image", spec)
		}
		if len(spec.Mounts) != 1 || spec.Mounts[0].Source != l.credentialDir(svc) || !spec.Mounts[0].ReadOnly || spec.Env[serviceEnvSVID] == "" {
			t.Fatalf("mounts %+v, env %v; want the instance's identity, read-only", spec.Mounts, spec.Env)
		}
		// The sidecar still mounts the directory: it must be the same one.
		if now, err := os.Stat(l.credentialDir(svc)); err != nil || !os.SameFile(mounted, now) {
			t.Fatalf("the credential directory was replaced (%v)", err)
		}
		if svc.Endpoint != endpoint {
			t.Fatalf("endpoint %q, want it kept at %q", svc.Endpoint, endpoint)
		}
		if now := monitorOf(l.health, svc); now == nil || now == monitor || !ended(monitor) {
			t.Fatal("the instance's probes did not start over")
		}
	})

	t.Run("alone on its engine", func(t *testing.T) {
		svc := unitService(unitContainer("web", serviceplane.RoleMain))
		svc.Manifest.Volumes = nil
		engine := &fakeServiceContainers{}
		l := testLauncher(t, engine)
		if err := l.Launch(ctx, svc); err != nil {
			t.Fatal(err)
		}
		endpoint := svc.Endpoint
		engine.stopped = nil
		if err := l.RestartContainer(ctx, svc, "web"); err != nil {
			t.Fatalf("RestartContainer: %v", err)
		}
		if len(engine.runs) != 2 || !reflect.DeepEqual(engine.stopped, []string{serviceInstanceName(svc)}) {
			t.Fatalf("ran %d times, stopped %v; want the instance's container stopped and run again", len(engine.runs), engine.stopped)
		}
		if svc.Endpoint != endpoint {
			t.Fatalf("endpoint %q, want it kept at %q", svc.Endpoint, endpoint)
		}
	})

	t.Run("the sandbox is gone", func(t *testing.T) {
		l, engine, svc := launchedUnit(t, &healthPlane{})
		engine.run["web"] = engineAnswer{err: &orchestration.ContainerNotFoundError{ContainerID: serviceInstanceName(svc)}}
		if err := l.RestartContainer(ctx, svc, "web"); !errors.Is(err, serviceplane.ErrSandboxLost) {
			t.Fatalf("RestartContainer = %v, want ErrSandboxLost", err)
		}
	})

	t.Run("the credentials are gone", func(t *testing.T) {
		l, engine, svc := launchedUnit(t, &healthPlane{})
		if err := os.RemoveAll(l.credentialDir(svc)); err != nil {
			t.Fatal(err)
		}
		if err := l.RestartContainer(ctx, svc, "web"); !errors.Is(err, serviceplane.ErrSandboxLost) {
			t.Fatalf("RestartContainer = %v, want ErrSandboxLost", err)
		}
		if len(engine.events) != 0 {
			t.Fatalf("engine touched: %v", engine.events)
		}
	})

	t.Run("the start fails", func(t *testing.T) {
		l, engine, svc := launchedUnit(t, &healthPlane{})
		rejected := errors.New("image verification failed")
		engine.run["web"] = engineAnswer{id: serviceContainerName(svc, "web"), err: rejected}
		err := l.RestartContainer(ctx, svc, "web")
		if !errors.Is(err, rejected) || errors.Is(err, serviceplane.ErrSandboxLost) {
			t.Fatalf("RestartContainer = %v, want the start's error alone", err)
		}
		if tail := engine.events[engine.index("run web")+1:]; !reflect.DeepEqual(tail, []string{"stop web", "remove web"}) {
			t.Fatalf("after the failed start %v, want the container removed and nothing else", tail)
		}
	})

	t.Run("the pull fails", func(t *testing.T) {
		l, engine, svc := launchedUnit(t, &healthPlane{})
		monitor := monitorOf(l.health, svc)
		engine.pullErr = errors.New("the registry is away")
		if err := l.RestartContainer(ctx, svc, "web"); !errors.Is(err, engine.pullErr) {
			t.Fatalf("RestartContainer = %v, want the pull's error", err)
		}
		if engine.index("stop web") >= 0 || monitorOf(l.health, svc) != monitor {
			t.Fatalf("events %v; want the container and its probes left running", engine.events)
		}
	})

	t.Run("the stop fails", func(t *testing.T) {
		l, engine, svc := launchedUnit(t, &healthPlane{})
		monitor := monitorOf(l.health, svc)
		engine.stopErr = errors.New("the engine is away")
		err := l.RestartContainer(ctx, svc, "web")
		if !errors.Is(err, engine.stopErr) || !strings.Contains(err.Error(), `restart container "web" of acme/web: stop it`) {
			t.Fatalf("RestartContainer = %v, want the stop's error and what it was for", err)
		}
		if engine.index("remove web") >= 0 || engine.index("run web") >= 0 || monitorOf(l.health, svc) != monitor {
			t.Fatalf("events %v; want the container and its probes left as they were", engine.events)
		}
	})

	t.Run("the removal fails", func(t *testing.T) {
		l, engine, svc := launchedUnit(t, &healthPlane{})
		engine.removeErr = errors.New("the engine is away")
		err := l.RestartContainer(ctx, svc, "web")
		if !errors.Is(err, engine.removeErr) || !strings.Contains(err.Error(), `restart container "web" of acme/web: remove it`) {
			t.Fatalf("RestartContainer = %v, want the removal's error and what it was for", err)
		}
		if engine.index("run web") >= 0 || monitorOf(l.health, svc) != nil {
			t.Fatalf("events %v; want nothing run over the stopped container, and no probe of it", engine.events)
		}
	})

	t.Run("the stop fails, alone on its engine", func(t *testing.T) {
		engine := &failingStop{}
		err := testLauncher(t, engine).RestartContainer(ctx, oneContainerService(testServiceNode), "web")
		if err == nil || !strings.Contains(err.Error(), `restart container "web" of acme/web: stop it: engine down`) {
			t.Fatalf("RestartContainer = %v, want the stop's error and what it was for", err)
		}
		if len(engine.pulled) != 0 || len(engine.runs) != 0 {
			t.Fatalf("pulled %v, ran %d; want nothing launched beside the old container", engine.pulled, len(engine.runs))
		}
	})

	t.Run("refused", func(t *testing.T) {
		l, engine, svc := launchedUnit(t, &healthPlane{})
		for _, name := range []string{"migrate", "nobody"} {
			if err := l.RestartContainer(ctx, svc, name); !errors.Is(err, errServiceUnenforceable) {
				t.Errorf("RestartContainer(%s) = %v, want errServiceUnenforceable", name, err)
			}
		}
		elsewhere := *svc
		elsewhere.Node = "node-b"
		if err := l.RestartContainer(ctx, &elsewhere, "web"); !errors.Is(err, serviceplane.ErrNodeUnreachable) {
			t.Errorf("another node's instance: %v, want ErrNodeUnreachable", err)
		}
		if len(engine.events) != 0 {
			t.Fatalf("engine touched: %v", engine.events)
		}
	})
}

// TestContainerLauncher_ContainerExit: one container's exit is read on its
// own, and one that will never answer a code has failed.
func TestContainerLauncher_ContainerExit(t *testing.T) {
	ctx := context.Background()
	away := errors.New("the engine is away")
	for _, tc := range []struct {
		name string
		set  func(e *sandboxEngine)
		want serviceplane.ExitStatus
		err  error
	}{
		{"runs", func(*sandboxEngine) {}, serviceplane.ExitStatus{}, nil},
		{"exited", func(e *sandboxEngine) { e.exited["web"], e.exitCodes["web"] = true, 3 }, serviceplane.ExitStatus{Exited: true, Code: 3}, nil},
		{"another exited", func(e *sandboxEngine) { e.exited["proxy"] = true }, serviceplane.ExitStatus{}, nil},
		{"gone", func(e *sandboxEngine) { e.gone["web"] = true }, serviceplane.ExitStatus{}, serviceplane.ErrInstanceGone},
		{"unreadable", func(e *sandboxEngine) { e.inspectErr = away }, serviceplane.ExitStatus{}, away},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := fullUnit()
			engine := newSandboxEngine(svc)
			tc.set(engine)
			got, err := testLauncher(t, engine).ContainerExit(ctx, svc, "web")
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("ContainerExit = %+v, %v; want %+v, %v", got, err, tc.want, tc.err)
			}
		})
	}
	t.Run("never started", func(t *testing.T) {
		svc := fullUnit()
		got, err := testLauncher(t, createdEngine{newSandboxEngine(svc)}).ContainerExit(ctx, svc, "web")
		if want := (serviceplane.ExitStatus{Exited: true, Code: -1}); got != want || err != nil {
			t.Fatalf("ContainerExit = %+v, %v; want %+v", got, err, want)
		}
	})
	t.Run("a report of an ended monitor", func(t *testing.T) {
		l, _, svc := launchedUnit(t, &healthPlane{})
		report := context.WithValue(ctx, failureKey{}, monitorOf(l.health, svc))
		if _, err := l.ContainerExit(report, svc, "web"); err != nil {
			t.Fatalf("ContainerExit for the running monitor: %v", err)
		}
		if err := l.RestartContainer(ctx, svc, "web"); err != nil {
			t.Fatal(err)
		}
		if _, err := l.ContainerExit(report, svc, "web"); !errors.Is(err, errStaleFailure) {
			t.Fatalf("ContainerExit for the replaced monitor = %v, want errStaleFailure", err)
		}
	})
}

// TestServiceHealth_AFailedProbeIsReportedUntilDealtWith: a failed liveness
// probe reaches the plane with its container and slot, again after the plane
// refused it, and no more once the restart it led to has run. The restart runs
// inside the report, and ends the monitor that made it.
func TestServiceHealth_AFailedProbeIsReportedUntilDealtWith(t *testing.T) {
	svc := fullUnit()
	svc.Manifest.Containers[0].LivenessProbe = probedOnce()
	web := unitContainerName(svc, "web", true)
	engine := newProbedEngine(svc)
	plane := &healthPlane{}
	l := probingLauncher(t, engine, plane)
	plane.onFailed = func(ctx context.Context, nth int, container string) error {
		if nth < 3 {
			return serviceplane.ErrTransition
		}
		engine.answer(web, 0)
		return l.RestartContainer(ctx, svc, container)
	}
	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatal(err)
	}
	first := monitorOf(l.health, svc)
	if first == nil {
		t.Fatal("an instance with only a liveness probe is not probed")
	}
	engine.answer(web, 1)
	eventually(t, "the restart", func() bool {
		now := monitorOf(l.health, svc)
		return now != nil && now != first
	})
	time.Sleep(50 * time.Millisecond)
	failures := plane.failed()
	if len(failures) != 3 {
		t.Fatalf("failures %+v, want two refused and one dealt with", failures)
	}
	for _, f := range failures {
		if f.service != "acme/web" || f.slot != "a" || f.container != "web" || !strings.Contains(f.reason, "liveness") || strings.Contains(f.reason, "secret") {
			t.Fatalf("failure %+v, want web's liveness probe in slot a and nothing the command wrote", f)
		}
	}
	if reports := plane.taken(); len(reports) != 0 {
		t.Fatalf("readiness reports %+v of an instance with no readiness probe", reports)
	}
}

// TestServiceHealth_StopAllEndsAReport: stopping the probes ends a report the
// plane holds, and waits for it.
func TestServiceHealth_StopAllEndsAReport(t *testing.T) {
	entered, left := make(chan struct{}), make(chan struct{})
	plane := &healthPlane{onFailed: func(ctx context.Context, _ int, _ string) error {
		close(entered)
		<-ctx.Done()
		close(left)
		return ctx.Err()
	}}
	l, engine, svc := launchedUnit(t, plane)
	engine.answer(unitContainerName(svc, "web", true), 1)
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the failure was not reported")
	}
	l.health.stopAll()
	select {
	case <-left:
	default:
		t.Fatal("stopAll returned before the report ended")
	}
	if monitorOf(l.health, svc) != nil {
		t.Fatal("the monitor outlived stopAll")
	}
}
