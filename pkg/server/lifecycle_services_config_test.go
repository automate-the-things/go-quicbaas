package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	configTestPrincipal = "spiffe://example.test/tenant/acme/svc/web.default"
	configTestDBURL     = "postgres://db.acme.internal/web"
	configTestConf      = "listen = 8080\n"
)

var configTestUpdated = time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)

// fakeParameterReader answers parameters stored per tenant, reading the
// tenant from the context as the parameter store does.
type fakeParameterReader struct {
	values map[string][]byte // "<tenant>:<path>"
	reads  []string
}

func (f *fakeParameterReader) GetParameter(ctx context.Context, req *interfaces.GetParameterRequest) (*interfaces.GetParameterResponse, error) {
	tenant, err := tenantctx.FromContext(ctx, "test.GetParameter")
	if err != nil {
		return nil, err
	}
	key := tenant + ":" + req.Path
	f.reads = append(f.reads, key)
	v, ok := f.values[key]
	if !ok {
		return nil, errors.New("parameter not found")
	}
	return &interfaces.GetParameterResponse{Parameter: &interfaces.ParameterValue{Path: req.Path, Value: v, UpdatedAt: configTestUpdated}}, nil
}

// fakeRoleAuthorizer permits the parameters read permission to the
// "<tenant>:<role>" pairs allow names, in that tenant only.
type fakeRoleAuthorizer struct {
	allow    map[string]bool
	subjects []iam.Subject
}

func (a *fakeRoleAuthorizer) Authorize(ctx context.Context, subject *iam.Subject, resource, action string) error {
	a.subjects = append(a.subjects, *subject)
	tenant, _ := tenantctx.Lookup(ctx)
	if resource != serviceConfigResource || action != serviceConfigAction || tenant != subject.TenantID {
		return errors.New("permission denied")
	}
	for _, r := range subject.Roles {
		if a.allow[tenant+":"+r] {
			return nil
		}
	}
	return errors.New("permission denied")
}

func configTestLauncher(t *testing.T, engine serviceContainers, reader *fakeParameterReader, authz *fakeRoleAuthorizer) *containerLauncher {
	t.Helper()
	l := testLauncher(t, engine)
	l.parameters = func() serviceParameterReader { return reader }
	l.authorizer = authz
	l.configRoot = t.TempDir()
	return l
}

func configTestReader() *fakeParameterReader {
	return &fakeParameterReader{values: map[string][]byte{
		"acme:/web/db-url": []byte(configTestDBURL),
		"acme:/web/conf":   []byte(configTestConf),
	}}
}

func configTestAuthorizer() *fakeRoleAuthorizer {
	return &fakeRoleAuthorizer{allow: map[string]bool{"acme:reader": true}}
}

func configTestService() *serviceplane.Service {
	svc := &serviceplane.Service{Tenant: "acme", Name: "web", Slot: "a"}
	svc.Manifest.Tenant = "acme"
	svc.Manifest.Name = "web"
	svc.Manifest.Role = "reader"
	svc.Manifest.Containers = []serviceplane.Container{{
		Name:  "web",
		Image: serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"},
	}}
	svc.Manifest.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "ro-root", Network: "egress-none"}
	svc.Manifest.Resources = serviceplane.Resources{MilliCPU: 250, MemoryBytes: 64 << 20}
	svc.Grants = map[serviceplane.GrantKind]string{serviceplane.GrantRBAC: "reader@" + configTestPrincipal}
	return svc
}

func withParameterEnv(svc *serviceplane.Service) *serviceplane.Service {
	level := "info"
	svc.Manifest.Env = []serviceplane.EnvVar{
		{Name: "LOG_LEVEL", Value: &level},
		{Name: "DB_URL", ValueFrom: &serviceplane.ValueSource{ParameterRef: &serviceplane.ParameterRef{Path: "/web/db-url"}}},
	}
	return svc
}

func withParameterVolume(svc *serviceplane.Service) *serviceplane.Service {
	svc.Manifest.Volumes = []serviceplane.Volume{
		{Name: "data", MountPath: "/var/lib/web", SizeBytes: 1 << 20},
		{Name: "conf", MountPath: "/etc/web", Parameters: &serviceplane.ParameterRef{Path: "/web/conf"}},
	}
	return svc
}

func assertConfigRecorded(t *testing.T, svc *serviceplane.Service, path string) {
	t.Helper()
	want := []serviceplane.ConfigResolution{{Kind: orchestration.ConfigSourceParameter, Path: path, Version: configTestUpdated.Format(time.RFC3339Nano)}}
	if len(svc.Config) != 1 || svc.Config[0] != want[0] {
		t.Fatalf("Config = %+v, want %+v", svc.Config, want)
	}
	raw, err := json.Marshal(svc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), configTestDBURL) || strings.Contains(string(raw), "listen = 8080") {
		t.Fatalf("the service record carries a resolved value: %s", raw)
	}
}

func TestContainerLauncher_Launch_ParameterEnv(t *testing.T) {
	fake := measuringEngine()
	reader, authz := configTestReader(), configTestAuthorizer()
	l := configTestLauncher(t, fake, reader, authz)
	svc := withParameterEnv(configTestService())
	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(fake.runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(fake.runs))
	}
	run := fake.runs[0]
	if run.Env["DB_URL"] != configTestDBURL || run.Env["LOG_LEVEL"] != "info" {
		t.Fatalf("env = %v, want the parameter and the literal", run.Env)
	}
	if run.Env[serviceEnvSVID] == "" {
		t.Fatal("the identity environment was dropped")
	}
	if len(run.ConfigRefs) != 0 || run.ConfigResolver != nil {
		t.Fatalf("the engine was handed unresolved references: %+v", run.ConfigRefs)
	}
	if len(reader.reads) != 1 || reader.reads[0] != "acme:/web/db-url" {
		t.Fatalf("reads = %v, want the service tenant's parameter", reader.reads)
	}
	if len(authz.subjects) != 1 || authz.subjects[0].ID != configTestPrincipal || authz.subjects[0].TenantID != "acme" ||
		len(authz.subjects[0].Roles) != 1 || authz.subjects[0].Roles[0] != "reader" {
		t.Fatalf("authorized subjects = %+v, want the service's bound role", authz.subjects)
	}
	assertConfigRecorded(t, svc, "/web/db-url")
}

func TestContainerLauncher_Launch_ParameterFiles(t *testing.T) {
	fake := measuringEngine()
	l := configTestLauncher(t, fake, configTestReader(), configTestAuthorizer())
	svc := withParameterVolume(configTestService())
	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	run := fake.runs[0]
	if len(run.Volumes) != 1 || run.Volumes[0].Name != serviceVolumeName("acme", "web", "data") {
		t.Fatalf("volumes = %+v, want only the data volume claimed", run.Volumes)
	}
	var mount *orchestration.ContainerMount
	for i := range run.Mounts {
		if run.Mounts[i].Target == "/etc/web" {
			mount = &run.Mounts[i]
		}
	}
	if mount == nil || !mount.ReadOnly || mount.Type != orchestration.MountTypeBind {
		t.Fatalf("mounts = %+v, want /etc/web bound read-only", run.Mounts)
	}
	if !strings.HasPrefix(mount.Source, l.configDir(svc)+string(filepath.Separator)) {
		t.Fatalf("mount source %s outside the instance's config directory", mount.Source)
	}
	file := filepath.Join(mount.Source, "conf")
	data, err := os.ReadFile(file)
	if err != nil || string(data) != configTestConf {
		t.Fatalf("parameter file = %q, %v", data, err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o400 {
		t.Fatalf("parameter file mode = %v, %v; want 0400", info.Mode().Perm(), err)
	}
	dirInfo, err := os.Stat(l.configDir(svc))
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("config directory mode = %v, %v; want 0700", dirInfo.Mode().Perm(), err)
	}
	assertConfigRecorded(t, svc, "/web/conf")

	if err := l.Halt(context.Background(), svc); err != nil {
		t.Fatalf("Halt: %v", err)
	}
	if _, err := os.Stat(l.configDir(svc)); !os.IsNotExist(err) {
		t.Fatalf("config directory after halt: %v, want removed", err)
	}
}

func TestContainerLauncher_Launch_UnresolvedParameterStartsNothing(t *testing.T) {
	cases := map[string]struct {
		mutate func(*containerLauncher, *serviceplane.Service, *fakeParameterReader, *fakeRoleAuthorizer)
	}{
		"missing parameter": {func(_ *containerLauncher, _ *serviceplane.Service, r *fakeParameterReader, _ *fakeRoleAuthorizer) {
			delete(r.values, "acme:/web/conf")
		}},
		"another tenant's parameter": {func(_ *containerLauncher, _ *serviceplane.Service, r *fakeParameterReader, _ *fakeRoleAuthorizer) {
			r.values["globex:/web/conf"] = r.values["acme:/web/conf"]
			delete(r.values, "acme:/web/conf")
		}},
		"role not granted": {func(_ *containerLauncher, _ *serviceplane.Service, _ *fakeParameterReader, a *fakeRoleAuthorizer) {
			a.allow = map[string]bool{"globex:reader": true}
		}},
		"role not bound": {func(_ *containerLauncher, s *serviceplane.Service, _ *fakeParameterReader, _ *fakeRoleAuthorizer) {
			s.Grants = nil
		}},
		"bound to another role": {func(_ *containerLauncher, s *serviceplane.Service, _ *fakeParameterReader, _ *fakeRoleAuthorizer) {
			s.Grants[serviceplane.GrantRBAC] = "admin@" + configTestPrincipal
		}},
		"no parameter store": {func(l *containerLauncher, _ *serviceplane.Service, _ *fakeParameterReader, _ *fakeRoleAuthorizer) {
			l.parameters = func() serviceParameterReader { return (*fakeParameterReader)(nil) }
		}},
		"no authorizer": {func(l *containerLauncher, _ *serviceplane.Service, _ *fakeParameterReader, _ *fakeRoleAuthorizer) {
			l.authorizer = nil
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := measuringEngine()
			reader, authz := configTestReader(), configTestAuthorizer()
			l := configTestLauncher(t, fake, reader, authz)
			svc := withParameterVolume(withParameterEnv(configTestService()))
			svc.Endpoint = "prior:1"
			tc.mutate(l, svc, reader, authz)
			err := l.Launch(context.Background(), svc)
			if !errors.Is(err, orchestration.ErrConfigUnresolved) {
				t.Fatalf("Launch = %v, want ErrConfigUnresolved", err)
			}
			var unresolved *ConfigUnresolvedError
			if !errors.As(err, &unresolved) || unresolved.Tenant != "acme" || unresolved.Service != "web" {
				t.Fatalf("Launch = %v, want a ConfigUnresolvedError naming acme/web", err)
			}
			if len(fake.handed) != 1 || len(fake.runs) != 0 {
				t.Fatalf("handed %d started %d, want the references measured once and nothing started", len(fake.handed), len(fake.runs))
			}
			// The name is freed before the launch, and again after it failed.
			name := serviceContainerName(svc)
			if len(fake.pulled) != 1 || len(fake.removed) != 2 || fake.removed[0] != name || fake.removed[1] != name {
				t.Fatalf("pulled %v removed %v, want one pull and only %s removed", fake.pulled, fake.removed, name)
			}
			if _, err := os.Stat(l.configDir(svc)); !os.IsNotExist(err) {
				t.Fatalf("config directory left behind: %v", err)
			}
			if svc.Config != nil || svc.Endpoint != "prior:1" {
				t.Fatalf("a failed launch recorded config %+v endpoint %q", svc.Config, svc.Endpoint)
			}
			for _, read := range reader.reads {
				if !strings.HasPrefix(read, "acme:") {
					t.Fatalf("read %s outside the service's tenant", read)
				}
			}
		})
	}
}

// measuringServiceContainers resolves references itself, as the attesting
// runtime does after it measures: it records the spec as handed to it.
type measuringServiceContainers struct {
	fakeServiceContainers
	handed []*orchestration.ContainerSpec
}

func (m *measuringServiceContainers) ResolvesConfigAfterMeasure() bool { return true }

func (m *measuringServiceContainers) Run(ctx context.Context, spec *orchestration.ContainerSpec) (string, error) {
	m.handed = append(m.handed, spec)
	launch, err := orchestration.ResolveContainerConfig(ctx, spec)
	if err != nil {
		return "", err
	}
	return m.fakeServiceContainers.Run(ctx, launch)
}

func measuringEngine() *measuringServiceContainers {
	return &measuringServiceContainers{fakeServiceContainers: fakeServiceContainers{missing: true}}
}

func TestContainerLauncher_Launch_MeasuringEngineResolves(t *testing.T) {
	engine := measuringEngine()
	reader := configTestReader()
	l := configTestLauncher(t, engine, reader, configTestAuthorizer())
	svc := withParameterEnv(configTestService())
	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(engine.handed) != 1 {
		t.Fatalf("handed = %d, want 1", len(engine.handed))
	}
	handed := engine.handed[0]
	if len(handed.ConfigRefs) != 1 || handed.ConfigRefs[0].Path != "/web/db-url" || handed.ConfigRefs[0].Env != "DB_URL" {
		t.Fatalf("handed refs = %+v, want the reference unresolved", handed.ConfigRefs)
	}
	if _, ok := handed.Env["DB_URL"]; ok {
		t.Fatal("the launcher resolved before the measuring engine")
	}
	if engine.runs[0].Env["DB_URL"] != configTestDBURL {
		t.Fatalf("started env = %v, want the resolved parameter", engine.runs[0].Env)
	}
	assertConfigRecorded(t, svc, "/web/db-url")
}

// TestContainerLauncher_Launch_UnmeasuredEngineReadsNoParameter: an engine
// that does not measure a launch starts no unit that references a parameter.
// Nothing is read, and neither the engine nor the instance's identity is
// touched.
func TestContainerLauncher_Launch_UnmeasuredEngineReadsNoParameter(t *testing.T) {
	for name, with := range map[string]func(*serviceplane.Service) *serviceplane.Service{
		"environment": withParameterEnv,
		"volume":      withParameterVolume,
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeServiceContainers{missing: true}
			reader, authz := configTestReader(), configTestAuthorizer()
			l := configTestLauncher(t, fake, reader, authz)
			svc := with(configTestService())
			err := l.Launch(context.Background(), svc)
			if !errors.Is(err, orchestration.ErrConfigUnresolved) || !errors.Is(err, errServiceUnenforceable) {
				t.Fatalf("Launch = %v, want ErrConfigUnresolved and errServiceUnenforceable", err)
			}
			if len(reader.reads) != 0 || len(authz.subjects) != 0 {
				t.Fatalf("an unmeasured launch read %v and authorized %+v", reader.reads, authz.subjects)
			}
			if len(fake.pulled) != 0 || len(fake.runs) != 0 || len(fake.removed) != 0 {
				t.Fatalf("engine touched: pulled %v runs %d removed %v", fake.pulled, len(fake.runs), fake.removed)
			}
			for _, dir := range []string{l.configDir(svc), l.credentialDir(svc)} {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatalf("%s written by a refused launch: %v", dir, err)
				}
			}
			if svc.Config != nil {
				t.Fatalf("a refused launch recorded config %+v", svc.Config)
			}
		})
	}
}

// TestContainerLauncher_Launch_LiteralEnvOnAnUnmeasuredEngine: a unit with
// literal values only needs no measured launch.
func TestContainerLauncher_Launch_LiteralEnvOnAnUnmeasuredEngine(t *testing.T) {
	fake := &fakeServiceContainers{missing: true}
	l := configTestLauncher(t, fake, configTestReader(), configTestAuthorizer())
	svc := withParameterEnv(configTestService())
	svc.Manifest.Env = svc.Manifest.Env[:1]
	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(fake.runs) != 1 || fake.runs[0].Env["LOG_LEVEL"] != "info" {
		t.Fatalf("runs = %+v, want one with the literal value", fake.runs)
	}
}

// TestContainerLauncher_Launch_RefusedUnitReadsNoParameter: a unit this node
// cannot run whole is refused before any parameter is authorized or read,
// on a plain and on a measuring engine.
func TestContainerLauncher_Launch_RefusedUnitReadsNoParameter(t *testing.T) {
	image := serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}
	plain := &fakeServiceContainers{missing: true}
	measuring := measuringEngine()
	for name, tc := range map[string]struct {
		engine serviceContainers
		calls  *fakeServiceContainers
	}{
		"plain engine":     {plain, plain},
		"measuring engine": {measuring, &measuring.fakeServiceContainers},
	} {
		t.Run(name, func(t *testing.T) {
			reader, authz := configTestReader(), configTestAuthorizer()
			l := configTestLauncher(t, tc.engine, reader, authz)
			svc := withParameterVolume(withParameterEnv(configTestService()))
			svc.Manifest.Containers = []serviceplane.Container{
				{Name: "migrate", Role: serviceplane.RoleInit, Image: image},
				{Name: "web", Role: serviceplane.RoleMain, Image: image},
				{Name: "proxy", Role: serviceplane.RoleSidecar, Image: image},
			}
			if err := l.Launch(context.Background(), svc); !errors.Is(err, errServiceUnenforceable) {
				t.Fatalf("Launch = %v, want errServiceUnenforceable", err)
			}
			if len(reader.reads) != 0 || len(authz.subjects) != 0 {
				t.Fatalf("a refused unit read %v and authorized %+v", reader.reads, authz.subjects)
			}
			if len(tc.calls.pulled) != 0 || len(tc.calls.runs) != 0 || len(tc.calls.removed) != 0 {
				t.Fatalf("engine touched: pulled %v runs %d removed %v", tc.calls.pulled, len(tc.calls.runs), tc.calls.removed)
			}
			if _, err := os.Stat(l.configDir(svc)); !os.IsNotExist(err) {
				t.Fatalf("config directory left behind: %v", err)
			}
			if svc.Config != nil {
				t.Fatalf("a refused launch recorded config %+v", svc.Config)
			}
		})
	}
}

// failingServiceContainers is a measuring engine that fails the call failOn
// names. It records whether the instance's parameter file was on the host
// when that call failed.
type failingServiceContainers struct {
	*measuringServiceContainers
	failOn    string
	file      string
	delivered bool
}

var errEngineTest = errors.New("engine failed")

func (f *failingServiceContainers) fail(op string) error {
	if op != f.failOn {
		return nil
	}
	_, err := os.Stat(f.file)
	f.delivered = err == nil
	return errEngineTest
}

func (f *failingServiceContainers) Pull(ctx context.Context, image string) error {
	return errors.Join(f.measuringServiceContainers.Pull(ctx, image), f.fail("pull"))
}

func (f *failingServiceContainers) Remove(ctx context.Context, id string) error {
	if err := f.fail("remove"); err != nil {
		return err
	}
	return f.measuringServiceContainers.Remove(ctx, id)
}

func (f *failingServiceContainers) Run(ctx context.Context, spec *orchestration.ContainerSpec) (string, error) {
	id, err := f.measuringServiceContainers.Run(ctx, spec)
	return id, errors.Join(err, f.fail("run"))
}

// TestContainerLauncher_Launch_FailedRelaunchKeepsParameterFiles: a relaunch
// that fails to pull, or to remove the prior container, leaves the parameter
// files that container still mounts, and what the service recorded.
func TestContainerLauncher_Launch_FailedRelaunchKeepsParameterFiles(t *testing.T) {
	for _, op := range []string{"pull", "remove"} {
		t.Run(op, func(t *testing.T) {
			engine := &failingServiceContainers{measuringServiceContainers: measuringEngine()}
			reader := configTestReader()
			l := configTestLauncher(t, engine, reader, configTestAuthorizer())
			svc := withParameterVolume(configTestService())
			if err := l.Launch(context.Background(), svc); err != nil {
				t.Fatalf("first launch: %v", err)
			}
			// The parameter volume is the only reference, so its file is in
			// the first subdirectory.
			file := filepath.Join(l.configDir(svc), "0", "conf")
			reader.values["acme:/web/conf"] = []byte("listen = 9090\n")
			engine.failOn = op
			if err := l.Launch(context.Background(), svc); !errors.Is(err, errEngineTest) {
				t.Fatalf("relaunch = %v, want the engine's error", err)
			}
			data, err := os.ReadFile(file)
			if err != nil || string(data) != configTestConf {
				t.Fatalf("the running instance's parameter file = %q, %v; want it unchanged", data, err)
			}
			if len(engine.runs) != 1 || len(reader.reads) != 1 {
				t.Fatalf("runs %d reads %v, want only the first launch's", len(engine.runs), reader.reads)
			}
			assertConfigRecorded(t, svc, "/web/conf")
		})
	}
}

// TestContainerLauncher_Launch_FailedRunRemovesParameterFiles: a launch
// whose parameters resolved, and whose engine then fails to run it, leaves
// no parameter file on the host and records nothing.
func TestContainerLauncher_Launch_FailedRunRemovesParameterFiles(t *testing.T) {
	engine := &failingServiceContainers{measuringServiceContainers: measuringEngine(), failOn: "run"}
	l := configTestLauncher(t, engine, configTestReader(), configTestAuthorizer())
	svc := withParameterVolume(configTestService())
	svc.Endpoint = "prior:1"
	engine.file = filepath.Join(l.configDir(svc), "0", "conf")
	if err := l.Launch(context.Background(), svc); !errors.Is(err, errEngineTest) {
		t.Fatalf("Launch = %v, want the engine's error", err)
	}
	if !engine.delivered {
		t.Fatal("no parameter file on the host when the run failed")
	}
	if _, err := os.Stat(l.configDir(svc)); !os.IsNotExist(err) {
		t.Fatalf("config directory left behind: %v", err)
	}
	if svc.Config != nil || svc.Endpoint != "prior:1" {
		t.Fatalf("a failed launch recorded config %+v endpoint %q", svc.Config, svc.Endpoint)
	}
}
