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

package rollout

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

const (
	configPath  = "/web/db-url"
	configValue = "postgres://db.acme.internal/web"
)

// versionStore is a parameter store of versions by path. It is the
// ConfigVersions of the tests and counts its reads; a launch looks a version
// up without being counted.
type versionStore struct {
	mu       sync.Mutex
	versions map[string]string
	// fail is the error a read for the named service answers.
	fail  map[string]error
	reads int
}

func (s *versionStore) set(path, version string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.versions == nil {
		s.versions = map[string]string{}
	}
	s.versions[path] = version
}

func (s *versionStore) lookup(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.versions[path]
}

func (s *versionStore) Reads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func (s *versionStore) Version(_ context.Context, svc *serviceplane.Service, path string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if err := s.fail[svc.Name]; err != nil {
		return "", err
	}
	return s.versions[path], nil
}

// configLauncher is the stub launcher that also records, as a node's
// launcher does, the version each parameter reference was launched with.
type configLauncher struct {
	*serviceplanetest.Launcher
	store *versionStore
	// silent records no version.
	silent bool
}

func (l *configLauncher) Launch(ctx context.Context, svc *serviceplane.Service) error {
	svc.Config = nil
	record := func(ref *serviceplane.ParameterRef) {
		if ref == nil || l.silent {
			return
		}
		svc.Config = append(svc.Config, serviceplane.ConfigResolution{
			Kind: orchestration.ConfigSourceParameter, Path: ref.Path, Version: l.store.lookup(ref.Path),
		})
	}
	for _, e := range svc.Manifest.Env {
		if e.ValueFrom != nil {
			record(e.ValueFrom.ParameterRef)
		}
	}
	for _, v := range svc.Manifest.Volumes {
		record(v.Parameters)
	}
	return l.Launcher.Launch(ctx, svc)
}

// switchedAppraisal is an Appraiser whose answer a test changes.
type switchedAppraisal struct {
	mu  sync.Mutex
	err error
}

func (a *switchedAppraisal) answer(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.err = err
}

func (a *switchedAppraisal) Appraise(context.Context, string, string, Slot, *serviceplane.Release) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

// configRig is a plane whose launches record parameter versions, the
// controller that rolls its releases and the reconciler over both.
type configRig struct {
	w        *world
	plane    *serviceplane.Plane
	launcher *configLauncher
	store    *versionStore
	appraise *switchedAppraisal
	r        *ConfigReconciler
}

func newConfigRig(t *testing.T) *configRig {
	t.Helper()
	w := newWorld(t)
	store := &versionStore{}
	store.set(configPath, "v1")
	launcher := &configLauncher{Launcher: w.rt.Launcher, store: store}
	plane := w.rt.PlaneOn(t, launcher)
	appraise := &switchedAppraisal{}
	c := &Controller{
		ID: "node-1", Guard: w.guard, KV: w.kv, Verifier: w.rt.Verifier,
		Strategy: loggedPlaneStrategy(plane, appraise),
	}
	plane.SetRoller(PlaneRoller{Controller: c})
	return &configRig{w: w, plane: plane, launcher: launcher, store: store, appraise: appraise,
		r: &ConfigReconciler{Controller: c, Services: plane, Versions: store}}
}

// envRef references configPath from an environment variable.
func envRef(roll bool) func(*serviceplane.Manifest) {
	return func(m *serviceplane.Manifest) {
		m.Env = append(m.Env, serviceplane.EnvVar{Name: "DB_URL", ValueFrom: &serviceplane.ValueSource{
			ParameterRef: &serviceplane.ParameterRef{Path: configPath, RollOnChange: roll},
		}})
	}
}

// volumeRef references configPath from a volume.
func volumeRef(roll bool) func(*serviceplane.Manifest) {
	return func(m *serviceplane.Manifest) {
		m.Volumes = append(m.Volumes, serviceplane.Volume{Name: "conf", MountPath: "/etc/web",
			Parameters: &serviceplane.ParameterRef{Path: configPath, RollOnChange: roll}})
	}
}

// secretRef references a secret, which the reconciler does not follow.
func secretRef(m *serviceplane.Manifest) {
	m.Env = append(m.Env, serviceplane.EnvVar{Name: "TOKEN", ValueFrom: &serviceplane.ValueSource{
		SecretRef: &serviceplane.SecretRef{Path: "/web/token", RollOnChange: true},
	}})
}

func configManifest(name string, edits []func(*serviceplane.Manifest)) *serviceplane.Manifest {
	m := serviceplanetest.Manifest("acme", name)
	for _, edit := range edits {
		edit(m)
	}
	return m
}

// deploy deploys acme's name from a signed manifest only.
func (c *configRig) deploy(t *testing.T, name string, edits ...func(*serviceplane.Manifest)) {
	t.Helper()
	sm, err := serviceplane.Sign(configManifest(name, edits), serviceplanetest.KeyID, c.w.rt.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.plane.Deploy(callertest.APIContext(), "acme", sm); err != nil {
		t.Fatal(err)
	}
}

// redeploy rolls acme's name to a signed release at version.
func (c *configRig) redeploy(t *testing.T, name, version string, edits ...func(*serviceplane.Manifest)) {
	t.Helper()
	sr, err := serviceplane.SignRelease(&serviceplane.Release{
		Kind:         serviceplane.ReleaseService,
		Version:      version,
		Manifest:     *configManifest(name, edits),
		PolicyDigest: "sha256:" + strings.Repeat("cd", 32),
		Provenance:   "slsa://registry/" + name + "/" + version,
	}, serviceplanetest.KeyID, c.w.rt.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.plane.Redeploy(callertest.APIContext(), "acme", sr); err != nil {
		t.Fatalf("Redeploy %s %s: %v", name, version, err)
	}
}

// run deploys acme's name and rolls it to release 2.0.0, in slot a.
func (c *configRig) run(t *testing.T, name string, edits ...func(*serviceplane.Manifest)) {
	t.Helper()
	c.deploy(t, name)
	c.redeploy(t, name, "2.0.0", edits...)
	c.want(t, name, SlotA, "2.0.0")
}

func (c *configRig) launches() int { return len(c.launcher.Launched()) }

// want asserts acme's name runs release version in slot, and answers it.
func (c *configRig) want(t *testing.T, name string, slot Slot, version string) *serviceplane.Service {
	t.Helper()
	svc, err := c.plane.Get(context.Background(), "acme", name)
	if err != nil {
		t.Fatal(err)
	}
	if svc.State != serviceplane.StateRunning || svc.Slot != string(slot) || svc.Release == nil || svc.Release.Version != version {
		t.Fatalf("%s = %s slot %q release %+v, want %s running in slot %s", name, svc.State, svc.Slot, svc.Release, version, slot)
	}
	return svc
}

// wantNoRoll runs one pass and asserts it answered no error, rolled no
// service and launched nothing.
func (c *configRig) wantNoRoll(t *testing.T) {
	t.Helper()
	before := c.launches()
	got, err := c.r.Reconcile(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("Reconcile = %+v, %v, want nothing rolled", got, err)
	}
	if after := c.launches(); after != before {
		t.Fatalf("launched %d instances, want none", after-before)
	}
}

func TestConfigReconciler_RollsOnChange(t *testing.T) {
	cases := map[string]func(*serviceplane.Manifest){
		"environment": envRef(true),
		"volume":      volumeRef(true),
	}
	for name, ref := range cases {
		t.Run(name, func(t *testing.T) {
			c := newConfigRig(t)
			c.run(t, "web", ref)
			c.store.set(configPath, "v2")

			got, err := c.r.Reconcile(context.Background())
			if err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			if len(got) != 1 || got[0].Service != "web" || got[0].Active != SlotB || got[0].Rollout.Phase != PhaseDone {
				t.Fatalf("rolled %+v, want web's rollout done in slot b", got)
			}
			svc := c.want(t, "web", SlotB, "2.0.0")
			if len(svc.Config) != 1 || svc.Config[0].Path != configPath || svc.Config[0].Version != "v2" {
				t.Fatalf("config = %+v, want %s at v2", svc.Config, configPath)
			}
			c.wantNoRoll(t)
		})
	}
}

func TestConfigReconciler_NoRollWhenRollOnChangeFalse(t *testing.T) {
	c := newConfigRig(t)
	c.run(t, "web", envRef(false), volumeRef(false), secretRef)
	c.store.set(configPath, "v2")
	c.wantNoRoll(t)
	if n := c.store.Reads(); n != 0 {
		t.Fatalf("read %d versions, want none", n)
	}
	c.want(t, "web", SlotA, "2.0.0")
}

func TestConfigReconciler_NoRollWhenUnchanged(t *testing.T) {
	c := newConfigRig(t)
	c.run(t, "web", envRef(true), volumeRef(true))
	before, err := c.w.kv.Get(context.Background(), slotsKey("acme", "web"))
	if err != nil {
		t.Fatal(err)
	}
	c.wantNoRoll(t)
	after, err := c.w.kv.Get(context.Background(), slotsKey("acme", "web"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("slot record = %s, want it unchanged from %s", after, before)
	}
	if n := c.store.Reads(); n != 1 {
		t.Fatalf("read %d versions, want the one path read once", n)
	}
}

func TestConfigReconciler_OnlyLeaderRolls(t *testing.T) {
	c := newConfigRig(t)
	c.run(t, "web", envRef(true))
	c.store.set(configPath, "v2")
	launched := c.launches()

	c.r.Controller.Leader = leader(false)
	if got, err := c.r.Reconcile(context.Background()); !errors.Is(err, ErrNotLeader) || len(got) != 0 {
		t.Fatalf("Reconcile = %+v, %v, want ErrNotLeader", got, err)
	}
	if n := c.store.Reads(); n != 0 {
		t.Fatalf("a follower read %d versions, want none", n)
	}
	if n := c.launches(); n != launched {
		t.Fatalf("a follower launched %d instances, want none", n-launched)
	}

	c.r.Controller.Leader = leader(true)
	if got, err := c.r.Reconcile(context.Background()); err != nil || len(got) != 1 {
		t.Fatalf("Reconcile = %+v, %v, want the leader to roll", got, err)
	}
	c.want(t, "web", SlotB, "2.0.0")
}

func TestConfigReconciler_AFailedRollIsNotRepeated(t *testing.T) {
	c := newConfigRig(t)
	c.run(t, "web", envRef(true))
	c.appraise.answer(errors.New("evidence does not match"))

	// wantFailedRoll runs one pass that launches the inactive slot once and
	// rolls it back, leaving the prior slot serving.
	wantFailedRoll := func() {
		t.Helper()
		before := c.launches()
		got, err := c.r.Reconcile(context.Background())
		if !errors.Is(err, ErrRolledBack) || !strings.Contains(err.Error(), "acme/web") || len(got) != 0 {
			t.Fatalf("Reconcile = %+v, %v, want acme/web rolled back", got, err)
		}
		if n := c.launches() - before; n != 1 {
			t.Fatalf("launched %d instances, want one try", n)
		}
		svc := c.want(t, "web", SlotA, "2.0.0")
		if len(svc.Config) != 1 || svc.Config[0].Version != "v1" {
			t.Fatalf("config = %+v, want the prior instance's v1", svc.Config)
		}
	}

	c.store.set(configPath, "v2")
	wantFailedRoll()
	c.wantNoRoll(t)

	c.store.set(configPath, "v3")
	wantFailedRoll()
	c.wantNoRoll(t)

	// A new leader's reconciler remembers nothing and tries once more.
	c.r = &ConfigReconciler{Controller: c.r.Controller, Services: c.plane, Versions: c.store}
	wantFailedRoll()
	c.wantNoRoll(t)

	// The failed roll of a service that is gone is forgotten.
	if err := c.plane.Undeploy(callertest.APIContext(), "acme", "web"); err != nil {
		t.Fatal(err)
	}
	c.wantNoRoll(t)
	if len(c.r.tried) != 0 {
		t.Fatalf("tried = %v, want nothing remembered", c.r.tried)
	}
}

func TestConfigReconciler_AnUnreadableParameterRollsNothing(t *testing.T) {
	t.Run("read fails", func(t *testing.T) {
		c := newConfigRig(t)
		c.run(t, "api", envRef(true))
		c.run(t, "web", envRef(true))
		c.store.set(configPath, "v2")
		errRead := errors.New("permission denied")
		c.store.fail = map[string]error{"api": errRead}

		got, err := c.r.Reconcile(context.Background())
		if !errors.Is(err, errRead) {
			t.Fatalf("Reconcile = %v, want the read's error", err)
		}
		if msg := err.Error(); !strings.Contains(msg, "acme/api") || !strings.Contains(msg, configPath) || strings.Contains(msg, configValue) {
			t.Fatalf("error = %q, want the service and the path and no value", msg)
		}
		if len(got) != 1 || got[0].Service != "web" {
			t.Fatalf("rolled %+v, want only web", got)
		}
		c.want(t, "api", SlotA, "2.0.0")
		c.want(t, "web", SlotB, "2.0.0")
	})
	t.Run("empty version answered", func(t *testing.T) {
		c := newConfigRig(t)
		c.run(t, "web", envRef(true))
		c.store.set(configPath, "")
		c.wantNoRoll(t)
	})
	t.Run("empty version recorded", func(t *testing.T) {
		c := newConfigRig(t)
		c.store.set(configPath, "")
		c.run(t, "web", envRef(true))
		c.store.set(configPath, "v2")
		c.wantNoRoll(t)
	})
	t.Run("no version recorded", func(t *testing.T) {
		c := newConfigRig(t)
		c.launcher.silent = true
		c.run(t, "web", envRef(true))
		c.store.set(configPath, "v2")
		c.wantNoRoll(t)
	})
}

// supersededReader answers the service as it was before a release that
// finishes between the read and its answer.
type supersededReader struct {
	ServiceReader
	once sync.Once
	then func()
}

func (s *supersededReader) Get(ctx context.Context, tenant, name string) (*serviceplane.Service, error) {
	svc, err := s.ServiceReader.Get(ctx, tenant, name)
	s.once.Do(s.then)
	return svc, err
}

func TestConfigReconciler_ANewerReleaseIsNeverRolledBack(t *testing.T) {
	c := newConfigRig(t)
	c.run(t, "web", envRef(true))
	c.store.set(configPath, "v2")
	c.r.Services = &supersededReader{ServiceReader: c.plane, then: func() {
		c.redeploy(t, "web", "3.0.0", envRef(true))
	}}
	launched := c.launches()

	got, err := c.r.Reconcile(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("Reconcile = %+v, %v, want nothing rolled", got, err)
	}
	if n := c.launches() - launched; n != 1 {
		t.Fatalf("launched %d instances, want only release 3.0.0", n)
	}
	c.want(t, "web", SlotB, "3.0.0")
	if n := c.store.Reads(); n != 1 {
		t.Fatalf("read %d versions, want the older service's one", n)
	}
	// The refused roll is not remembered as a failed one.
	if len(c.r.tried) != 0 {
		t.Fatalf("tried = %v, want nothing remembered", c.r.tried)
	}
}

func TestConfigReconciler_SkipsAServiceThatIsNotRunning(t *testing.T) {
	c := newConfigRig(t)
	c.run(t, "web", envRef(true))
	if _, err := c.plane.Stop(callertest.APIContext(), "acme", "web"); err != nil {
		t.Fatal(err)
	}
	c.deploy(t, "api", envRef(true))
	c.store.set(configPath, "v2")
	c.wantNoRoll(t)
	if n := c.store.Reads(); n != 0 {
		t.Fatalf("read %d versions, want none", n)
	}
}

func TestConfigReconciler_RefusesAnIncompleteConfiguration(t *testing.T) {
	c := newConfigRig(t)
	for name, r := range map[string]*ConfigReconciler{
		"no controller":         {Services: c.plane, Versions: c.store},
		"no services":           {Controller: c.r.Controller, Versions: c.store},
		"no versions":           {Controller: c.r.Controller, Services: c.plane},
		"incomplete controller": {Controller: &Controller{}, Services: c.plane, Versions: c.store},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := r.Reconcile(context.Background()); !errors.Is(err, ErrConfig) || got != nil {
				t.Fatalf("Reconcile = %+v, %v, want ErrConfig", got, err)
			}
		})
	}
}

func TestConfigReconciler_AnUndecodableRecordStopsNoOther(t *testing.T) {
	c := newConfigRig(t)
	c.run(t, "web", envRef(true))
	c.store.set(configPath, "v2")
	if err := c.w.kv.Put(context.Background(), slotsKey("acme", "api"), []byte("{")); err != nil {
		t.Fatal(err)
	}
	got, err := c.r.Reconcile(context.Background())
	if !errors.Is(err, ErrStore) || len(got) != 1 || got[0].Service != "web" {
		t.Fatalf("Reconcile = %+v, %v, want web rolled and ErrStore", got, err)
	}
}
