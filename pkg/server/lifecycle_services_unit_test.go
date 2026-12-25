package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// sandboxEngine is a recording engine with sandboxes (serviceSandboxes):
// every call is appended to events, in call order, naming a container by
// its name within the unit (the part after the instance's name).
type sandboxEngine struct {
	instance string
	events   []string
	// pullErr fails every Pull; onEvent, when set, sees each event as it
	// is recorded.
	pullErr   error
	onEvent   func(event string)
	sandboxes []*orchestration.ContainerSpec
	// create, when set, is what CreateSandbox answers in place of sb-1;
	// run is what RunInSandbox answers for a container in place of its
	// name and runErr.
	create *engineAnswer
	run    map[string]engineAnswer
	// joined maps each started container to the sandbox it joined; specs
	// holds its spec.
	joined map[string]string
	specs  map[string]*orchestration.ContainerSpec
	// exitCodes answers Wait per container; waitErr fails every Wait.
	exitCodes map[string]int
	waitErr   error
	// runErr fails RunInSandbox for a container, which the engine still
	// reports created.
	runErr map[string]error
	// exited and gone answer IsRunning per container; inspectErr fails it.
	exited     map[string]bool
	gone       map[string]bool
	inspectErr error

	// execMu guards the fields below: probes run commands at the same time
	// as each other and as every other call.
	execMu sync.Mutex
	// execExit answers Exec per container; execErr fails it.
	execExit map[string]int
	execErr  map[string]error
	// execs lists each command run, as container and command.
	execs []string
}

// Exec records the command and answers as execErr and execExit say.
func (e *sandboxEngine) Exec(_ context.Context, id string, spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	name := e.short(id)
	e.execMu.Lock()
	defer e.execMu.Unlock()
	e.execs = append(e.execs, name+": "+strings.Join(spec.Cmd, " "))
	if err := e.execErr[name]; err != nil {
		return nil, err
	}
	return &orchestration.ExecResult{ExitCode: e.execExit[name], Stdout: "output of the command"}, nil
}

// execAnswers sets what the commands run in container exit with, or fail
// with when err is set.
func (e *sandboxEngine) execAnswers(container string, code int, err error) {
	e.execMu.Lock()
	defer e.execMu.Unlock()
	if e.execExit == nil {
		e.execExit, e.execErr = map[string]int{}, map[string]error{}
	}
	e.execExit[container], e.execErr[container] = code, err
}

// executed lists the commands run since the last call.
func (e *sandboxEngine) executed() []string {
	e.execMu.Lock()
	defer e.execMu.Unlock()
	out := e.execs
	e.execs = nil
	return out
}

// engineAnswer is an ID and an error an engine call answers.
type engineAnswer struct {
	id  string
	err error
}

var _ serviceSandboxes = (*sandboxEngine)(nil)

func newSandboxEngine(svc *serviceplane.Service) *sandboxEngine {
	return &sandboxEngine{
		instance:  serviceInstanceName(svc),
		joined:    map[string]string{},
		specs:     map[string]*orchestration.ContainerSpec{},
		exitCodes: map[string]int{},
		runErr:    map[string]error{},
		run:       map[string]engineAnswer{},
		exited:    map[string]bool{},
		gone:      map[string]bool{},
	}
}

func (e *sandboxEngine) short(id string) string {
	if id == e.instance {
		return "sandbox"
	}
	return strings.TrimPrefix(id, e.instance+"-")
}

func (e *sandboxEngine) record(format string, args ...any) {
	ev := fmt.Sprintf(format, args...)
	e.events = append(e.events, ev)
	if e.onEvent != nil {
		e.onEvent(ev)
	}
}

func (e *sandboxEngine) Pull(_ context.Context, image string) error {
	e.record("pull %s", image)
	return e.pullErr
}

func (e *sandboxEngine) Run(_ context.Context, spec *orchestration.ContainerSpec) (string, error) {
	e.record("run-alone %s", e.short(spec.Name))
	return spec.Name, nil
}

func (e *sandboxEngine) Stop(_ context.Context, id string) error {
	e.record("stop %s", e.short(id))
	return nil
}

func (e *sandboxEngine) Remove(_ context.Context, id string) error {
	e.record("remove %s", e.short(id))
	return nil
}

func (e *sandboxEngine) IsRunning(_ context.Context, id string) (bool, error) {
	name := e.short(id)
	e.record("inspect %s", name)
	if e.gone[name] {
		return false, &orchestration.ContainerNotFoundError{ContainerID: id}
	}
	if e.inspectErr != nil {
		return false, e.inspectErr
	}
	return !e.exited[name], nil
}

func (e *sandboxEngine) ExitCode(_ context.Context, id string) (int, bool, error) {
	name := e.short(id)
	e.record("exit-code %s", name)
	if e.gone[name] {
		return 0, false, &orchestration.ContainerNotFoundError{ContainerID: id}
	}
	if e.inspectErr != nil {
		return 0, false, e.inspectErr
	}
	return e.exitCodes[name], e.exited[name], nil
}

func (e *sandboxEngine) CreateSandbox(_ context.Context, spec *orchestration.ContainerSpec) (string, error) {
	e.record("create-sandbox %s", e.short(spec.Name))
	e.sandboxes = append(e.sandboxes, spec)
	if e.create != nil {
		return e.create.id, e.create.err
	}
	return "sb-1", nil
}

func (e *sandboxEngine) RunInSandbox(_ context.Context, sandboxID string, spec *orchestration.ContainerSpec) (string, error) {
	name := e.short(spec.Name)
	e.record("run %s", name)
	e.joined[name] = sandboxID
	e.specs[name] = spec
	if a, ok := e.run[name]; ok {
		return a.id, a.err
	}
	return spec.Name, e.runErr[name]
}

func (e *sandboxEngine) Wait(_ context.Context, id string) (int, error) {
	name := e.short(id)
	e.record("wait %s", name)
	if e.waitErr != nil {
		return 0, e.waitErr
	}
	return e.exitCodes[name], nil
}

func (e *sandboxEngine) RemoveSandbox(_ context.Context, id string) error {
	if id != "sb-1" {
		id = e.short(id)
	}
	e.record("remove-sandbox %s", id)
	return nil
}

// index is the position of the first event equal to want, or -1.
func (e *sandboxEngine) index(want string) int {
	return slices.Index(e.events, want)
}

// started lists the containers RunInSandbox started, in start order.
func (e *sandboxEngine) started() []string {
	var out []string
	for _, ev := range e.events {
		if name, ok := strings.CutPrefix(ev, "run "); ok {
			out = append(out, name)
		}
	}
	return out
}

// unitService is acme/web on the test node, a unit of the given containers
// with one published port and one declared volume.
func unitService(containers ...serviceplane.Container) *serviceplane.Service {
	svc := &serviceplane.Service{Tenant: "acme", Name: "web", Slot: "a", Node: testServiceNode}
	svc.Manifest.Tenant, svc.Manifest.Name = svc.Tenant, svc.Name
	svc.Manifest.Containers = containers
	svc.Manifest.Ports = []serviceplane.Port{{Name: "http", Port: 8080, Protocol: "tcp"}}
	svc.Manifest.Volumes = []serviceplane.Volume{{Name: "data", MountPath: "/data", SizeBytes: 1 << 20}}
	svc.Manifest.Resources = serviceplane.Resources{MilliCPU: 250, MemoryBytes: 64 << 20}
	svc.Manifest.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "ro-root", Network: "egress-allow"}
	return svc
}

func unitContainer(name string, role serviceplane.ContainerRole) serviceplane.Container {
	return serviceplane.Container{Name: name, Role: role, Image: serviceplane.Image{Reference: "registry.example/" + name, Digest: "sha256:" + name}}
}

// fullUnit lists the main first, so the launch order cannot come from the
// list order alone.
func fullUnit() *serviceplane.Service {
	return unitService(
		unitContainer("web", serviceplane.RoleMain),
		unitContainer("migrate", serviceplane.RoleInit),
		unitContainer("proxy", serviceplane.RoleSidecar),
		unitContainer("seed", serviceplane.RoleInit),
	)
}

// Each init container runs, in manifest order, to exit 0 before the next
// container starts; the sidecars and the main start only after the last.
func TestContainerLauncher_InitRunsInOrderBeforeMain(t *testing.T) {
	svc := fullUnit()
	engine := newSandboxEngine(svc)
	l := testLauncher(t, engine)
	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if got, want := engine.started(), []string{"migrate", "seed", "proxy", "web"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("start order %v, want %v", got, want)
	}
	order := []string{"create-sandbox sandbox", "run migrate", "wait migrate", "remove migrate", "run seed", "wait seed", "remove seed", "run proxy", "run web"}
	// After the leftovers of an earlier instance are removed, the launch
	// runs exactly this sequence.
	create := engine.index("create-sandbox sandbox")
	if got := engine.events[create:]; !reflect.DeepEqual(got, order) {
		t.Fatalf("launch events %v, want %v", got, order)
	}
	// Every image is pulled, by digest, before the sandbox exists.
	for _, name := range []string{"web", "migrate", "proxy", "seed"} {
		if i := engine.index("pull registry.example/" + name + "@sha256:" + name); i < 0 || i > create {
			t.Fatalf("pull of %s at %d, want before the sandbox at %d; events %v", name, i, create, engine.events)
		}
	}
	if svc.Endpoint == "" {
		t.Fatal("a launched unit has no endpoint")
	}
}

// An init container that exits non-zero, or whose wait fails, and a
// container that fails to start, stop the launch: what started is stopped
// and removed, the sandbox is removed, and nothing later starts.
func TestContainerLauncher_FailedInitStartsNothingElse(t *testing.T) {
	t.Run("init exits non-zero", func(t *testing.T) {
		svc := fullUnit()
		engine := newSandboxEngine(svc)
		engine.exitCodes["migrate"] = 3
		err := testLauncher(t, engine).Launch(context.Background(), svc)
		var failed *serviceplane.UnitInitFailedError
		if !errors.As(err, &failed) {
			t.Fatalf("Launch = %v, want UnitInitFailedError", err)
		}
		if want := (serviceplane.UnitInitFailedError{Tenant: "acme", Name: "web", Container: "migrate", ExitCode: 3}); *failed != want {
			t.Fatalf("error %+v, want %+v", *failed, want)
		}
		if !errors.Is(err, serviceplane.ErrLaunch) {
			t.Fatalf("Launch = %v, want ErrLaunch", err)
		}
		if got := engine.started(); !reflect.DeepEqual(got, []string{"migrate"}) {
			t.Fatalf("started %v after a failed init, want only migrate", got)
		}
		assertUnwound(t, engine, "migrate")
		if svc.Endpoint != "" {
			t.Fatalf("a failed launch recorded endpoint %q", svc.Endpoint)
		}
	})
	t.Run("wait fails", func(t *testing.T) {
		svc := fullUnit()
		engine := newSandboxEngine(svc)
		engine.waitErr = context.DeadlineExceeded
		err := testLauncher(t, engine).Launch(context.Background(), svc)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Launch = %v, want the wait's error", err)
		}
		if got := engine.started(); !reflect.DeepEqual(got, []string{"migrate"}) {
			t.Fatalf("started %v after a failed wait, want only migrate", got)
		}
		assertUnwound(t, engine, "migrate")
	})
	t.Run("main fails to start", func(t *testing.T) {
		svc := fullUnit()
		engine := newSandboxEngine(svc)
		startErr := errors.New("image verification failed")
		engine.runErr["web"] = startErr
		err := testLauncher(t, engine).Launch(context.Background(), svc)
		if !errors.Is(err, startErr) {
			t.Fatalf("Launch = %v, want the start's error", err)
		}
		assertUnwound(t, engine, "proxy", "web")
	})
}

// A failed launch removes only the sandbox and the containers whose IDs the
// engine answered. An empty ID means the engine created nothing, perhaps
// because a competing launch holds the name: removing by the name would
// remove the competing launch's sandbox or container. An empty ID without
// an error fails the launch all the same.
func TestContainerLauncher_UnansweredCreateRemovesNothing(t *testing.T) {
	taken := errors.New("the name is in use")
	after := func(engine *sandboxEngine, event string) []string {
		t.Helper()
		i := engine.index(event)
		if i < 0 {
			t.Fatalf("no %q event; events %v", event, engine.events)
		}
		return engine.events[i+1:]
	}
	createCases := []struct {
		name   string
		answer engineAnswer
		// removed is the sandbox ID removed after the create, or "".
		removed string
	}{
		{name: "no ID with an error", answer: engineAnswer{err: taken}},
		{name: "an ID with an error", answer: engineAnswer{id: "sb-2", err: taken}, removed: "sb-2"},
		{name: "no ID and no error", answer: engineAnswer{}},
	}
	for _, tc := range createCases {
		t.Run("create: "+tc.name, func(t *testing.T) {
			svc := fullUnit()
			engine := newSandboxEngine(svc)
			engine.create = &tc.answer
			err := testLauncher(t, engine).Launch(context.Background(), svc)
			if err == nil || (tc.answer.err != nil && !errors.Is(err, tc.answer.err)) {
				t.Fatalf("Launch = %v, want the create's failure", err)
			}
			tail := after(engine, "create-sandbox sandbox")
			var removes []string
			for _, ev := range tail {
				if strings.HasPrefix(ev, "remove-sandbox ") {
					removes = append(removes, ev)
				}
			}
			var want []string
			if tc.removed != "" {
				want = []string{"remove-sandbox " + tc.removed}
			}
			if !reflect.DeepEqual(removes, want) {
				t.Fatalf("after the create: sandbox removals %v, want %v; events %v", removes, want, engine.events)
			}
			if got := engine.started(); len(got) != 0 {
				t.Fatalf("started %v without a sandbox", got)
			}
		})
	}
	runCases := []struct {
		name   string
		answer engineAnswer
	}{
		{name: "no ID with an error", answer: engineAnswer{err: taken}},
		{name: "no ID and no error", answer: engineAnswer{}},
	}
	for _, tc := range runCases {
		t.Run("run: "+tc.name, func(t *testing.T) {
			svc := fullUnit()
			engine := newSandboxEngine(svc)
			engine.run["web"] = tc.answer
			err := testLauncher(t, engine).Launch(context.Background(), svc)
			if err == nil || (tc.answer.err != nil && !errors.Is(err, tc.answer.err)) {
				t.Fatalf("Launch = %v, want the start's failure", err)
			}
			tail := after(engine, "run web")
			if slices.Contains(tail, "stop web") || slices.Contains(tail, "remove web") {
				t.Fatalf("the launch removed a container it was given no ID for; events %v", engine.events)
			}
			// The sidecar started before it, and the sandbox, are removed.
			assertUnwound(t, engine, "proxy")
		})
	}
}

// hangingEngine is a sandboxEngine whose Wait blocks until its context is
// done.
type hangingEngine struct{ *sandboxEngine }

func (e hangingEngine) Wait(ctx context.Context, id string) (int, error) {
	e.record("wait %s", e.short(id))
	<-ctx.Done()
	return 0, ctx.Err()
}

// A hung init container ends the launch at the launcher's limit, although
// the launch's own context has no deadline; the launch unwinds and starts
// no main or sidecar.
func TestContainerLauncher_HungInitIsBounded(t *testing.T) {
	svc := fullUnit()
	engine := newSandboxEngine(svc)
	l := testLauncher(t, hangingEngine{engine})
	l.initTimeout = 20 * time.Millisecond
	start := time.Now()
	err := l.Launch(context.Background(), svc)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Launch = %v, want the init limit's DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Launch took %s with a 20ms init limit", elapsed)
	}
	assertUnwound(t, engine, "migrate")
	if got := engine.started(); !reflect.DeepEqual(got, []string{"migrate"}) {
		t.Fatalf("started %v, want only the hung init container", got)
	}
}

// standaloneEngine is fakeServiceContainers, an engine without sandboxes,
// whose Pull can fail and whose Run can be replaced.
type standaloneEngine struct {
	*fakeServiceContainers
	pullErr error
	// run, when set, answers Run in place of the fake.
	run func(ctx context.Context, spec *orchestration.ContainerSpec) (string, error)
}

func (e *standaloneEngine) Pull(ctx context.Context, image string) error {
	if e.pullErr != nil {
		return e.pullErr
	}
	return e.fakeServiceContainers.Pull(ctx, image)
}

func (e *standaloneEngine) Run(ctx context.Context, spec *orchestration.ContainerSpec) (string, error) {
	if e.run != nil {
		return e.run(ctx, spec)
	}
	return e.fakeServiceContainers.Run(ctx, spec)
}

// A launch that fails after the identity was delivered removes the
// delivered credentials from the host with its containers, also when its
// context ended during the failing call.
func TestContainerLauncher_FailedLaunchRemovesCredentials(t *testing.T) {
	failure := errors.New("engine failure")
	cases := []struct {
		name string
		// engine builds the engine for svc; cancel ends the launch's
		// context.
		engine func(svc *serviceplane.Service, cancel context.CancelFunc) serviceContainers
		unit   func() *serviceplane.Service
	}{
		{name: "standalone: pull fails", unit: standaloneUnit, engine: func(*serviceplane.Service, context.CancelFunc) serviceContainers {
			return &standaloneEngine{fakeServiceContainers: &fakeServiceContainers{}, pullErr: failure}
		}},
		{name: "standalone: run fails", unit: standaloneUnit, engine: func(*serviceplane.Service, context.CancelFunc) serviceContainers {
			return &standaloneEngine{fakeServiceContainers: &fakeServiceContainers{},
				run: func(context.Context, *orchestration.ContainerSpec) (string, error) { return "", failure }}
		}},
		{name: "standalone: run fails as the context ends", unit: standaloneUnit, engine: func(_ *serviceplane.Service, cancel context.CancelFunc) serviceContainers {
			return &standaloneEngine{fakeServiceContainers: &fakeServiceContainers{},
				run: func(ctx context.Context, _ *orchestration.ContainerSpec) (string, error) {
					cancel()
					return "", ctx.Err()
				}}
		}},
		{name: "sandbox: pull fails", unit: fullUnit, engine: func(svc *serviceplane.Service, _ context.CancelFunc) serviceContainers {
			e := newSandboxEngine(svc)
			e.pullErr = failure
			return e
		}},
		{name: "sandbox: create fails", unit: fullUnit, engine: func(svc *serviceplane.Service, _ context.CancelFunc) serviceContainers {
			e := newSandboxEngine(svc)
			e.create = &engineAnswer{err: failure}
			return e
		}},
		{name: "sandbox: init exits 3", unit: fullUnit, engine: func(svc *serviceplane.Service, _ context.CancelFunc) serviceContainers {
			e := newSandboxEngine(svc)
			e.exitCodes["migrate"] = 3
			return e
		}},
		{name: "sandbox: main fails to start", unit: fullUnit, engine: func(svc *serviceplane.Service, _ context.CancelFunc) serviceContainers {
			e := newSandboxEngine(svc)
			e.runErr["web"] = failure
			return e
		}},
		{name: "sandbox: main fails to start as the context ends", unit: fullUnit, engine: func(svc *serviceplane.Service, cancel context.CancelFunc) serviceContainers {
			e := newSandboxEngine(svc)
			e.runErr["web"] = context.Canceled
			e.onEvent = func(ev string) {
				if ev == "run web" {
					cancel()
				}
			}
			return e
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := tc.unit()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			l := testLauncher(t, tc.engine(svc, cancel))
			if err := l.Launch(ctx, svc); err == nil {
				t.Fatal("Launch succeeded, want its failure")
			}
			if _, err := os.Stat(l.credentialDir(svc)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("credentials after a failed launch: stat = %v, want them removed", err)
			}
		})
	}
	for name, engine := range map[string]func(*serviceplane.Service) serviceContainers{
		"standalone": func(*serviceplane.Service) serviceContainers { return &fakeServiceContainers{} },
		"sandbox":    func(svc *serviceplane.Service) serviceContainers { return newSandboxEngine(svc) },
	} {
		t.Run(name+": launched", func(t *testing.T) {
			svc := fullUnit()
			if name == "standalone" {
				svc = standaloneUnit()
			}
			l := testLauncher(t, engine(svc))
			if err := l.Launch(context.Background(), svc); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if _, err := os.Stat(filepath.Join(l.credentialDir(svc), "svid.pem")); err != nil {
				t.Fatalf("credentials after a launch: %v, want them delivered", err)
			}
		})
	}
}

// A launch that fails after a later launch of the same instance replaced
// its credentials leaves the later launch's credentials, which have the
// same path.
func TestContainerLauncher_FailedLaunchKeepsANewerDelivery(t *testing.T) {
	ctx := context.Background()
	svc := standaloneUnit()
	engine := &standaloneEngine{fakeServiceContainers: &fakeServiceContainers{}}
	l := testLauncher(t, engine)
	first := errors.New("the first launch fails")
	engine.run = func(ctx context.Context, spec *orchestration.ContainerSpec) (string, error) {
		engine.run = nil
		second := *svc
		if err := l.Launch(ctx, &second); err != nil {
			t.Errorf("second launch: %v", err)
		}
		return "", first
	}
	if err := l.Launch(ctx, svc); !errors.Is(err, first) {
		t.Fatalf("first launch = %v, want its failure", err)
	}
	for _, file := range []string{"svid.pem", "tls.pem"} {
		if _, err := os.Stat(filepath.Join(l.credentialDir(svc), file)); err != nil {
			t.Fatalf("the second launch's %s: %v, want it kept", file, err)
		}
	}
}

// standaloneUnit is a unit of one main container, which runs alone on an
// engine without sandboxes.
func standaloneUnit() *serviceplane.Service {
	return unitService(unitContainer("web", serviceplane.RoleMain))
}

// assertUnwound checks that each named container was stopped and removed
// after the last start, and that the sandbox was removed after them.
func assertUnwound(t *testing.T, engine *sandboxEngine, names ...string) {
	t.Helper()
	lastRun := -1
	for i, ev := range engine.events {
		if strings.HasPrefix(ev, "run ") {
			lastRun = i
		}
	}
	tail := engine.events[lastRun+1:]
	sandbox := slices.Index(tail, "remove-sandbox sb-1")
	if sandbox < 0 {
		t.Fatalf("the sandbox was not removed; events %v", engine.events)
	}
	for _, name := range names {
		stop, remove := slices.Index(tail, "stop "+name), slices.Index(tail, "remove "+name)
		if stop < 0 || remove < 0 || remove > sandbox {
			t.Fatalf("%s not stopped and removed before the sandbox; events %v", name, engine.events)
		}
	}
}

// The main and sidecar containers join the instance's one sandbox, which
// holds the unit's network, ports and limits; each container mounts the
// unit's declared volumes and holds no network or ports of its own.
func TestContainerLauncher_MainAndSidecarJoinOneSandbox(t *testing.T) {
	svc := fullUnit()
	engine := newSandboxEngine(svc)
	if err := testLauncher(t, engine).Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(engine.sandboxes) != 1 {
		t.Fatalf("%d sandboxes created, want one", len(engine.sandboxes))
	}
	box := engine.sandboxes[0]
	if box.Name != serviceInstanceName(svc) || box.Network != string(orchestration.SandboxNetworkBridge) ||
		box.MemoryBytes != 64<<20 || box.MilliCPU != 250 {
		t.Fatalf("sandbox %+v", box)
	}
	if len(box.Ports) != 1 || !strings.HasSuffix(box.Ports[0], ":8080") || !strings.HasSuffix(svc.Endpoint, ":"+strings.TrimSuffix(box.Ports[0], ":8080")) {
		t.Fatalf("sandbox ports %v, endpoint %q", box.Ports, svc.Endpoint)
	}
	if box.Labels["quicbaas.service.tenant"] != "acme" || box.Labels["quicbaas.service.name"] != "web" {
		t.Fatalf("sandbox labels %v", box.Labels)
	}
	for _, name := range []string{"migrate", "seed", "proxy", "web"} {
		if engine.joined[name] != "sb-1" {
			t.Fatalf("%s joined sandbox %q, want sb-1", name, engine.joined[name])
		}
		spec := engine.specs[name]
		if spec.Name != serviceContainerName(svc, name) || spec.Image != "registry.example/"+name || spec.ImageDigest != "sha256:"+name {
			t.Fatalf("%s spec name/image = %q %q %q", name, spec.Name, spec.Image, spec.ImageDigest)
		}
		if spec.Network != "" || len(spec.Ports) != 0 || spec.MemoryBytes != 0 || spec.MilliCPU != 0 {
			t.Fatalf("%s holds the sandbox's network, ports or limits: %+v", name, spec)
		}
		// The sandbox holds the claims once for the unit: a claim on each
		// container would be refused as in use by the second.
		if len(spec.Volumes) != 0 {
			t.Fatalf("%s claims volumes %+v, want none: the sandbox holds them", name, spec.Volumes)
		}
		if !spec.ReadOnlyRootfs || !slices.Equal(spec.CapDrop, []string{"ALL"}) {
			t.Fatalf("%s lacks the unit's isolation: %+v", name, spec)
		}
	}
	if len(box.Volumes) != 1 || box.Volumes[0].Name != serviceVolumeName("acme", "web", "data") || box.Volumes[0].Target != "/data" {
		t.Fatalf("sandbox volumes %+v, want the unit's data volume at /data", box.Volumes)
	}
	// The sandbox's claims are a copy: changing them does not change the
	// service's manifest.
	box.Volumes[0].Target = "/elsewhere"
	if svc.Manifest.Volumes[0].MountPath != "/data" {
		t.Fatal("the sandbox spec shares the manifest's volumes")
	}
}

// Halt stops the main container, then the sidecars, and removes the
// sandbox last.
func TestContainerLauncher_HaltStopsSidecarsAfterMain(t *testing.T) {
	svc := unitService(
		unitContainer("proxy", serviceplane.RoleSidecar),
		unitContainer("web", serviceplane.RoleMain),
		unitContainer("logs", serviceplane.RoleSidecar),
	)
	engine := newSandboxEngine(svc)
	if err := testLauncher(t, engine).Halt(context.Background(), svc); err != nil {
		t.Fatalf("Halt: %v", err)
	}
	web, proxy, logs := engine.index("stop web"), engine.index("stop proxy"), engine.index("stop logs")
	if web < 0 || proxy <= web || logs <= web {
		t.Fatalf("stops in %v, want web before proxy and logs", engine.events)
	}
	if last := engine.events[len(engine.events)-1]; last != "remove-sandbox sandbox" {
		t.Fatalf("last event %q, want the sandbox removed; events %v", last, engine.events)
	}
	for _, name := range []string{"web", "proxy", "logs"} {
		if engine.index("remove "+name) < 0 {
			t.Fatalf("%s not removed; events %v", name, engine.events)
		}
	}
}

// Running answers true only while every main and sidecar container runs;
// an init container, which has exited by design, does not count.
func TestContainerLauncher_RunningNeedsEveryMainAndSidecar(t *testing.T) {
	inspectErr := errors.New("inspect failed")
	cases := []struct {
		name    string
		set     func(*sandboxEngine)
		want    bool
		wantErr error
	}{
		{name: "all run, init gone", set: func(e *sandboxEngine) { e.gone["migrate"], e.gone["seed"] = true, true }, want: true},
		{name: "sidecar exited", set: func(e *sandboxEngine) { e.exited["proxy"] = true }},
		{name: "main exited", set: func(e *sandboxEngine) { e.exited["web"] = true }},
		{name: "sidecar gone", set: func(e *sandboxEngine) { e.gone["proxy"] = true }},
		{name: "inspect fails", set: func(e *sandboxEngine) { e.inspectErr = inspectErr }, wantErr: inspectErr},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := fullUnit()
			engine := newSandboxEngine(svc)
			tc.set(engine)
			got, err := testLauncher(t, engine).Running(context.Background(), svc)
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("Running: err = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("Running = %v, want %v", got, tc.want)
			}
			if engine.index("inspect migrate") >= 0 || engine.index("inspect seed") >= 0 {
				t.Fatalf("Running inspected an init container: %v", engine.events)
			}
		})
	}
}

// In a sandbox a job instance has exited only when every main container
// has, with the first non-zero code in manifest order; the sidecars are
// never read, and a main that is gone ends the instance as gone.
func TestContainerLauncher_WaitReadsEveryMain(t *testing.T) {
	unit := func() *serviceplane.Service {
		return unitService(
			unitContainer("api", serviceplane.RoleMain),
			unitContainer("proxy", serviceplane.RoleSidecar),
			unitContainer("worker", serviceplane.RoleMain),
		)
	}
	cases := []struct {
		name     string
		set      func(*sandboxEngine)
		want     serviceplane.ExitStatus
		wantGone bool
	}{
		{name: "none exited"},
		{name: "one main exited", set: func(e *sandboxEngine) { e.exited["api"], e.exitCodes["api"] = true, 4 }},
		{name: "both exited", set: func(e *sandboxEngine) {
			e.exited["api"], e.exited["worker"] = true, true
			e.exitCodes["api"], e.exitCodes["worker"] = 0, 3
		}, want: serviceplane.ExitStatus{Exited: true, Code: 3}},
		{name: "both exited non-zero", set: func(e *sandboxEngine) {
			e.exited["api"], e.exited["worker"] = true, true
			e.exitCodes["api"], e.exitCodes["worker"] = 5, 3
		}, want: serviceplane.ExitStatus{Exited: true, Code: 5}},
		{name: "both exited 0", set: func(e *sandboxEngine) {
			e.exited["api"], e.exited["worker"] = true, true
		}, want: serviceplane.ExitStatus{Exited: true}},
		{name: "one main gone", set: func(e *sandboxEngine) {
			e.exited["api"] = true
			e.gone["worker"] = true
		}, wantGone: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := unit()
			engine := newSandboxEngine(svc)
			// The sidecar has exited with a code of its own: Wait never
			// reads it.
			engine.exited["proxy"], engine.exitCodes["proxy"] = true, 9
			if tc.set != nil {
				tc.set(engine)
			}
			got, err := testLauncher(t, engine).Wait(context.Background(), svc)
			if tc.wantGone {
				if !errors.Is(err, serviceplane.ErrInstanceGone) {
					t.Fatalf("Wait = %+v, %v, want ErrInstanceGone", got, err)
				}
			} else if err != nil || got != tc.want {
				t.Fatalf("Wait = %+v, %v, want %+v", got, err, tc.want)
			}
			if engine.index("exit-code proxy") >= 0 {
				t.Fatalf("Wait read the sidecar: %v", engine.events)
			}
		})
	}

	t.Run("no main", func(t *testing.T) {
		svc := unitService(unitContainer("proxy", serviceplane.RoleSidecar))
		engine := newSandboxEngine(svc)
		if _, err := testLauncher(t, engine).Wait(context.Background(), svc); !errors.Is(err, serviceplane.ErrInstanceGone) {
			t.Fatalf("Wait of a unit with no main = %v, want ErrInstanceGone", err)
		}
	})
}

// resolvingSandboxEngine is a sandbox engine that measures a launch: it
// resolves a container's parameter references when it starts it.
type resolvingSandboxEngine struct{ *sandboxEngine }

func (resolvingSandboxEngine) ResolvesConfigAfterMeasure() bool { return true }

func (e resolvingSandboxEngine) RunInSandbox(ctx context.Context, sandboxID string, spec *orchestration.ContainerSpec) (string, error) {
	if len(spec.ConfigRefs) > 0 {
		if spec.ConfigResolver == nil {
			return "", orchestration.ErrConfigUnresolved
		}
		if _, err := spec.ConfigResolver.ResolveConfig(ctx, spec.ConfigRefs); err != nil {
			return "", err
		}
	}
	return e.sandboxEngine.RunInSandbox(ctx, sandboxID, spec)
}

// A unit of more than one container that references parameters is refused
// before the engine, the identity or the parameter store is touched: its
// containers would each resolve them into the instance's one directory.
func TestContainerLauncher_UnitOfManyRefusesParameters(t *testing.T) {
	svc := withParameterEnv(fullUnit())
	svc.Manifest.Role = "reader"
	svc.Grants = map[serviceplane.GrantKind]string{serviceplane.GrantRBAC: "reader@" + configTestPrincipal}
	engine := newSandboxEngine(svc)
	reader := configTestReader()
	l := configTestLauncher(t, resolvingSandboxEngine{engine}, reader, configTestAuthorizer())
	err := l.Launch(context.Background(), svc)
	if !errors.Is(err, errServiceUnenforceable) || !strings.Contains(err.Error(), "parameter references") {
		t.Fatalf("Launch = %v, want the unit's parameter references refused", err)
	}
	if len(engine.events) != 0 || len(reader.reads) != 0 {
		t.Fatalf("engine events %v, parameter reads %v, want none", engine.events, reader.reads)
	}
	if _, err := os.Stat(l.credentialDir(svc)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("credentials after a refused launch: stat = %v, want none delivered", err)
	}
}

// A unit of one container in a sandbox takes the manifest's environment and
// parameter references, records what they resolved to, and removes the
// parameter files when its container fails to start.
func TestContainerLauncher_SandboxedUnitTakesParameters(t *testing.T) {
	t.Run("launched", func(t *testing.T) {
		svc := withParameterEnv(configTestService())
		engine := newSandboxEngine(svc)
		l := configTestLauncher(t, resolvingSandboxEngine{engine}, configTestReader(), configTestAuthorizer())
		if err := l.Launch(context.Background(), svc); err != nil {
			t.Fatalf("Launch: %v", err)
		}
		spec := engine.specs["web"]
		if spec == nil || spec.Env["LOG_LEVEL"] != "info" || len(spec.ConfigRefs) != 1 || spec.ConfigRefs[0].Env != "DB_URL" {
			t.Fatalf("web spec = %+v, want LOG_LEVEL and the DB_URL reference", spec)
		}
		assertConfigRecorded(t, svc, "/web/db-url")
	})
	t.Run("start fails", func(t *testing.T) {
		svc := withParameterVolume(configTestService())
		engine := newSandboxEngine(svc)
		failure := errors.New("engine failure")
		engine.runErr["web"] = failure
		l := configTestLauncher(t, resolvingSandboxEngine{engine}, configTestReader(), configTestAuthorizer())
		if err := l.Launch(context.Background(), svc); !errors.Is(err, failure) {
			t.Fatalf("Launch = %v, want the start's failure", err)
		}
		if engine.index("run web") < 0 {
			t.Fatalf("events %v, want web started", engine.events)
		}
		if _, err := os.Stat(l.configDir(svc)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("parameter files after a failed start: stat = %v, want them removed", err)
		}
		if svc.Config != nil {
			t.Fatalf("Config = %+v after a failed launch, want none", svc.Config)
		}
	})
}

// A launch whose configuration this node cannot deliver fails after the
// identity was delivered, and removes the delivered credentials.
func TestContainerLauncher_RefusedConfigRemovesCredentials(t *testing.T) {
	svc := standaloneUnit()
	forged := "/tmp/forged.pem"
	svc.Manifest.Env = []serviceplane.EnvVar{{Name: serviceEnvSVID, Value: &forged}}
	engine := &fakeServiceContainers{}
	l := testLauncher(t, engine)
	err := l.Launch(context.Background(), svc)
	if !errors.Is(err, errServiceUnenforceable) || !strings.Contains(err.Error(), "set by the platform") {
		t.Fatalf("Launch = %v, want the platform's variable refused", err)
	}
	if _, err := os.Stat(l.credentialDir(svc)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("credentials after a refused configuration: stat = %v, want them removed", err)
	}
}
