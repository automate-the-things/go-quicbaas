package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// launchRecorder is a ContainerRuntime that records the specs it is handed
// and the containers it is asked to stop or remove.
type launchRecorder struct {
	ContainerRuntime // nil: only the methods below are used

	mu        sync.Mutex
	specs     []*ContainerSpec
	runErr    error
	stopErr   error  // returned by Stop after recording
	removeErr error  // returned by Remove after recording
	onRun     func() // called first in Run and RunInteractive when set
	stopped   []string
	removed   []string
}

func (r *launchRecorder) Run(_ context.Context, spec *ContainerSpec) (string, error) {
	if r.onRun != nil {
		r.onRun()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs = append(r.specs, spec)
	if r.runErr != nil {
		return "", r.runErr
	}
	return "ctr-" + spec.Name, nil
}

func (r *launchRecorder) RunInteractive(_ context.Context, spec *ContainerSpec) (*InteractiveProcess, error) {
	if r.onRun != nil {
		r.onRun()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs = append(r.specs, spec)
	if r.runErr != nil {
		return nil, r.runErr
	}
	return &InteractiveProcess{ContainerID: "ctr-" + spec.Name}, nil
}

func (r *launchRecorder) Stop(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = append(r.stopped, id)
	return r.stopErr
}

func (r *launchRecorder) Remove(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removed = append(r.removed, id)
	return r.removeErr
}

func newTestVolumeRuntime(t *testing.T) (*VolumeRuntime, *launchRecorder, *fakeVolumeProvider, string) {
	t.Helper()
	inner := &launchRecorder{}
	prov := newFakeVolumeProvider()
	staging := t.TempDir()
	att, err := NewVolumeAttacher(prov, "node-1", staging)
	if err != nil {
		t.Fatalf("NewVolumeAttacher: %v", err)
	}
	vr, err := NewVolumeRuntime(inner, att)
	if err != nil {
		t.Fatalf("NewVolumeRuntime: %v", err)
	}
	t.Cleanup(func() { _ = vr.Close() })
	return vr, inner, prov, staging
}

func volumeSpec() *ContainerSpec {
	return &ContainerSpec{
		Name:   "svc",
		Image:  "registry.example.com/svc:1",
		Mounts: []ContainerMount{{Source: "/etc/svc", Target: "/etc/svc", ReadOnly: true}},
		Volumes: []VolumeClaim{
			{Name: "data", SizeBytes: 1 << 30, FSType: "ext4", Target: "/var/lib/svc"},
			{Name: "logs", SizeBytes: 1 << 20, FSType: "xfs", Target: "/var/log/svc", ReadOnly: true},
		},
	}
}

func countCalls(calls []string, prefix string) int {
	n := 0
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func TestNewVolumeRuntimeRejectsNil(t *testing.T) {
	att, _ := NewVolumeAttacher(newFakeVolumeProvider(), "n", "/run/v")
	if _, err := NewVolumeRuntime(nil, att); !errors.Is(err, ErrVolumeInvalidArgument) {
		t.Errorf("nil runtime: err = %v", err)
	}
	if _, err := NewVolumeRuntime(&launchRecorder{}, nil); !errors.Is(err, ErrVolumeInvalidArgument) {
		t.Errorf("nil attacher: err = %v", err)
	}
}

// A spec carrying volumes is attached before the container runs; the runtime
// it reaches has the volumes resolved into bind mounts after its own mounts.
func TestVolumeRuntimeAttachesBeforeRun(t *testing.T) {
	vr, inner, prov, staging := newTestVolumeRuntime(t)
	spec := volumeSpec()
	id, err := vr.Run(context.Background(), spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if id != "ctr-svc" {
		t.Errorf("id = %q", id)
	}
	if got := countCalls(prov.calls, "mount "); got != 2 {
		t.Errorf("mounts = %d, want 2 (calls %v)", got, prov.calls)
	}
	ran := inner.specs[0]
	if len(ran.Volumes) != 0 {
		t.Errorf("inner spec still carries %d unresolved volumes", len(ran.Volumes))
	}
	want := []ContainerMount{
		{Source: "/etc/svc", Target: "/etc/svc", ReadOnly: true},
		{Source: staging + "/data", Target: "/var/lib/svc", Type: MountTypeBind},
		{Source: staging + "/logs", Target: "/var/log/svc", ReadOnly: true, Type: MountTypeBind},
	}
	if !reflect.DeepEqual(ran.Mounts, want) {
		t.Errorf("mounts = %+v\nwant %+v", ran.Mounts, want)
	}
	if len(spec.Mounts) != 1 || len(spec.Volumes) != 2 {
		t.Errorf("caller's spec was modified: %d mounts, %d volumes", len(spec.Mounts), len(spec.Volumes))
	}
	if got := vr.Attached("ctr-svc"); len(got) != 2 {
		t.Errorf("Attached = %d volumes, want 2", len(got))
	}
}

func TestVolumeRuntimeReleasesOnFailedStart(t *testing.T) {
	vr, inner, prov, _ := newTestVolumeRuntime(t)
	inner.runErr = errors.New("boom")
	if _, err := vr.Run(context.Background(), volumeSpec()); err == nil {
		t.Fatal("Run = nil error, want the runtime's")
	}
	if got := countCalls(prov.calls, "detach "); got != 2 {
		t.Errorf("detaches = %d, want 2 (calls %v)", got, prov.calls)
	}
	if _, err := vr.RunInteractive(context.Background(), volumeSpec()); err == nil {
		t.Fatal("RunInteractive = nil error, want the runtime's")
	}
	if got := countCalls(prov.calls, "detach "); got != 4 {
		t.Errorf("detaches = %d, want 4 after the interactive failure", got)
	}
}

// idAndErrRuntime starts the container and then fails, returning both the
// container's id and the error, as a runtime whose post-launch check fails
// does.
type idAndErrRuntime struct {
	*launchRecorder
	err error
}

func (r *idAndErrRuntime) Run(ctx context.Context, spec *ContainerSpec) (string, error) {
	id, err := r.launchRecorder.Run(ctx, spec)
	if err != nil {
		return "", err
	}
	return id, r.err
}

func (r *idAndErrRuntime) RunInteractive(ctx context.Context, spec *ContainerSpec) (*InteractiveProcess, error) {
	p, err := r.launchRecorder.RunInteractive(ctx, spec)
	if err != nil {
		return nil, err
	}
	if r.err != nil {
		// As ExecContainerRuntime does when a post-launch check fails: no
		// process, and the started container named only by the error.
		return nil, &ContainerLaunchedError{ContainerID: p.ContainerID, Cause: r.err}
	}
	return p, nil
}

func newIDAndErrVolumeRuntime(t *testing.T, inner *idAndErrRuntime) (*VolumeRuntime, *fakeVolumeProvider) {
	t.Helper()
	prov := newFakeVolumeProvider()
	att, err := NewVolumeAttacher(prov, "node-1", t.TempDir())
	if err != nil {
		t.Fatalf("NewVolumeAttacher: %v", err)
	}
	vr, err := NewVolumeRuntime(inner, att)
	if err != nil {
		t.Fatalf("NewVolumeRuntime: %v", err)
	}
	t.Cleanup(func() { _ = vr.Close() })
	return vr, prov
}

func TestVolumeRuntimeRunRemovesAPartlyStartedContainer(t *testing.T) {
	launches := map[string]func(*VolumeRuntime) error{
		"Run": func(vr *VolumeRuntime) error {
			_, err := vr.Run(context.Background(), volumeSpec())
			return err
		},
		"RunInteractive": func(vr *VolumeRuntime) error {
			_, err := vr.RunInteractive(context.Background(), volumeSpec())
			return err
		},
	}
	for name, launch := range launches {
		t.Run(name+"/removed then released", func(t *testing.T) {
			cause := errors.New("verify image")
			inner := &idAndErrRuntime{launchRecorder: &launchRecorder{}, err: cause}
			vr, prov := newIDAndErrVolumeRuntime(t, inner)
			err := launch(vr)
			if !errors.Is(err, cause) {
				t.Fatalf("launch = %v, want it to wrap %v", err, cause)
			}
			if want := []string{"ctr-svc"}; !reflect.DeepEqual(inner.removed, want) {
				t.Fatalf("removed %v, want %v", inner.removed, want)
			}
			if got := countCalls(prov.calls, "detach "); got != 2 {
				t.Errorf("detaches = %d, want 2 (calls %v)", got, prov.calls)
			}
		})
		t.Run(name+"/kept when removal fails", func(t *testing.T) {
			cause := errors.New("verify image")
			removeErr := errors.New("remove refused")
			inner := &idAndErrRuntime{launchRecorder: &launchRecorder{removeErr: removeErr}, err: cause}
			vr, prov := newIDAndErrVolumeRuntime(t, inner)
			err := launch(vr)
			if !errors.Is(err, cause) || !errors.Is(err, removeErr) {
				t.Fatalf("launch = %v, want it to join %v and %v", err, cause, removeErr)
			}
			if got := countCalls(prov.calls, "detach "); got != 0 {
				t.Fatalf("detaches = %d, want 0 while the container may run (calls %v)", got, prov.calls)
			}
			if got := len(vr.Attached("ctr-svc")); got != 2 {
				t.Fatalf("tracked volumes = %d, want 2", got)
			}
			inner.mu.Lock()
			inner.removeErr = nil
			inner.mu.Unlock()
			if err := vr.Remove(context.Background(), "ctr-svc"); err != nil {
				t.Fatalf("Remove: %v", err)
			}
			if got := countCalls(prov.calls, "detach "); got != 2 {
				t.Errorf("detaches = %d, want 2 after the later Remove (calls %v)", got, prov.calls)
			}
		})
	}
}

// TestVolumeRuntimeLaunchByACaller: a caller that starts the container itself
// gets the volumes, the tracking and the clean-up that Run gives.
func TestVolumeRuntimeLaunchByACaller(t *testing.T) {
	ctx := context.Background()
	cause := errors.New("start refused")

	t.Run("mounted then held until released", func(t *testing.T) {
		vr, inner, prov, staging := newTestVolumeRuntime(t)
		var got *ContainerSpec
		id, err := vr.Launch(ctx, volumeSpec(), func(_ context.Context, resolved *ContainerSpec) (string, error) {
			got = resolved
			return "own-1", nil
		})
		if err != nil || id != "own-1" {
			t.Fatalf("Launch = %q, %v", id, err)
		}
		if len(got.Volumes) != 0 || len(got.Mounts) != 3 || got.Mounts[1].Source != staging+"/data" {
			t.Errorf("start got volumes %v and mounts %+v", got.Volumes, got.Mounts)
		}
		if len(inner.specs) != 0 {
			t.Errorf("the inner runtime ran %d containers, want 0", len(inner.specs))
		}
		if n := len(vr.Attached("own-1")); n != 2 {
			t.Errorf("Attached = %d volumes, want 2", n)
		}
		if err := vr.ReleaseContainer(ctx, "own-1"); err != nil {
			t.Fatalf("ReleaseContainer: %v", err)
		}
		if n := countCalls(prov.calls, "detach "); n != 2 {
			t.Errorf("detaches = %d, want 2", n)
		}
	})

	t.Run("failed with a container: removed then released", func(t *testing.T) {
		vr, inner, prov, _ := newTestVolumeRuntime(t)
		id, err := vr.Launch(ctx, volumeSpec(), func(context.Context, *ContainerSpec) (string, error) {
			return "own-1", cause
		})
		if !errors.Is(err, cause) || id != "" {
			t.Fatalf("Launch = %q, %v; want no id and %v", id, err, cause)
		}
		if want := []string{"own-1"}; !reflect.DeepEqual(inner.removed, want) {
			t.Errorf("removed %v, want %v", inner.removed, want)
		}
		if n := countCalls(prov.calls, "detach "); n != 2 {
			t.Errorf("detaches = %d, want 2", n)
		}
	})

	t.Run("failed without a container: released", func(t *testing.T) {
		vr, inner, prov, _ := newTestVolumeRuntime(t)
		_, err := vr.Launch(ctx, volumeSpec(), func(context.Context, *ContainerSpec) (string, error) {
			return "", cause
		})
		if !errors.Is(err, cause) {
			t.Fatalf("Launch = %v, want %v", err, cause)
		}
		if n := countCalls(prov.calls, "detach "); n != 2 || len(inner.removed) != 0 {
			t.Errorf("detaches = %d, removed %v; want 2 and none", n, inner.removed)
		}
	})

	t.Run("no volumes: the spec is passed as it is", func(t *testing.T) {
		vr, _, prov, _ := newTestVolumeRuntime(t)
		spec := &ContainerSpec{Name: "svc"}
		id, err := vr.Launch(ctx, spec, func(_ context.Context, resolved *ContainerSpec) (string, error) {
			if resolved != spec {
				t.Errorf("start got another spec: %+v", resolved)
			}
			return "own-1", nil
		})
		if err != nil || id != "own-1" || len(prov.calls) != 0 {
			t.Errorf("Launch = %q, %v (provider calls %v)", id, err, prov.calls)
		}
	})
}

func TestVolumeRuntimeReleasesOnStopAndRemove(t *testing.T) {
	vr, inner, prov, _ := newTestVolumeRuntime(t)
	ctx := context.Background()
	id, err := vr.Run(ctx, volumeSpec())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := vr.Stop(ctx, id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := countCalls(prov.calls, "unmount "); got != 2 {
		t.Errorf("unmounts after Stop = %d, want 2", got)
	}
	if err := vr.Remove(ctx, id); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got := countCalls(prov.calls, "detach "); got != 2 {
		t.Errorf("detaches = %d, want 2 (released once)", got)
	}
	if !reflect.DeepEqual(inner.stopped, []string{id}) || !reflect.DeepEqual(inner.removed, []string{id}) {
		t.Errorf("inner stop/remove = %v/%v", inner.stopped, inner.removed)
	}

	p, err := vr.RunInteractive(ctx, volumeSpec())
	if err != nil {
		t.Fatalf("RunInteractive: %v", err)
	}
	if err := vr.Remove(ctx, p.ContainerID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got := countCalls(prov.calls, "detach "); got != 4 {
		t.Errorf("detaches = %d, want 4", got)
	}
}

func TestVolumeRuntimePassesSpecsWithoutVolumes(t *testing.T) {
	vr, inner, prov, _ := newTestVolumeRuntime(t)
	spec := &ContainerSpec{Name: "plain", Image: "registry.example.com/p:1"}
	if _, err := vr.Run(context.Background(), spec); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if inner.specs[0] != spec || len(prov.calls) != 0 {
		t.Errorf("a spec without volumes was not passed through untouched (calls %v)", prov.calls)
	}
}

func rawSpec(class string) *ContainerSpec {
	return &ContainerSpec{Name: "nbd", Image: "registry.example.com/nbd:1", PrivilegeClass: class,
		Volumes: []VolumeClaim{
			{Name: "root", SizeBytes: 1 << 30, Target: "/dev/vol/root"},
			{Name: "seed", SizeBytes: 1 << 20, Target: "/dev/vol/seed", ReadOnly: true},
		}}
}

// A raw claim outside the broker class is refused before the provider or the
// runtime sees it.
func TestVolumeRuntimeRefusesRawClaimsOutsideBroker(t *testing.T) {
	vr, inner, prov, _ := newTestVolumeRuntime(t)
	if _, err := vr.Run(context.Background(), rawSpec("")); !errors.Is(err, ErrDevicePassthroughDenied) {
		t.Errorf("Run(raw, ordinary class) = %v, want ErrDevicePassthroughDenied", err)
	}
	if len(inner.specs) != 0 || len(prov.calls) != 0 {
		t.Errorf("a refused raw claim reached the provider or runtime")
	}
}

// A broker spec's raw claims are attached and handed to the runtime as
// devices at their targets, and the resolved spec validates.
func TestVolumeRuntimePassesRawClaimsToBroker(t *testing.T) {
	vr, inner, prov, _ := newTestVolumeRuntime(t)
	id, err := vr.Run(context.Background(), rawSpec(PrivilegeClassBroker))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := countCalls(prov.calls, "mount "); got != 0 {
		t.Errorf("raw volumes were mounted: %v", prov.calls)
	}
	vols := vr.Attached(id)
	if len(vols) != 2 {
		t.Fatalf("Attached = %d volumes, want 2", len(vols))
	}
	ran := inner.specs[0]
	want := []ContainerDevice{
		{HostPath: vols[0].DevicePath, ContainerPath: "/dev/vol/root", Permissions: "rw"},
		{HostPath: vols[1].DevicePath, ContainerPath: "/dev/vol/seed", Permissions: "r"},
	}
	if !reflect.DeepEqual(ran.Devices, want) || len(ran.Mounts) != 0 {
		t.Errorf("devices = %+v, mounts = %+v; want devices %+v", ran.Devices, ran.Mounts, want)
	}
	if err := ran.Validate(); err != nil {
		t.Errorf("resolved broker spec: Validate = %v", err)
	}
}

// A runtime that is not a VolumeRuntime cannot honour volumes, so a spec that
// still carries them is invalid rather than launched without its storage.
func TestContainerSpecValidateRefusesUnresolvedVolumes(t *testing.T) {
	spec := volumeSpec()
	if err := spec.Validate(); !errors.Is(err, ErrVolumeUnsupported) {
		t.Errorf("Validate = %v, want ErrVolumeUnsupported", err)
	}
	spec.Volumes = nil
	if err := spec.Validate(); err != nil {
		t.Errorf("Validate without volumes = %v", err)
	}
}

func wrapInVolumeRuntime(t *testing.T, inner ContainerRuntime) *VolumeRuntime {
	t.Helper()
	att, err := NewVolumeAttacher(newFakeVolumeProvider(), "node-1", t.TempDir())
	if err != nil {
		t.Fatalf("NewVolumeAttacher: %v", err)
	}
	vr, err := NewVolumeRuntime(inner, att)
	if err != nil {
		t.Fatalf("NewVolumeRuntime: %v", err)
	}
	return vr
}

func TestRuntimeAsWalksTheWrapperChain(t *testing.T) {
	inner := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	vr := wrapInVolumeRuntime(t, inner)
	if got, ok := RuntimeAs[pinVerifyingRuntime](vr); !ok || got != pinVerifyingRuntime(inner) {
		t.Errorf("RuntimeAs[pinVerifyingRuntime] = %v, %v; want the inner runtime", got, ok)
	}
	if _, ok := RuntimeAs[ImageLister](vr); ok {
		t.Error("RuntimeAs[ImageLister] found a capability neither runtime has")
	}
	if got, ok := RuntimeAs[*VolumeRuntime](vr); !ok || got != vr {
		t.Errorf("RuntimeAs[*VolumeRuntime] = %v, %v; want the wrapper itself", got, ok)
	}
	if _, ok := RuntimeAs[ImageLister](nil); ok {
		t.Error("RuntimeAs over nil reported a capability")
	}
}

func TestVolumeRuntimeKeepsTrustCapabilities(t *testing.T) {
	pinning := wrapInVolumeRuntime(t, &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}})
	if got := runtimeTrustCapabilities(pinning); got != (TrustCapabilities{DigestPinning: true}) {
		t.Errorf("pinning runtime behind the wrapper: %+v, want digest pinning", got)
	}
	attesting := &attestingContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	if got := runtimeTrustCapabilities(wrapInVolumeRuntime(t, attesting)); got != attesting.TrustCapabilities() {
		t.Errorf("attesting runtime behind the wrapper: %+v, want %+v", got, attesting.TrustCapabilities())
	}
}

// A container that exited under --rm is already gone: its volumes are still
// released, the not-found error is kept, and a release failure is returned
// alone so a caller treating not-found as success still sees it.
func TestVolumeRuntimeReleasesAfterContainerAlreadyGone(t *testing.T) {
	ctx := context.Background()
	vr, inner, prov, _ := newTestVolumeRuntime(t)
	id, err := vr.Run(ctx, volumeSpec())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	inner.removeErr = &ContainerNotFoundError{ContainerID: id}
	var notFound *ContainerNotFoundError
	if err := vr.Remove(ctx, id); !errors.As(err, &notFound) {
		t.Errorf("Remove = %v, want the not-found error", err)
	}
	if got := countCalls(prov.calls, "detach "); got != 2 {
		t.Errorf("detaches = %d, want 2 (calls %v)", got, prov.calls)
	}
	if got := vr.Attached(id); len(got) != 0 {
		t.Errorf("Attached = %v, want none", got)
	}

	p, err := vr.RunInteractive(ctx, volumeSpec())
	if err != nil {
		t.Fatalf("RunInteractive: %v", err)
	}
	inner.stopErr = &ContainerNotFoundError{ContainerID: p.ContainerID}
	if err := vr.Stop(ctx, p.ContainerID); !errors.As(err, &notFound) {
		t.Errorf("Stop = %v, want the not-found error", err)
	}
	if got := countCalls(prov.calls, "detach "); got != 4 {
		t.Errorf("detaches = %d, want 4", got)
	}
	if got := vr.Attached(p.ContainerID); len(got) != 0 {
		t.Errorf("Attached = %v, want none", got)
	}

	spec := volumeSpec()
	spec.Name = "third"
	id, err = vr.Run(ctx, spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	busy := errors.New("busy")
	inner.removeErr = &ContainerNotFoundError{ContainerID: id}
	prov.failOn["detach data"] = busy
	err = vr.Remove(ctx, id)
	if !errors.Is(err, busy) || errors.As(err, &notFound) {
		t.Errorf("Remove = %v, want the release failure alone", err)
	}
}

func TestVolumeRuntimeRetriesAFailedRelease(t *testing.T) {
	ctx := context.Background()
	vr, _, prov, _ := newTestVolumeRuntime(t)
	id, err := vr.Run(ctx, volumeSpec())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	busy := errors.New("busy")
	prov.failOn["unmount data"] = busy
	if err := vr.Stop(ctx, id); !errors.Is(err, busy) {
		t.Fatalf("Stop = %v, want busy", err)
	}
	if held := vr.Attached(id); len(held) != 1 || held[0].VolumeID != "data" {
		t.Fatalf("Attached after a failed release = %+v, want only data", held)
	}
	delete(prov.failOn, "unmount data")
	if err := vr.Remove(ctx, id); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got := countCalls(prov.calls, "unmount data"); got != 2 {
		t.Errorf("unmount data = %d, want 2", got)
	}
	if got := countCalls(prov.calls, "detach logs"); got != 1 {
		t.Errorf("detach logs = %d, want 1", got)
	}
	if held := vr.Attached(id); len(held) != 0 {
		t.Errorf("Attached = %+v, want none", held)
	}
}

// gateUnmountProvider holds the first Unmount until the gate opens.
type gateUnmountProvider struct {
	*fakeVolumeProvider
	entered chan struct{}
	gate    chan struct{}
}

func (p gateUnmountProvider) Unmount(ctx context.Context, id, host string) error {
	select {
	case p.entered <- struct{}{}:
	default:
	}
	<-p.gate
	return p.fakeVolumeProvider.Unmount(ctx, id, host)
}

func TestVolumeRuntimeConcurrentTeardownReleasesOnce(t *testing.T) {
	ctx := context.Background()
	prov := newFakeVolumeProvider()
	gp := gateUnmountProvider{prov, make(chan struct{}, 1), make(chan struct{})}
	att, err := NewVolumeAttacher(gp, "node-1", t.TempDir())
	if err != nil {
		t.Fatalf("NewVolumeAttacher: %v", err)
	}
	vr, err := NewVolumeRuntime(&launchRecorder{}, att)
	if err != nil {
		t.Fatalf("NewVolumeRuntime: %v", err)
	}
	id, err := vr.Run(ctx, volumeSpec())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = vr.Stop(ctx, id) }()
	go func() { defer wg.Done(); _ = vr.Remove(ctx, id) }()
	<-gp.entered
	close(gp.gate)
	wg.Wait()
	if got := countCalls(prov.calls, "unmount "); got != 2 {
		t.Errorf("unmounts = %d, want 2 (calls %v)", got, prov.calls)
	}
	if got := countCalls(prov.calls, "detach "); got != 2 {
		t.Errorf("detaches = %d, want 2 (calls %v)", got, prov.calls)
	}
}

func TestVolumeRuntimeRollbackSurvivesCancelledLaunch(t *testing.T) {
	vr, inner, prov, _ := newTestVolumeRuntime(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inner.onRun = cancel
	inner.runErr = context.Canceled
	_, err := vr.Run(ctx, volumeSpec())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if strings.Contains(err.Error(), "release volumes after failed start") {
		t.Errorf("the rollback failed: %v", err)
	}
	if got := countCalls(prov.calls, "unmount "); got != 2 {
		t.Errorf("unmounts = %d, want 2 (calls %v)", got, prov.calls)
	}
	if got := countCalls(prov.calls, "detach "); got != 2 {
		t.Errorf("detaches = %d, want 2 (calls %v)", got, prov.calls)
	}
	if len(vr.pending) != 0 {
		t.Errorf("pending = %+v, want none", vr.pending)
	}
}

func TestVolumeRuntimeRetriesPendingRollback(t *testing.T) {
	ctx := context.Background()
	vr, inner, prov, _ := newTestVolumeRuntime(t)
	inner.runErr = errors.New("boom")
	prov.failOn["detach data"] = errors.New("busy")
	if _, err := vr.Run(ctx, volumeSpec()); err == nil {
		t.Fatal("Run = nil error, want the runtime's")
	}
	if len(vr.pending) != 1 || vr.pending[0].VolumeID != "data" {
		t.Fatalf("pending = %+v, want data", vr.pending)
	}
	delete(prov.failOn, "detach data")
	inner.runErr = nil
	if _, err := vr.Run(ctx, volumeSpec()); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if len(vr.pending) != 0 {
		t.Errorf("pending = %+v, want none", vr.pending)
	}
	if got := countCalls(prov.calls, "detach data"); got != 2 {
		t.Errorf("detach data = %d, want 2 (calls %v)", got, prov.calls)
	}
}

// dataSpec is a second container claiming volumeSpec's "data" volume.
func dataSpec(name string) *ContainerSpec {
	return &ContainerSpec{
		Name:    name,
		Image:   "registry.example.com/other:1",
		Volumes: []VolumeClaim{{Name: "data", SizeBytes: 1 << 30, FSType: "ext4", Target: "/data"}},
	}
}

func TestVolumeRuntimeRefusesAVolumeAnotherContainerHolds(t *testing.T) {
	ctx := context.Background()
	vr, _, prov, _ := newTestVolumeRuntime(t)
	id, err := vr.Run(ctx, volumeSpec())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	attaches, detaches := countCalls(prov.calls, "attach "), countCalls(prov.calls, "detach ")
	if _, err := vr.Run(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("second Run = %v, want ErrVolumeInUse", err)
	}
	if _, err := vr.RunInteractive(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("second RunInteractive = %v, want ErrVolumeInUse", err)
	}
	if a, d := countCalls(prov.calls, "attach "), countCalls(prov.calls, "detach "); a != attaches || d != detaches {
		t.Errorf("attach/detach = %d/%d, want %d/%d unchanged (calls %v)", a, d, attaches, detaches, prov.calls)
	}
	if err := vr.Remove(ctx, id); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := vr.Run(ctx, dataSpec("b")); err != nil {
		t.Fatalf("Run after the owner's Remove: %v", err)
	}
}

// TestVolumeRuntimeMovesAFailedReleaseOfAGoneContainerToPending: once Remove
// has removed the container nothing tears it down again, so a release that
// fails then is retried from pending, not kept on the container's record.
func TestVolumeRuntimeMovesAFailedReleaseOfAGoneContainerToPending(t *testing.T) {
	ctx := context.Background()
	vr, _, prov, staging := newTestVolumeRuntime(t)
	id, err := vr.Run(ctx, dataSpec("a"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	boom := errors.New("detach failed")
	prov.failOn["detach data"] = boom
	if err := vr.Remove(ctx, id); !errors.Is(err, boom) {
		t.Fatalf("Remove = %v, want the detach error", err)
	}
	if got := vr.Attached(id); len(got) != 0 {
		t.Errorf("Attached(%s) = %+v, want none: the container is gone", id, got)
	}
	if _, err := vr.Run(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("Run while the release is pending = %v, want ErrVolumeInUse", err)
	}

	delete(prov.failOn, "detach data")
	if err := vr.RetryPendingReleases(ctx); err != nil {
		t.Fatalf("RetryPendingReleases: %v", err)
	}
	if n := len(prov.calls); n == 0 || prov.calls[n-1] != "detach data" {
		t.Fatalf("calls = %v, want them to end with detach data", prov.calls)
	}
	for _, v := range readStateFile(t, staging).Volumes {
		if v.Claim.Name == "data" {
			t.Fatalf("state still lists data: %+v", v)
		}
	}
	if _, err := vr.Run(ctx, dataSpec("b")); err != nil {
		t.Fatalf("Run after the retry: %v", err)
	}
}

func TestVolumeRuntimeFailedLaunchFreesOrKeepsItsVolumes(t *testing.T) {
	ctx := context.Background()
	vr, inner, prov, _ := newTestVolumeRuntime(t)

	// A launch that fails in the inner Run releases its volumes and frees
	// their names.
	inner.runErr = errors.New("boom")
	if _, err := vr.Run(ctx, volumeSpec()); err == nil {
		t.Fatal("Run = nil error, want the runtime's")
	}
	inner.runErr = nil
	id, err := vr.Run(ctx, dataSpec("b"))
	if err != nil {
		t.Fatalf("Run after a failed launch: %v", err)
	}
	if err := vr.Remove(ctx, id); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	// One whose rollback left "data" pending keeps it reserved until
	// retryPending releases it; "logs" is freed.
	inner.runErr = errors.New("boom")
	prov.failOn["detach data"] = errors.New("busy")
	if _, err := vr.Run(ctx, volumeSpec()); err == nil {
		t.Fatal("Run = nil error, want the runtime's")
	}
	inner.runErr = nil
	vr.mu.Lock()
	_, dataOwned := vr.owned["data"]
	_, logsOwned := vr.owned["logs"]
	vr.mu.Unlock()
	if !dataOwned || logsOwned {
		t.Fatalf("owned data/logs = %v/%v, want true/false", dataOwned, logsOwned)
	}
	if _, err := vr.Run(ctx, dataSpec("c")); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("Run while data is pending = %v, want ErrVolumeInUse", err)
	}
	delete(prov.failOn, "detach data")
	if _, err := vr.Run(ctx, dataSpec("c")); err != nil {
		t.Fatalf("Run once pending is released: %v", err)
	}
}

func TestVolumeRuntimeReleaseContainerByName(t *testing.T) {
	ctx := context.Background()
	vr, _, prov, _ := newTestVolumeRuntime(t)
	p, err := vr.RunInteractive(ctx, volumeSpec())
	if err != nil {
		t.Fatalf("RunInteractive: %v", err)
	}
	if err := vr.ReleaseContainer(ctx, "unknown", p.ContainerID); err != nil {
		t.Fatalf("ReleaseContainer: %v", err)
	}
	if got := countCalls(prov.calls, "detach "); got != 2 {
		t.Fatalf("detaches = %d, want 2 (calls %v)", got, prov.calls)
	}
	if got := vr.Attached(p.ContainerID); len(got) != 0 {
		t.Errorf("Attached = %+v, want none", got)
	}

	// A Run record is released by Remove under the name as well as the ID.
	spec := volumeSpec()
	id, err := vr.Run(ctx, spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := vr.Remove(ctx, spec.Name); err != nil {
		t.Fatalf("Remove(name): %v", err)
	}
	if got := countCalls(prov.calls, "detach "); got != 4 {
		t.Fatalf("detaches = %d, want 4 (calls %v)", got, prov.calls)
	}
	if got := vr.Attached(id); len(got) != 0 {
		t.Errorf("Attached(id) = %+v, want none", got)
	}
	if _, err := vr.Run(ctx, spec); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := vr.Remove(ctx, id); err != nil {
		t.Fatalf("Remove(id): %v", err)
	}
	if got := countCalls(prov.calls, "detach "); got != 6 {
		t.Fatalf("detaches = %d, want 6 (calls %v)", got, prov.calls)
	}
}

func readStateFile(t *testing.T, staging string) volumeState {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(staging, VolumeStateFile))
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var st volumeState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("decode state file: %v", err)
	}
	return st
}

func TestVolumeRuntimeRecoversAttachmentsAfterRestart(t *testing.T) {
	ctx := context.Background()
	vr, inner, prov, staging := newTestVolumeRuntime(t)
	if _, err := vr.Run(ctx, volumeSpec()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if st := readStateFile(t, staging); len(st.Volumes) != 2 || st.Volumes[0].Claim.Name != "data" || st.Volumes[1].Claim.Name != "logs" {
		t.Fatalf("state = %+v, want data and logs", st)
	}

	if err := vr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	restarted, err := NewVolumeRuntime(inner, vr.Attacher())
	if err != nil {
		t.Fatalf("NewVolumeRuntime after restart: %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if _, err := restarted.Run(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("Run of a recovered volume = %v, want ErrVolumeInUse", err)
	}
	unmounts, detaches := countCalls(prov.calls, "unmount "), countCalls(prov.calls, "detach ")
	if err := restarted.ReleaseRecovered(ctx); err != nil {
		t.Fatalf("ReleaseRecovered: %v", err)
	}
	if u, d := countCalls(prov.calls, "unmount ")-unmounts, countCalls(prov.calls, "detach ")-detaches; u != 2 || d != 2 {
		t.Fatalf("unmounts/detaches = %d/%d, want 2/2 (calls %v)", u, d, prov.calls)
	}
	id, err := restarted.Run(ctx, dataSpec("b"))
	if err != nil {
		t.Fatalf("Run after ReleaseRecovered: %v", err)
	}
	if err := restarted.Remove(ctx, id); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if st := readStateFile(t, staging); len(st.Volumes) != 0 {
		t.Errorf("state = %+v, want no volumes", st)
	}
}

// restartAndAdopt closes vr and starts a new runtime on its attacher, then
// adopts the recovered volumes.
func restartAndAdopt(t *testing.T, vr *VolumeRuntime, inner ContainerRuntime) *VolumeRuntime {
	t.Helper()
	if err := vr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	restarted, err := NewVolumeRuntime(inner, vr.Attacher())
	if err != nil {
		t.Fatalf("NewVolumeRuntime after restart: %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	restarted.AdoptRecovered()
	return restarted
}

// A restarted runtime adopts the volumes of a container that kept running, by
// its name, and releases them when that container is removed, also when the
// inner runtime no longer finds it.
func TestVolumeRuntimeAdoptsRecoveredVolumesByContainerName(t *testing.T) {
	for _, tc := range []struct {
		name      string
		removeErr error
	}{
		{name: "removed"},
		{name: "already gone", removeErr: &ContainerNotFoundError{ContainerID: "svc"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			vr, inner, prov, staging := newTestVolumeRuntime(t)
			if _, err := vr.Run(ctx, volumeSpec()); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if st := readStateFile(t, staging); st.Holders["data"] != "svc" || st.Holders["logs"] != "svc" {
				t.Fatalf("holders = %v, want both volumes held by svc", st.Holders)
			}
			unmounts, detaches := countCalls(prov.calls, "unmount "), countCalls(prov.calls, "detach ")
			restarted := restartAndAdopt(t, vr, inner)
			if u, d := countCalls(prov.calls, "unmount ")-unmounts, countCalls(prov.calls, "detach ")-detaches; u != 0 || d != 0 {
				t.Fatalf("adoption unmounted/detached %d/%d, want none (calls %v)", u, d, prov.calls)
			}
			got := restarted.Attached("svc")
			if len(got) != 2 || got[0].Claim.Name != "data" || got[1].Claim.Name != "logs" {
				t.Fatalf("Attached(svc) = %+v, want data and logs", got)
			}
			if _, err := restarted.Run(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
				t.Fatalf("Run by another container = %v, want ErrVolumeInUse", err)
			}

			inner.removeErr = tc.removeErr
			err := restarted.Remove(ctx, "svc")
			if tc.removeErr == nil && err != nil {
				t.Fatalf("Remove: %v", err)
			}
			var notFound *ContainerNotFoundError
			if tc.removeErr != nil && !errors.As(err, &notFound) {
				t.Fatalf("Remove = %v, want the not-found error", err)
			}
			inner.removeErr = nil
			if u, d := countCalls(prov.calls, "unmount ")-unmounts, countCalls(prov.calls, "detach ")-detaches; u != 2 || d != 2 {
				t.Fatalf("unmounts/detaches = %d/%d, want 2/2 (calls %v)", u, d, prov.calls)
			}
			if st := readStateFile(t, staging); len(st.Volumes) != 0 || len(st.Holders) != 0 {
				t.Errorf("state = %+v, want no volumes and no holders", st)
			}
			if got := restarted.Attached("svc"); len(got) != 0 {
				t.Errorf("Attached(svc) after Remove = %+v", got)
			}
			if _, err := restarted.Run(ctx, dataSpec("b")); err != nil {
				t.Fatalf("Run after Remove: %v", err)
			}
		})
	}
}

// Removing one adopted container releases its volume and leaves the other's.
func TestVolumeRuntimeAdoptedContainersReleaseSeparately(t *testing.T) {
	ctx := context.Background()
	vr, inner, prov, staging := newTestVolumeRuntime(t)
	if _, err := vr.Run(ctx, dataSpec("a")); err != nil {
		t.Fatalf("Run a: %v", err)
	}
	other := &ContainerSpec{
		Name:    "b",
		Image:   "registry.example.com/other:1",
		Volumes: []VolumeClaim{{Name: "cache", SizeBytes: 1 << 20, FSType: "ext4", Target: "/cache"}},
	}
	if _, err := vr.Run(ctx, other); err != nil {
		t.Fatalf("Run b: %v", err)
	}
	restarted := restartAndAdopt(t, vr, inner)
	if err := restarted.Remove(ctx, "a"); err != nil {
		t.Fatalf("Remove a: %v", err)
	}
	if got := countCalls(prov.calls, "detach "); got != 1 {
		t.Fatalf("detaches = %d, want 1 (calls %v)", got, prov.calls)
	}
	if got := restarted.Attached("b"); len(got) != 1 || got[0].Claim.Name != "cache" {
		t.Fatalf("Attached(b) = %+v, want cache", got)
	}
	st := readStateFile(t, staging)
	if len(st.Volumes) != 1 || st.Volumes[0].Claim.Name != "cache" || len(st.Holders) != 1 || st.Holders["cache"] != "b" {
		t.Fatalf("state = %+v, want cache held by b", st)
	}
	if _, err := restarted.Run(ctx, dataSpec("c")); err != nil {
		t.Fatalf("Run of the released volume: %v", err)
	}
}

// A state file written before holders were recorded loads: nothing is
// adopted, the volumes stay owned, and ReleaseRecovered releases them.
func TestVolumeRuntimeAdoptsNothingWithoutHolders(t *testing.T) {
	ctx := context.Background()
	vr, inner, prov, staging := newTestVolumeRuntime(t)
	if _, err := vr.Run(ctx, volumeSpec()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	statePath := filepath.Join(staging, VolumeStateFile)
	var raw map[string]json.RawMessage
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["holders"]; !ok {
		t.Fatalf("state file has no holders key: %s", data)
	}
	delete(raw, "holders")
	data, err = json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := restartAndAdopt(t, vr, inner)
	if got := restarted.Attached("svc"); len(got) != 0 {
		t.Fatalf("Attached(svc) = %+v, want nothing adopted", got)
	}
	if _, err := restarted.Run(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("Run of a recovered volume = %v, want ErrVolumeInUse", err)
	}
	detaches := countCalls(prov.calls, "detach ")
	if err := restarted.ReleaseRecovered(ctx); err != nil {
		t.Fatalf("ReleaseRecovered: %v", err)
	}
	if d := countCalls(prov.calls, "detach ") - detaches; d != 2 {
		t.Fatalf("detaches = %d, want 2 (calls %v)", d, prov.calls)
	}
	if st := readStateFile(t, staging); len(st.Volumes) != 0 {
		t.Errorf("state = %+v, want no volumes", st)
	}
}

// ReleaseRecovered after AdoptRecovered leaves the adopted volumes attached.
func TestVolumeRuntimeReleaseRecoveredSkipsAdopted(t *testing.T) {
	ctx := context.Background()
	vr, inner, prov, staging := newTestVolumeRuntime(t)
	if _, err := vr.Run(ctx, volumeSpec()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	restarted := restartAndAdopt(t, vr, inner)
	calls := len(prov.calls)
	if err := restarted.ReleaseRecovered(ctx); err != nil {
		t.Fatalf("ReleaseRecovered: %v", err)
	}
	if len(prov.calls) != calls {
		t.Fatalf("ReleaseRecovered made provider calls %v", prov.calls[calls:])
	}
	if got := restarted.Attached("svc"); len(got) != 2 {
		t.Fatalf("Attached(svc) = %+v, want both volumes", got)
	}
	if st := readStateFile(t, staging); len(st.Volumes) != 2 {
		t.Fatalf("state = %+v, want both volumes", st)
	}
}

// TestVolumeRuntimeJournalsEachAttachment: each volume reaches the state file
// around its Attach, not after the whole batch, so a node killed part way
// through a multi-volume launch recovers and releases what it had attached.
func TestVolumeRuntimeJournalsEachAttachment(t *testing.T) {
	for _, tc := range []struct {
		name     string
		snapshot string // the call the kill happens at
		attached bool   // whether data was attached by then
	}{
		{name: "killed while provisioning the next claim", snapshot: "provision logs", attached: true},
		{name: "killed before Attach", snapshot: "attach data", attached: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			vr, inner, prov, staging := newTestVolumeRuntime(t)
			statePath := filepath.Join(staging, VolumeStateFile)
			var snap []byte
			var snapErr error
			prov.onCall = func(key string) {
				if key == tc.snapshot && snap == nil {
					snap, snapErr = os.ReadFile(statePath)
				}
			}
			boom := errors.New("provision failed")
			prov.failOn["provision logs"] = boom
			if _, err := vr.Run(ctx, volumeSpec()); !errors.Is(err, boom) {
				t.Fatalf("Run = %v, want the provision error", err)
			}
			prov.onCall = nil
			if snapErr != nil || snap == nil {
				t.Fatalf("snapshot at %q: %v (taken %t)", tc.snapshot, snapErr, snap != nil)
			}
			var st volumeState
			if err := json.Unmarshal(snap, &st); err != nil {
				t.Fatalf("decode snapshot: %v", err)
			}
			if len(st.Volumes) != 1 || st.Volumes[0].Claim.Name != "data" || st.Volumes[0].VolumeID != "data" ||
				st.Volumes[0].HostPath != filepath.Join(staging, "data") {
				t.Fatalf("state at %q = %+v, want data with its volume id and mount target", tc.snapshot, st)
			}
			if got := readStateFile(t, staging); len(got.Volumes) != 0 {
				t.Fatalf("state after the failed launch = %+v, want none", got)
			}

			// The kill: the rollback never ran, so the snapshot is what the
			// node left behind.
			if err := os.WriteFile(statePath, snap, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := vr.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			restarted, err := NewVolumeRuntime(inner, vr.Attacher())
			if err != nil {
				t.Fatalf("NewVolumeRuntime after the kill: %v", err)
			}
			t.Cleanup(func() { _ = restarted.Close() })
			if _, err := restarted.Run(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
				t.Fatalf("Run of a journaled volume = %v, want ErrVolumeInUse", err)
			}
			if !tc.attached {
				prov.failOn["detach data"] = ErrVolumeNotAttached
			}
			n := len(prov.calls)
			if err := restarted.ReleaseRecovered(ctx); err != nil {
				t.Fatalf("ReleaseRecovered: %v", err)
			}
			if got, want := prov.calls[n:], []string{"unmount data", "detach data"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("recovery calls = %v, want %v", got, want)
			}
			delete(prov.failOn, "detach data")
			delete(prov.failOn, "provision logs")
			if _, err := restarted.Run(ctx, dataSpec("b")); err != nil {
				t.Fatalf("Run after recovery: %v", err)
			}
		})
	}
}

// The promotion of a replicated volume reaches the state file before
// Promote runs, so a node killed during Promote demotes it on recovery.
func TestVolumeRuntimeJournalsThePromotion(t *testing.T) {
	vr, _, prov, staging := newReplicatedVolumeRuntime(t)
	var seen []AttachedVolume
	prov.onCall = func(key string) {
		if key == "promote data" && seen == nil {
			seen = readStateFile(t, staging).Volumes
		}
	}
	if _, err := vr.Run(context.Background(), dataSpec("a")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	prov.onCall = nil
	if len(seen) != 1 || seen[0].Claim.Name != "data" || !seen[0].Promoted {
		t.Fatalf("state during promote = %+v, want data promoted", seen)
	}
}

func TestVolumeRuntimeDemotesARecoveredPromotedVolume(t *testing.T) {
	ctx := context.Background()
	vr, inner, prov, staging := newReplicatedVolumeRuntime(t)
	if _, err := vr.Run(ctx, dataSpec("a")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if st := readStateFile(t, staging); len(st.Volumes) != 1 || !st.Volumes[0].Promoted {
		t.Fatalf("state = %+v, want data promoted", st)
	}
	if err := vr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	restarted, err := NewVolumeRuntime(inner, vr.Attacher())
	if err != nil {
		t.Fatalf("NewVolumeRuntime after restart: %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	n := len(prov.calls)
	if err := restarted.ReleaseRecovered(ctx); err != nil {
		t.Fatalf("ReleaseRecovered: %v", err)
	}
	if got, want := prov.calls[n:], []string{"unmount data", "demote data", "detach data"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("recovery calls = %v, want %v", got, want)
	}
}

func TestVolumeRuntimeRetriesAFailedDemote(t *testing.T) {
	ctx := context.Background()
	vr, _, prov, staging := newReplicatedVolumeRuntime(t)
	id, err := vr.Run(ctx, dataSpec("a"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	busy := errors.New("device busy")
	prov.failOn["demote data"] = busy
	if err := vr.Remove(ctx, id); !errors.Is(err, busy) {
		t.Fatalf("Remove = %v, want the demote error", err)
	}
	vr.mu.Lock()
	pending := slices.Clone(vr.pending)
	vr.mu.Unlock()
	if len(pending) != 1 || !pending[0].Promoted || pending[0].HostPath != "" {
		t.Fatalf("pending = %+v, want data promoted and unmounted", pending)
	}
	if st := readStateFile(t, staging); len(st.Volumes) != 1 || !st.Volumes[0].Promoted {
		t.Fatalf("state = %+v, want data still promoted", st)
	}
	if callIndex(prov.calls, "detach data") >= 0 {
		t.Fatalf("calls = %v, want no detach of a primary", prov.calls)
	}
	delete(prov.failOn, "demote data")
	n := len(prov.calls)
	if err := vr.RetryPendingReleases(ctx); err != nil {
		t.Fatalf("RetryPendingReleases: %v", err)
	}
	if got, want := prov.calls[n:], []string{"demote data", "detach data"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("retry calls = %v, want %v", got, want)
	}
	if _, err := vr.Run(ctx, dataSpec("b")); err != nil {
		t.Fatalf("Run after the retry: %v", err)
	}
}

func TestNewVolumeRuntimeRefusesAMalformedStateFile(t *testing.T) {
	staging := t.TempDir()
	if err := os.WriteFile(filepath.Join(staging, VolumeStateFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	att, err := NewVolumeAttacher(newFakeVolumeProvider(), "node-1", staging)
	if err != nil {
		t.Fatalf("NewVolumeAttacher: %v", err)
	}
	if _, err := NewVolumeRuntime(&launchRecorder{}, att); err == nil {
		t.Fatal("NewVolumeRuntime = nil error, want the state file's")
	}
}

// TestNewVolumeRuntimeRefusesALockedStagingDir: one runtime at a time owns a
// staging dir's attachment state.
func TestNewVolumeRuntimeRefusesALockedStagingDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the staging dir lock is a Linux flock")
	}
	first, _, _, _ := newTestVolumeRuntime(t)
	second, err := NewVolumeRuntime(&launchRecorder{}, first.Attacher())
	if !errors.Is(err, ErrVolumeStateLocked) || second != nil {
		t.Fatalf("second NewVolumeRuntime = %v, %v; want nil, ErrVolumeStateLocked", second, err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	third, err := NewVolumeRuntime(&launchRecorder{}, first.Attacher())
	if err != nil {
		t.Fatalf("NewVolumeRuntime after Close: %v", err)
	}
	if err := third.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// newLockedVolumeRuntime builds a runtime over prov with its own staging dir
// (or staging, when set) and the host-wide volume locks under locks.
func newLockedVolumeRuntime(t *testing.T, prov *fakeVolumeProvider, staging, locks string) (*VolumeRuntime, error) {
	t.Helper()
	if staging == "" {
		staging = t.TempDir()
	}
	att, err := NewVolumeAttacher(prov, "node-1", staging)
	if err != nil {
		t.Fatalf("NewVolumeAttacher: %v", err)
	}
	vr, err := NewVolumeRuntime(&launchRecorder{}, att, WithVolumeLockDir(locks))
	if vr != nil {
		t.Cleanup(func() { _ = vr.Close() })
	}
	return vr, err
}

// Two runtimes with their own staging dirs over one backing provider never
// own one volume at once, while distinct volumes stay independent.
func TestVolumeRuntimeRefusesAVolumeAnotherRuntimeHolds(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the volume lock is a Linux flock")
	}
	ctx := context.Background()
	prov := newFakeVolumeProvider()
	locks := t.TempDir()
	a, err := newLockedVolumeRuntime(t, prov, "", locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime a: %v", err)
	}
	b, err := newLockedVolumeRuntime(t, prov, "", locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime b: %v", err)
	}
	id, err := a.Run(ctx, dataSpec("a"))
	if err != nil {
		t.Fatalf("a.Run: %v", err)
	}
	attaches := countCalls(prov.calls, "attach data")
	if _, err := b.Run(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("b.Run of a volume a holds = %v, want ErrVolumeInUse", err)
	}
	if got := countCalls(prov.calls, "attach data"); got != attaches {
		t.Fatalf("attach data calls = %d, want %d (calls %v)", got, attaches, prov.calls)
	}
	other := dataSpec("b-other")
	other.Volumes = []VolumeClaim{{Name: "other", SizeBytes: 1 << 30, FSType: "ext4", Target: "/data"}}
	if _, err := b.Run(ctx, other); err != nil {
		t.Fatalf("b.Run of another volume: %v", err)
	}
	if err := a.Remove(ctx, id); err != nil {
		t.Fatalf("a.Remove: %v", err)
	}
	if _, err := b.Run(ctx, dataSpec("b2")); err != nil {
		t.Fatalf("b.Run once a released data: %v", err)
	}
}

// A runtime that died after reserving a volume but before journaling its
// attachment leaves an owner marker its state file does not name. Its restart
// drops that marker, so the volume does not stay in use forever; a marker of
// another owner is left alone.
func TestVolumeRuntimeRestartDropsUnjournaledOwnerMarkers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the volume lock is a Linux flock")
	}
	ctx := context.Background()
	prov := newFakeVolumeProvider()
	locks := t.TempDir()
	staging := t.TempDir()
	self, err := filepath.Abs(filepath.Join(staging, VolumeStateFile))
	if err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(locks, "data.owner")
	theirs := filepath.Join(locks, "other.owner")
	if err := os.WriteFile(mine, []byte(self), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(theirs, []byte("/elsewhere/state"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := newLockedVolumeRuntime(t, prov, staging, locks); err != nil {
		t.Fatalf("NewVolumeRuntime a: %v", err)
	}
	if _, err := os.Stat(mine); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("this runtime's unjournaled marker: stat = %v, want it removed", err)
	}
	if got, err := os.ReadFile(theirs); err != nil || string(got) != "/elsewhere/state" {
		t.Fatalf("another owner's marker = %q, %v; want it untouched", got, err)
	}

	b, err := newLockedVolumeRuntime(t, prov, "", locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime b: %v", err)
	}
	if _, err := b.Run(ctx, dataSpec("b")); err != nil {
		t.Fatalf("b.Run of the freed volume: %v", err)
	}
}

// A restart that recovers a volume another runtime now holds fails closed.
func TestNewVolumeRuntimeRefusesARecoveredVolumeAnotherRuntimeHolds(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the volume lock is a Linux flock")
	}
	ctx := context.Background()
	prov := newFakeVolumeProvider()
	locks := t.TempDir()
	staging := t.TempDir()
	a, err := newLockedVolumeRuntime(t, prov, staging, locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime a: %v", err)
	}
	if _, err := a.Run(ctx, dataSpec("a")); err != nil {
		t.Fatalf("a.Run: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("a.Close: %v", err)
	}
	// An operator, having confirmed a's containers are gone after a died,
	// clears a's ownership marker so another runtime may take the volume.
	if err := os.Remove(filepath.Join(locks, "data.owner")); err != nil {
		t.Fatalf("remove a's ownership marker: %v", err)
	}
	b, err := newLockedVolumeRuntime(t, prov, "", locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime b: %v", err)
	}
	if _, err := b.Run(ctx, dataSpec("b")); err != nil {
		t.Fatalf("b.Run: %v", err)
	}
	restarted, err := newLockedVolumeRuntime(t, prov, staging, locks)
	if !errors.Is(err, ErrVolumeInUse) || restarted != nil {
		t.Fatalf("restart over a volume b holds = %v, %v; want nil, ErrVolumeInUse", restarted, err)
	}
}

// A daemon that dies while its container keeps running loses its flock, but
// not its ownership: another daemon over the same lock dir is still refused.
func TestVolumeRuntimeRefusesAVolumeADeadRuntimeStillOwns(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the volume lock is a Linux flock")
	}
	ctx := context.Background()
	prov := newFakeVolumeProvider()
	locks := t.TempDir()
	a, err := newLockedVolumeRuntime(t, prov, "", locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime a: %v", err)
	}
	if _, err := a.Run(ctx, dataSpec("a")); err != nil {
		t.Fatalf("a.Run: %v", err)
	}
	// a dies; its container, and so its use of data, survives.
	if err := a.Close(); err != nil {
		t.Fatalf("a.Close: %v", err)
	}
	b, err := newLockedVolumeRuntime(t, prov, "", locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime b: %v", err)
	}
	attaches := countCalls(prov.calls, "attach data")
	if _, err := b.Run(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("b.Run of a volume a dead runtime owns = %v; want ErrVolumeInUse", err)
	}
	if got := countCalls(prov.calls, "attach data"); got != attaches {
		t.Fatalf("attach data calls = %d; want %d (no new attach)", got, attaches)
	}
}

// The dead daemon's restart is the recorded owner: it recovers the volume,
// releases it, and only then may another daemon attach it.
func TestVolumeRuntimeOwnerRestartReleasesADeadRuntimesVolume(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the volume lock is a Linux flock")
	}
	ctx := context.Background()
	prov := newFakeVolumeProvider()
	locks := t.TempDir()
	staging := t.TempDir()
	a, err := newLockedVolumeRuntime(t, prov, staging, locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime a: %v", err)
	}
	if _, err := a.Run(ctx, dataSpec("a")); err != nil {
		t.Fatalf("a.Run: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("a.Close: %v", err)
	}
	b, err := newLockedVolumeRuntime(t, prov, "", locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime b: %v", err)
	}
	if _, err := b.Run(ctx, dataSpec("b")); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("b.Run while a owns data = %v; want ErrVolumeInUse", err)
	}
	restarted, err := newLockedVolumeRuntime(t, prov, staging, locks)
	if err != nil {
		t.Fatalf("restart of the owner: %v", err)
	}
	if err := restarted.ReleaseRecovered(ctx); err != nil {
		t.Fatalf("ReleaseRecovered: %v", err)
	}
	if _, err := b.Run(ctx, dataSpec("b")); err != nil {
		t.Fatalf("b.Run after the owner released data: %v", err)
	}
}

// A volume released normally leaves no ownership behind.
func TestVolumeRuntimeReleasedVolumeLeavesNoOwnership(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the volume lock is a Linux flock")
	}
	ctx := context.Background()
	prov := newFakeVolumeProvider()
	locks := t.TempDir()
	a, err := newLockedVolumeRuntime(t, prov, "", locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime a: %v", err)
	}
	id, err := a.Run(ctx, dataSpec("a"))
	if err != nil {
		t.Fatalf("a.Run: %v", err)
	}
	if err := a.Remove(ctx, id); err != nil {
		t.Fatalf("a.Remove: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("a.Close: %v", err)
	}
	b, err := newLockedVolumeRuntime(t, prov, "", locks)
	if err != nil {
		t.Fatalf("NewVolumeRuntime b: %v", err)
	}
	if _, err := b.Run(ctx, dataSpec("b")); err != nil {
		t.Fatalf("b.Run of a released volume: %v", err)
	}
}

// A runtime with an owner refuses a volume launch that does not carry its
// owner label, before any provider call; a launch without volumes passes.
func TestVolumeRuntimeRefusesAVolumeLaunchWithoutTheOwnerLabel(t *testing.T) {
	ctx := context.Background()
	prov := newFakeVolumeProvider()
	att, err := NewVolumeAttacher(prov, "node-1", t.TempDir())
	if err != nil {
		t.Fatalf("NewVolumeAttacher: %v", err)
	}
	vr, err := NewVolumeRuntime(&launchRecorder{}, att, WithVolumeOwner(" /srv/agent "))
	if err != nil {
		t.Fatalf("NewVolumeRuntime: %v", err)
	}
	t.Cleanup(func() { _ = vr.Close() })
	if _, err := vr.Run(ctx, dataSpec("a")); !errors.Is(err, ErrVolumeOwnerLabel) {
		t.Fatalf("Run without a label = %v, want ErrVolumeOwnerLabel", err)
	}
	foreign := dataSpec("a")
	foreign.Labels = map[string]string{ContainerOwnerLabel: "/srv/other"}
	if _, err := vr.Run(ctx, foreign); !errors.Is(err, ErrVolumeOwnerLabel) {
		t.Fatalf("Run with a foreign label = %v, want ErrVolumeOwnerLabel", err)
	}
	if _, err := vr.RunInteractive(ctx, dataSpec("a")); !errors.Is(err, ErrVolumeOwnerLabel) {
		t.Fatalf("RunInteractive without a label = %v, want ErrVolumeOwnerLabel", err)
	}
	if len(prov.calls) != 0 {
		t.Fatalf("provider calls = %v, want none", prov.calls)
	}
	owned := dataSpec("a")
	owned.Labels = map[string]string{ContainerOwnerLabel: "/srv/agent"}
	if _, err := vr.Run(ctx, owned); err != nil {
		t.Fatalf("Run with the owner label: %v", err)
	}
	plain := &ContainerSpec{Name: "plain", Image: "registry.example.com/plain:1"}
	if _, err := vr.Run(ctx, plain); err != nil {
		t.Fatalf("Run without volumes: %v", err)
	}
}

// A failed Attach that will not detach stays journaled and pending, and a
// later retry releases it.
func TestVolumeRuntimeKeepsAFailedAttachThatWillNotRelease(t *testing.T) {
	ctx := context.Background()
	vr, _, prov, staging := newTestVolumeRuntime(t)
	prov.failOn["attach data"] = errors.New("activated, then failed")
	prov.failOn["detach data"] = errors.New("busy")
	if _, err := vr.Run(ctx, dataSpec("a")); err == nil {
		t.Fatal("Run with a failing Attach: err = nil")
	}
	if st := readStateFile(t, staging); len(st.Volumes) != 1 || st.Volumes[0].Claim.Name != "data" || st.Volumes[0].VolumeID != "data" {
		t.Fatalf("state = %+v, want data journaled", st)
	}
	vr.mu.Lock()
	pending := slices.ContainsFunc(vr.pending, func(v AttachedVolume) bool { return v.Claim.Name == "data" })
	vr.mu.Unlock()
	if !pending {
		t.Fatal("data is not pending")
	}
	delete(prov.failOn, "attach data")
	delete(prov.failOn, "detach data")
	if err := vr.RetryPendingReleases(ctx); err != nil {
		t.Fatalf("RetryPendingReleases: %v", err)
	}
	if st := readStateFile(t, staging); len(st.Volumes) != 0 {
		t.Fatalf("state after the retry = %+v, want none", st)
	}
	if _, err := vr.Run(ctx, dataSpec("b")); err != nil {
		t.Fatalf("Run after the retry: %v", err)
	}
}
