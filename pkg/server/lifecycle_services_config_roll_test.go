package server

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/rollout"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/transparency/transparencytest"
)

const configRollPath = "/web/db-url"

// configRollRead is one parameter read: the tenant its context carried and
// the request.
type configRollRead struct {
	tenant string
	req    interfaces.GetParameterRequest
}

// movingParameterReader answers one parameter whose time of last change a
// test moves, and records each request.
type movingParameterReader struct {
	mu      sync.Mutex
	updated time.Time
	reads   []configRollRead
}

func (r *movingParameterReader) move(at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updated = at
}

// parameter is the parameter as it is now, read without a request.
func (r *movingParameterReader) parameter(path string) *interfaces.ParameterValue {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &interfaces.ParameterValue{Path: path, Value: []byte(configTestDBURL), UpdatedAt: r.updated}
}

func (r *movingParameterReader) Reads() []configRollRead {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]configRollRead(nil), r.reads...)
}

func (r *movingParameterReader) GetParameter(ctx context.Context, req *interfaces.GetParameterRequest) (*interfaces.GetParameterResponse, error) {
	tenant, err := tenantctx.FromContext(ctx, "test.GetParameter")
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.reads = append(r.reads, configRollRead{tenant: tenant, req: *req})
	r.mu.Unlock()
	return &interfaces.GetParameterResponse{Parameter: r.parameter(req.Path)}, nil
}

// boundRoleGrant is the rbac grant that binds the manifest's role to
// configTestPrincipal, as the node's own answers it.
type boundRoleGrant struct{}

func (boundRoleGrant) Kind() serviceplane.GrantKind { return serviceplane.GrantRBAC }

func (boundRoleGrant) Revoke(context.Context, *serviceplane.Manifest, string) error { return nil }

func (boundRoleGrant) Grant(_ context.Context, m *serviceplane.Manifest, _ string) (string, error) {
	return m.Role + "@" + configTestPrincipal, nil
}

// versionRecordingLauncher is the stub launcher that also records, as the
// container launcher does, the version each parameter was launched with.
type versionRecordingLauncher struct {
	*serviceplanetest.Launcher
	reader *movingParameterReader
}

func (l *versionRecordingLauncher) Launch(ctx context.Context, svc *serviceplane.Service) error {
	svc.Config = nil
	for _, e := range svc.Manifest.Env {
		if e.ValueFrom != nil && e.ValueFrom.ParameterRef != nil {
			path := e.ValueFrom.ParameterRef.Path
			svc.Config = append(svc.Config, serviceplane.ConfigResolution{
				Kind: orchestration.ConfigSourceParameter, Path: path, Version: parameterVersion(l.reader.parameter(path)),
			})
		}
	}
	return l.Launcher.Launch(ctx, svc)
}

// configRollRig is a rolloutRig whose release references configRollPath
// with rollOnChange, over a reader and an authorizer of its own.
type configRollRig struct {
	*rolloutRig
	reader *movingParameterReader
	authz  *fakeRoleAuthorizer
	node   *containerLauncher
}

func newConfigRollRig(t *testing.T) *configRollRig {
	t.Helper()
	kv := kvstore.NewMemory()
	rt := serviceplanetest.NewRuntime(t)
	for i, g := range rt.Grants {
		if g.Kind() == serviceplane.GrantRBAC {
			rt.Grants[i] = boundRoleGrant{}
		}
	}
	reader := &movingParameterReader{updated: configTestUpdated}
	authz := &fakeRoleAuthorizer{allow: map[string]bool{"acme:operator": true}}
	node := testLauncher(t, measuringEngine())
	node.parameters = func() serviceParameterReader { return reader }
	node.authorizer = authz
	plane := rt.PlaneOn(t, &versionRecordingLauncher{Launcher: rt.Launcher, reader: reader})
	return &configRollRig{
		rolloutRig: &rolloutRig{srv: grantsTestServer(t), rt: rt, plane: plane, guard: &rolloutGuard{kv: kv}, kv: kv},
		reader:     reader, authz: authz, node: node,
	}
}

// roller builds the node's roller over the rig's plane and launcher.
func (r *configRollRig) roller(t *testing.T, launcher serviceplane.Launcher, leader scheduler.LeaderChecker) serviceplane.Roller {
	t.Helper()
	rr := r.srv.servicePlaneRoller(service.ServicePlaneRuntime{
		Launcher: launcher, Verifier: r.rt.Verifier, Appraiser: passAppraisal{}, TransparencyLog: &transparencytest.Log{},
	}, r.plane, r.guard, r.kv, leader)
	if rr == nil {
		t.Fatal("servicePlaneRoller = nil, want a roller")
	}
	return rr
}

// run deploys acme/web and rolls it to a release that follows
// configRollPath, in slot a.
func (r *configRollRig) run(t *testing.T) {
	t.Helper()
	if _, err := r.plane.Deploy(servicesAPICtx(), "acme", r.rt.Sign(t, "acme", "web")); err != nil {
		t.Fatal(err)
	}
	r.plane.SetRoller(r.roller(t, r.node, rolloutLeader(true)))
	m := serviceplanetest.Manifest("acme", "web")
	m.Env = []serviceplane.EnvVar{{Name: "DB_URL", ValueFrom: &serviceplane.ValueSource{
		ParameterRef: &serviceplane.ParameterRef{Path: configRollPath, RollOnChange: true},
	}}}
	sr, err := serviceplane.SignRelease(&serviceplane.Release{
		Kind:         serviceplane.ReleaseService,
		Version:      "2.0.0",
		Manifest:     *m,
		PolicyDigest: "sha256:" + strings.Repeat("cd", 32),
		Provenance:   "slsa://registry/web/2.0.0",
	}, serviceplanetest.KeyID, r.rt.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.plane.Redeploy(servicesAPICtx(), "acme", sr); err != nil {
		t.Fatalf("Redeploy: %v", err)
	}
	r.want(t, rollout.SlotA, configTestUpdated, 2)
}

// want asserts acme/web runs release 2.0.0 in slot, launched with the
// parameter as changed at version, after launches launches in all.
func (r *configRollRig) want(t *testing.T, slot rollout.Slot, version time.Time, launches int) {
	t.Helper()
	svc, err := r.plane.Get(context.Background(), "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.State != serviceplane.StateRunning || svc.Slot != string(slot) || svc.Release == nil || svc.Release.Version != "2.0.0" {
		t.Fatalf("service = %s slot %q release %+v, want 2.0.0 running in slot %s", svc.State, svc.Slot, svc.Release, slot)
	}
	if at := version.Format(time.RFC3339Nano); len(svc.Config) != 1 || svc.Config[0].Version != at {
		t.Fatalf("config = %+v, want the parameter at %s", svc.Config, at)
	}
	if got := r.rt.Launcher.Launched(); len(got) != launches {
		t.Fatalf("launched = %v, want %d launches", got, launches)
	}
}

func TestServicePlaneRecovery_RollsAChangedParameter(t *testing.T) {
	ctx := context.Background()
	r := newConfigRollRig(t)
	r.run(t)

	r.srv.recoverServicePlane(ctx, r.resolve)
	r.want(t, rollout.SlotA, configTestUpdated, 2)

	changed := configTestUpdated.Add(time.Minute)
	r.reader.move(changed)
	r.srv.recoverServicePlane(ctx, r.resolve)
	r.want(t, rollout.SlotB, changed, 3)

	reads := r.reader.Reads()
	if len(reads) != 2 {
		t.Fatalf("reads = %+v, want one per pass", reads)
	}
	for _, read := range reads {
		if read.tenant != "acme" || read.req.Path != configRollPath || read.req.WithDecryption {
			t.Fatalf("read = %+v, want %s of tenant acme without decryption", read, configRollPath)
		}
	}
	for _, sub := range r.authz.subjects {
		if sub.ID != configTestPrincipal || sub.TenantID != "acme" || len(sub.Roles) != 1 || sub.Roles[0] != "operator" {
			t.Fatalf("authorized %+v, want the service's bound role", sub)
		}
	}
}

func TestServicePlaneRecovery_FollowerRollsNoChangedParameter(t *testing.T) {
	r := newConfigRollRig(t)
	r.run(t)
	r.plane.SetRoller(r.roller(t, r.node, rolloutLeader(false)))
	r.reader.move(configTestUpdated.Add(time.Minute))

	r.srv.recoverServicePlane(context.Background(), r.resolve)
	r.want(t, rollout.SlotA, configTestUpdated, 2)
	if reads := r.reader.Reads(); len(reads) != 0 {
		t.Fatalf("reads = %+v, want none by a follower", reads)
	}
}

func TestServicePlaneRecovery_ARoleThatMayNotReadRollsNothing(t *testing.T) {
	r := newConfigRollRig(t)
	r.run(t)
	r.authz.allow = nil
	r.reader.move(configTestUpdated.Add(time.Minute))

	r.srv.recoverServicePlane(context.Background(), r.resolve)
	r.want(t, rollout.SlotA, configTestUpdated, 2)
	if len(r.authz.subjects) != 1 {
		t.Fatalf("authorized %+v, want the service's role asked once", r.authz.subjects)
	}
	if reads := r.reader.Reads(); len(reads) != 0 {
		t.Fatalf("reads = %+v, want none", reads)
	}
}

func TestServicePlaneRoller_AComposedLauncherFollowsNoParameters(t *testing.T) {
	r := newConfigRollRig(t)
	type follower interface {
		ReconcileConfig(ctx context.Context) ([]*rollout.Slots, error)
	}
	for name, launcher := range map[string]serviceplane.Launcher{
		"another launcher":       r.rt.Launcher,
		"no launcher":            nil,
		"nil container launcher": (*containerLauncher)(nil),
	} {
		t.Run(name, func(t *testing.T) {
			if rr, ok := r.roller(t, launcher, nil).(follower); ok {
				t.Fatalf("roller %T follows parameters, want none", rr)
			}
		})
	}
	if _, ok := r.roller(t, r.node, nil).(follower); !ok {
		t.Fatal("the node launcher's roller follows no parameters")
	}
}

// Every refusal to answer a version is a *ConfigUnresolvedError that names
// the parameter and never its value.
func TestServiceConfigVersions_RefusalsAreTyped(t *testing.T) {
	bound := func() *serviceplane.Service {
		svc := configTestService()
		svc.Manifest.Role = "operator"
		svc.Grants = map[serviceplane.GrantKind]string{serviceplane.GrantRBAC: "operator@" + configTestPrincipal}
		return svc
	}
	cases := map[string]func(*configRollRig, *serviceplane.Service){
		"no parameter store": func(r *configRollRig, _ *serviceplane.Service) { r.node.parameters = nil },
		"role not bound":     func(_ *configRollRig, svc *serviceplane.Service) { svc.Grants = nil },
		"role refused":       func(r *configRollRig, _ *serviceplane.Service) { r.authz.allow = nil },
		"read fails": func(r *configRollRig, _ *serviceplane.Service) {
			r.node.parameters = func() serviceParameterReader { return &fakeParameterReader{} }
		},
		"no parameter answered": func(r *configRollRig, _ *serviceplane.Service) {
			r.node.parameters = func() serviceParameterReader { return &emptyParameterReader{} }
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			r, svc := newConfigRollRig(t), bound()
			breakIt(r, svc)
			version, err := serviceConfigVersions{launcher: r.node}.Version(context.Background(), svc, configRollPath)
			var unresolved *ConfigUnresolvedError
			if version != "" || !errors.As(err, &unresolved) || !errors.Is(err, orchestration.ErrConfigUnresolved) {
				t.Fatalf("Version = %q, %v, want a *ConfigUnresolvedError", version, err)
			}
			if unresolved.Source != orchestration.ConfigSourceParameter || unresolved.Path != configRollPath || strings.Contains(err.Error(), configTestDBURL) {
				t.Fatalf("error = %v, want the parameter named and no value", err)
			}
		})
	}
}

// emptyParameterReader answers no parameter and no error.
type emptyParameterReader struct{}

func (*emptyParameterReader) GetParameter(context.Context, *interfaces.GetParameterRequest) (*interfaces.GetParameterResponse, error) {
	return &interfaces.GetParameterResponse{}, nil
}

func TestOnlyNotLeader(t *testing.T) {
	other := errors.New("permission denied")
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"not leader":            {rollout.ErrNotLeader, true},
		"joined alone":          {errors.Join(rollout.ErrNotLeader), true},
		"joined with another":   {errors.Join(other, rollout.ErrNotLeader), false},
		"another":               {other, false},
		"joined twice, another": {errors.Join(errors.Join(rollout.ErrNotLeader, other)), false},
	} {
		if got := onlyNotLeader(tc.err); got != tc.want {
			t.Errorf("%s: onlyNotLeader = %t, want %t", name, got, tc.want)
		}
	}
}
