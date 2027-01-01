// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

// Package serviceplanetest gives the transports' tests and the integration
// suite a real service plane over an in-memory store: a stub launcher that
// records what it ran, one stub grant per grant kind, and an Ed25519 key the
// plane's keyring trusts.
package serviceplanetest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// KeyID names the harness key in the plane's keyring.
const KeyID = "serviceplanetest"

// Launcher records the services it launched and halted. Fail makes the next
// launches fail with the error it holds.
type Launcher struct {
	mu       sync.Mutex
	fail     error
	failHalt error
	launched []string
	halted   []string
	// serving maps the host an instance is served at to its release
	// version ("" when the instance has no release).
	serving map[string]string
	// at is the version each published endpoint serves.
	at map[string]string
	// refreshed lists tenant/name of each credential refresh delivered.
	refreshed []string
	// active holds each instance launched and not yet halted, by
	// tenant/name/slot, with how often Wait read it.
	active map[string]int
	// maxActive is the most instances active at once.
	maxActive int
	// exits answers a job instance's status at a Wait.
	exits func(svc *serviceplane.Service, waits int) serviceplane.ExitStatus
	// enforced are the isolation classes EnforcesIsolation reports.
	enforced []serviceplane.IsolationClass
}

// Enforce makes the launcher declare that it enforces classes, and no other;
// without it, a plane over the launcher runs node units only.
func (l *Launcher) Enforce(classes ...serviceplane.IsolationClass) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.enforced = slices.Clone(classes)
}

// EnforcesIsolation reports whether Enforce named class.
func (l *Launcher) EnforcesIsolation(class serviceplane.IsolationClass) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.enforced, class)
}

func instanceKey(svc *serviceplane.Service) string {
	return svc.Tenant + "/" + svc.Name + "/" + svc.Slot
}

// Exits sets what Wait answers of an instance: fn is given the instance
// and how many Waits read it before this one. Without Exits, an instance
// exits zero at its first Wait.
func (l *Launcher) Exits(fn func(svc *serviceplane.Service, waits int) serviceplane.ExitStatus) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.exits = fn
}

// Wait answers the instance's exit status as Exits sets it; an instance
// not launched, or halted, is gone.
func (l *Launcher) Wait(_ context.Context, svc *serviceplane.Service) (serviceplane.ExitStatus, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := instanceKey(svc)
	waits, ok := l.active[key]
	if !ok {
		return serviceplane.ExitStatus{}, serviceplane.ErrInstanceGone
	}
	l.active[key] = waits + 1
	if l.exits == nil {
		return serviceplane.ExitStatus{Exited: true}, nil
	}
	return l.exits(svc, waits), nil
}

// MaxActive answers the most instances launched and not yet halted at
// once.
func (l *Launcher) MaxActive() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.maxActive
}

// Active answers how many instances are launched and not yet halted.
func (l *Launcher) Active() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.active)
}

// Report reports svc's instance ready or not to plane, as the node agent
// that probes it does; an instance not launched, or halted, is gone.
func (l *Launcher) Report(ctx context.Context, plane *serviceplane.Plane, svc *serviceplane.Service, ready bool, reason string) error {
	l.mu.Lock()
	_, ok := l.active[instanceKey(svc)]
	l.mu.Unlock()
	if !ok {
		return serviceplane.ErrInstanceGone
	}
	return plane.SetReady(serviceplane.WithSlot(ctx, svc.Slot), svc.Tenant, svc.Name, ready, reason)
}

// Refresh records that renewed credentials were delivered to svc's running
// instance.
func (l *Launcher) Refresh(_ context.Context, svc *serviceplane.Service) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return l.fail
	}
	l.refreshed = append(l.refreshed, svc.Tenant+"/"+svc.Name)
	return nil
}

// Refreshed lists tenant/name of each credential refresh delivered.
func (l *Launcher) Refreshed() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.refreshed...)
}

// Endpoint is the endpoint the Launcher publishes an instance at.
func Endpoint(tenant, name, slot string) string {
	if slot == "" {
		slot = "deployed"
	}
	return slot + "." + name + "." + tenant + ".node.test:8443"
}

// Fail makes every launch fail with err until Fail(nil).
func (l *Launcher) Fail(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail = err
}

// FailHalt makes every later Halt fail with err, leaving the instance
// running; nil lets them succeed again.
func (l *Launcher) FailHalt(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failHalt = err
}

// Launch records the service as launched, or fails.
func (l *Launcher) Launch(_ context.Context, svc *serviceplane.Service) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return l.fail
	}
	l.launched = append(l.launched, svc.Tenant+"/"+svc.Name)
	if l.active == nil {
		l.active = make(map[string]int)
	}
	l.active[instanceKey(svc)] = 0
	l.maxActive = max(l.maxActive, len(l.active))
	version := ""
	if svc.Release != nil {
		version = svc.Release.Version
	}
	if l.serving == nil {
		l.serving = make(map[string]string)
	}
	l.serving[serviceplane.SlotHost(&svc.Manifest, svc.Slot)] = version
	// Each instance is published at an endpoint of its own, as the node
	// launcher publishes it on a host port of its own.
	svc.Endpoint = Endpoint(svc.Tenant, svc.Name, svc.Slot)
	if l.at == nil {
		l.at = make(map[string]string)
	}
	l.at[svc.Endpoint] = version
	return nil
}

// ServingAt reports the release version of the instance a request to
// endpoint reaches, as a client following a resolved name would.
func (l *Launcher) ServingAt(endpoint string) (version string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	version, ok = l.at[endpoint]
	return version, ok
}

// Halt records the service as halted.
func (l *Launcher) Halt(_ context.Context, svc *serviceplane.Service) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failHalt != nil {
		return l.failHalt
	}
	l.halted = append(l.halted, svc.Tenant+"/"+svc.Name)
	delete(l.active, instanceKey(svc))
	delete(l.serving, serviceplane.SlotHost(&svc.Manifest, svc.Slot))
	return nil
}

// Launched answers the tenant/name of every launch, in order.
func (l *Launcher) Launched() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.launched...)
}

// Serving is the stub of a request reaching the launcher: it reports which
// instance answers a request to host (a serviceplane.SlotHost, without the
// domain), by the version of its release ("" when it has none), and whether
// any instance serves host.
func (l *Launcher) Serving(host string) (version string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	version, ok = l.serving[host]
	return version, ok
}

// Grant is a stub grant of one kind. Its reference is kind:tenant/name.
type Grant struct{ GrantKind serviceplane.GrantKind }

// Kind answers the grant's kind.
func (g Grant) Kind() serviceplane.GrantKind { return g.GrantKind }

// Grant answers kind:tenant/name.
func (g Grant) Grant(_ context.Context, m *serviceplane.Manifest, _ string) (string, error) {
	return string(g.GrantKind) + ":" + m.Tenant + "/" + m.Name, nil
}

// Revoke revokes nothing.
func (g Grant) Revoke(context.Context, *serviceplane.Manifest, string) error { return nil }

// Grants answers one stub grant per grant kind.
func Grants() []serviceplane.Grant {
	out := make([]serviceplane.Grant, 0, len(serviceplane.GrantKinds))
	for _, k := range serviceplane.GrantKinds {
		out = append(out, Grant{GrantKind: k})
	}
	return out
}

// Runtime is what a node needs to serve the plane: the stub launcher, the
// stub grants and the keyring that trusts Key.
type Runtime struct {
	Launcher *Launcher
	// Scheduler records the scheduler jobs a JobPlane files.
	Scheduler JobScheduler
	Grants    []serviceplane.Grant
	Verifier  serviceplane.Keyring
	Key       ed25519.PrivateKey
	// Now is the clock of the planes Plane builds; nil is time.Now.
	Now func() time.Time
	// writes is how many more store swaps land before every later one is
	// lost, as a crashed node's would be; negative is no limit.
	writes atomic.Int64
	once   sync.Once
}

// LoseWritesAfter lets n more store swaps land and loses every later one,
// as if the node crashed; a negative n lands every swap again.
func (r *Runtime) LoseWritesAfter(n int64) {
	r.once.Do(func() {})
	r.writes.Store(n)
}

// landWrite reports whether one more swap lands.
func (r *Runtime) landWrite() bool {
	r.once.Do(func() { r.writes.Store(-1) })
	for {
		n := r.writes.Load()
		if n < 0 {
			return true
		}
		if n == 0 {
			return false
		}
		if r.writes.CompareAndSwap(n, n-1) {
			return true
		}
	}
}

// NewRuntime makes a runtime with a fresh key.
func NewRuntime(t testing.TB) *Runtime {
	t.Helper()
	signer, _, err := dbxkms.GenerateRequesterKey(dbxkms.KeyAlgorithmEd25519)
	if err != nil {
		t.Fatal(err)
	}
	key, ok := signer.(ed25519.PrivateKey)
	if !ok {
		t.Fatalf("requester key is %T, want ed25519.PrivateKey", signer)
	}
	pub, ok := key.Public().(ed25519.PublicKey)
	if !ok {
		t.Fatalf("requester public key is %T, want ed25519.PublicKey", key.Public())
	}
	return &Runtime{
		Launcher: &Launcher{},
		Grants:   Grants(),
		Verifier: serviceplane.Keyring{KeyID: pub},
		Key:      key,
	}
}

// Manifest is a valid manifest for tenant/name.
func Manifest(tenant, name string) *serviceplane.Manifest {
	return &serviceplane.Manifest{
		Tenant: tenant,
		Name:   name,
		Containers: []serviceplane.Container{{
			Name: name,
			Role: serviceplane.RoleMain,
			Image: serviceplane.Image{
				Reference:  "registry.example.internal/" + name,
				Digest:     "sha256:" + strings.Repeat("ab", 32),
				Provenance: "slsa://registry.example.internal/" + name,
			},
		}},
		Policy:    serviceplane.PolicyRefs{Sandbox: "default", Mount: "ro-root", Network: "egress-none"},
		Resources: serviceplane.Resources{MilliCPU: 250, MemoryBytes: 64 << 20},
		Role:      "operator",
	}
}

// Sign signs Manifest(tenant, name) with the runtime's key.
func (r *Runtime) Sign(t testing.TB, tenant, name string) *serviceplane.SignedManifest {
	t.Helper()
	sm, err := serviceplane.Sign(Manifest(tenant, name), KeyID, r.Key)
	if err != nil {
		t.Fatal(err)
	}
	return sm
}

// SignIsolationClass signs Manifest(tenant, name) naming the isolation class
// given with the runtime's key. serviceplane.Sign refuses an unknown class
// before it signs; this signs any class, so a test can send what a server
// must refuse.
func (r *Runtime) SignIsolationClass(t testing.TB, tenant, name string, class serviceplane.IsolationClass) *serviceplane.SignedManifest {
	t.Helper()
	m := Manifest(tenant, name)
	m.IsolationClass = class
	payload, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return &serviceplane.SignedManifest{
		Payload:   payload,
		KeyID:     KeyID,
		Signature: ed25519.Sign(r.Key, append([]byte(serviceplane.ManifestDomain), payload...)),
	}
}

// guard arbitrates writes over an in-memory store, as cas.Writer does over
// go-qrdb.
type guard struct {
	mu   sync.Mutex
	kv   *kvstore.Store
	land func() bool
}

func (g *guard) Create(ctx context.Context, key string, value []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok, err := g.kv.Exists(ctx, key); err != nil || ok {
		return false, err
	}
	return true, g.kv.Put(ctx, key, value)
}

func (g *guard) Swap(ctx context.Context, key string, held, next []byte) (bool, error) {
	if g.land != nil && !g.land() {
		return false, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.kv.CompareAndSwap(ctx, key, held, next)
}

// Delete removes key while it still holds held, under the lock every guarded
// write takes, so it compares exactly as Swap does.
func (g *guard) Delete(ctx context.Context, key string, held []byte) (bool, error) {
	if g.land != nil && !g.land() {
		return false, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	cur, err := g.kv.Get(ctx, key)
	if qberrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Equal(cur, held) {
		return false, nil
	}
	return true, g.kv.Delete(ctx, key)
}

// Plane builds a plane over a fresh in-memory store and the runtime. The
// plane has no roller: a Redeploy on it is refused with ErrConfig. Resolver
// builds one with the stand-in roller.
func (r *Runtime) Plane(t testing.TB) *serviceplane.Plane {
	t.Helper()
	return r.PlaneOn(t, r.Launcher)
}

// PlaneOn builds a plane as Plane does, launching through launcher instead
// of the stub, so a node's own launcher runs behind the real deploy path.
func (r *Runtime) PlaneOn(t testing.TB, launcher serviceplane.Launcher) *serviceplane.Plane {
	t.Helper()
	plane, err := serviceplane.NewPlane(serviceplane.Config{
		Store: r.store(t), Verifier: r.Verifier, Launcher: launcher, Grants: r.Grants,
		Now: r.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return plane
}

// store is a fresh in-memory store whose swaps land as the runtime lets
// them.
func (r *Runtime) store(t testing.TB) *serviceplane.Store {
	t.Helper()
	kv := kvstore.NewMemory()
	store, err := serviceplane.NewStore(&guard{kv: kv, land: r.landWrite}, kv)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// Store is a fresh in-memory store.
func Store(t testing.TB) *serviceplane.Store {
	t.Helper()
	kv := kvstore.NewMemory()
	store, err := serviceplane.NewStore(&guard{kv: kv}, kv)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// JobScheduler is a serviceplane.JobScheduler that holds the jobs filed on
// it and runs none.
type JobScheduler struct {
	// OnSchedule, when set, is called with each job once it is filed; its
	// error is ScheduleJob's.
	OnSchedule func(*scheduler.Job) error
	// DeleteErr, when set, is what DeleteJob answers.
	DeleteErr error

	mu   sync.Mutex
	last uint64
	jobs map[uint64]scheduler.Job
}

// ScheduleJob implements serviceplane.JobScheduler.
func (f *JobScheduler) ScheduleJob(_ context.Context, job *scheduler.Job) error {
	if f.OnSchedule != nil {
		if err := f.OnSchedule(job); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.jobs == nil {
		f.jobs = map[uint64]scheduler.Job{}
	}
	f.last++
	job.ID = f.last
	f.jobs[job.ID] = *job
	return nil
}

// DeleteJob implements serviceplane.JobScheduler. A job it does not hold is
// answered as the engine over its storage answers it.
func (f *JobScheduler) DeleteJob(_ context.Context, id uint64, tenant string, _ bool) error {
	if f.DeleteErr != nil {
		return f.DeleteErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if job, ok := f.jobs[id]; !ok || job.OwnerID != tenant {
		return scheduler.ErrStorageError{Op: "GetJob", Cause: &scheduler.JobNotFoundError{JobID: id}}
	}
	delete(f.jobs, id)
	return nil
}

// Jobs answers the jobs filed and not deleted.
func (f *JobScheduler) Jobs() []scheduler.Job {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Collect(maps.Values(f.jobs))
}

// JobPoll is how often a JobPlane's RunJob reads its run.
const JobPoll = 5 * time.Millisecond

// JobPlane builds a plane as PlaneOn does that runs jobs: it places their
// instances through placer and launches the ones placed on node through
// the runtime's Launcher.
func (r *Runtime) JobPlane(t testing.TB, placer serviceplane.Placer, node string) *serviceplane.Plane {
	t.Helper()
	return r.JobPlanes(t, placer, node)[0]
}

// JobPlanes builds a JobPlane for each of nodes, all over one store, as the
// nodes of a cluster are.
func (r *Runtime) JobPlanes(t testing.TB, placer serviceplane.Placer, nodes ...string) []*serviceplane.Plane {
	t.Helper()
	store := r.store(t)
	planes := make([]*serviceplane.Plane, 0, len(nodes))
	for _, node := range nodes {
		plane, err := serviceplane.NewPlane(serviceplane.Config{
			Store: store, Verifier: r.Verifier, Launcher: r.Launcher, Grants: r.Grants,
			Now: r.Now, Placer: placer, Node: node, JobPoll: JobPoll, Scheduler: &r.Scheduler,
		})
		if err != nil {
			t.Fatal(err)
		}
		planes = append(planes, plane)
	}
	return planes
}

// JobManifest is a valid job manifest for tenant/name.
func JobManifest(tenant, name string) *serviceplane.JobManifest {
	return &serviceplane.JobManifest{Manifest: *Manifest(tenant, name)}
}

// SignJob signs j with the runtime's key.
func (r *Runtime) SignJob(t testing.TB, j *serviceplane.JobManifest) *serviceplane.SignedJob {
	t.Helper()
	sj, err := serviceplane.SignJob(j, KeyID, r.Key)
	if err != nil {
		t.Fatal(err)
	}
	return sj
}

// SignRelease signs a service release of Manifest(tenant, name) with the
// runtime's key.
func (r *Runtime) SignRelease(t testing.TB, tenant, name string) *serviceplane.SignedRelease {
	t.Helper()
	return r.ReleaseOf(t, Manifest(tenant, name))
}

// roller stands in for the rollout controller (which this package cannot
// import: the rollout tests import it): it verifies the release against
// the runtime's keyring and drives the plane's slot verbs as the
// controller's A/B switch does, filling the inactive slot, switching to it
// and draining the slot it left, with an appraisal that always passes.
func (r *Runtime) roller(plane *serviceplane.Plane) serviceplane.Roller {
	return serviceplane.RollerFunc(func(ctx context.Context, tenant string, sr *serviceplane.SignedRelease) (string, error) {
		rel, err := r.Verifier.VerifyRelease(sr)
		if err != nil {
			return "", &serviceplane.ServiceError{Op: string(serviceplane.VerbRedeploy), Tenant: tenant,
				Sentinel: serviceplane.ErrSignature, Cause: err}
		}
		if rel.Manifest.Tenant != tenant {
			return "", &serviceplane.ServiceError{Op: string(serviceplane.VerbRedeploy), Tenant: tenant,
				Sentinel: serviceplane.ErrSignature, Cause: errors.New("the release is another tenant's")}
		}
		name := rel.Manifest.Name
		svc, err := plane.Get(ctx, tenant, name)
		if err != nil {
			return name, err
		}
		from, to := svc.Slot, "a"
		if from == "a" {
			to = "b"
		}
		epoch := svc.Epoch + 1
		if err := plane.FillSlot(ctx, epoch, to, rel); err != nil {
			return name, err
		}
		if err := plane.SwitchSlot(ctx, epoch, tenant, name, to); err != nil {
			return name, err
		}
		if from != "" {
			if err := plane.DrainSlot(ctx, epoch, tenant, name, from); err != nil {
				return name, err
			}
		}
		return name, nil
	})
}

// Resolver answers a resolver over a fresh plane, assignable to
// service.ServicePlaneResolver. Unlike Plane, the plane it builds carries
// the runtime's stand-in roller, so a served Redeploy rolls the release.
func (r *Runtime) Resolver(t testing.TB) func(context.Context) (*serviceplane.Plane, error) {
	plane := r.RollingPlane(t)
	return func(context.Context) (*serviceplane.Plane, error) { return plane, nil }
}

// RollingPlane returns a plane whose Redeploy rolls a signed release out
// through the stand-in roller: it verifies the release and drives the slot
// verbs as the rollout controller does.
func (r *Runtime) RollingPlane(t testing.TB) *serviceplane.Plane {
	t.Helper()
	plane := r.Plane(t)
	plane.SetRoller(r.roller(plane))
	return plane
}

// ReleaseOf signs a service release of m with the runtime's key.
func (r *Runtime) ReleaseOf(t testing.TB, m *serviceplane.Manifest) *serviceplane.SignedRelease {
	t.Helper()
	sr, err := serviceplane.SignRelease(&serviceplane.Release{
		Kind:         serviceplane.ReleaseService,
		Version:      "v2",
		Manifest:     *m,
		PolicyDigest: "sha256:" + strings.Repeat("cd", 32),
		Provenance:   "slsa://registry.example.internal/" + m.Name,
	}, KeyID, r.Key)
	if err != nil {
		t.Fatal(err)
	}
	return sr
}
