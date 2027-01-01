package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/grants"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// errServicesConfig reports a composed service plane the node cannot
// complete (no container engine or no node name). Start fails on it.
var errServicesConfig = errors.New("services config")

// serviceContainers is the part of a container engine the service-plane
// launcher uses.
type serviceContainers interface {
	Pull(ctx context.Context, image string) error
	Run(ctx context.Context, spec *orchestration.ContainerSpec) (string, error)
	Stop(ctx context.Context, containerID string) error
	Remove(ctx context.Context, containerID string) error
	// IsRunning reports whether the container runs; a container that is
	// gone answers orchestration.ErrContainerNotFound.
	IsRunning(ctx context.Context, containerID string) (bool, error)
	// ExitCode reports the container's exit code once it has exited, and
	// exited false while it has not; a container that is gone answers
	// orchestration.ErrContainerNotFound.
	ExitCode(ctx context.Context, containerID string) (code int, exited bool, err error)
	// Exec runs a command in the running container and answers its exit
	// code; a command that ran and failed is no error.
	Exec(ctx context.Context, containerID string, spec *orchestration.ExecSpec) (*orchestration.ExecResult, error)
}

// serviceSandboxes is the sandbox surface of the container runtime
// (container-runtime, #1682) the launcher composes a unit over: one sandbox
// per instance holds the unit's network, its published ports, its cgroup
// parent and its volume claims, and every container of the unit joins it.
// The launcher runs a unit of more than one container only on an engine
// that has it; on any other engine it runs a unit of one main container as
// that container alone, and refuses any other unit before the engine is
// touched.
type serviceSandboxes interface {
	// CreateSandbox creates the instance's sandbox and answers its ID. The
	// spec sets only Name, Network (an orchestration.SandboxNetwork), Ports
	// ("host:container[/proto]"), MemoryBytes and MilliCPU (the limits on
	// the unit's cgroup parent), Labels and Volumes; every other field is
	// zero. The sandbox owns the volume claims, holding each once for the
	// unit, and the runtime mounts them, at their declared targets, in
	// every container that joins it; a joining container's spec carries
	// none. Whenever a sandbox was created its ID is answered, with the
	// error if there is one; an empty ID with an error means nothing was
	// created.
	CreateSandbox(ctx context.Context, spec *orchestration.ContainerSpec) (string, error)
	// RunInSandbox starts a container joined to the sandbox: it shares the
	// sandbox's network, IPC and UTS namespaces and its volumes, and has no
	// network, published ports or volume claims of its own. Whenever a
	// container was created its ID is answered, with the error if there is
	// one; an empty ID with an error means nothing was created. The sandbox
	// is named by its ID or the name it was created with; one that is gone
	// answers orchestration.ErrContainerNotFound.
	RunInSandbox(ctx context.Context, sandboxID string, spec *orchestration.ContainerSpec) (string, error)
	// Wait blocks until the container exits and answers its exit code. It
	// returns when its context ends, with the context's error.
	Wait(ctx context.Context, containerID string) (int, error)
	// RemoveSandbox removes the sandbox, named by its ID or the name it was
	// created with; one that is gone answers
	// orchestration.ErrContainerNotFound.
	RemoveSandbox(ctx context.Context, sandboxID string) error
}

// serviceCleanupTimeout bounds the removal of a failed launch's containers
// and sandbox, which runs even when the launch's own context has ended (a
// hung init container held past its deadline).
const serviceCleanupTimeout = 30 * time.Second

// serviceInitTimeout bounds the init containers of one launch together: an
// init container that hangs ends the launch, which unwinds, rather than
// holding it, and every later recovery pass, without end.
const serviceInitTimeout = 10 * time.Minute

// serviceHostName names the node agent co-located with this server.
var serviceHostName = func() (string, error) {
	h, err := os.Hostname()
	if err == nil && h == "" {
		err = errors.New("empty hostname")
	}
	return h, err
}

// newServiceContainers builds the engine the configured launcher runs
// services on. Tests replace it with a fake; production detects docker or
// podman.
var newServiceContainers = func(log interfaces.Logger) (serviceContainers, error) {
	return orchestration.NewExecContainerRuntime(log)
}

// composedServicePlaneRuntime returns the service plane the node was
// composed with (WithServicePlane), or nil when it was composed without one:
// there is no operator switch for it. The composer's Verifier is the only
// manifest trust; the node adds none. A runtime without a Launcher gets the
// node's own container launcher, whose engine attaches manifest volumes
// through the composer's Volumes provider (serviceVolumeEngine); the
// volume runtime's closer is kept for Shutdown. No Appraiser is added, so without the
// composer's the rollout controller is not built and a release redeploy
// stays refused.
func (s *Server) composedServicePlaneRuntime() (*service.ServicePlaneRuntime, error) {
	if s.opts.servicePlane == nil {
		return nil, nil
	}
	rt := *s.opts.servicePlane
	if rt.Launcher != nil {
		return &rt, nil
	}
	engine, err := s.serviceEngine()
	if err != nil {
		return nil, fmt.Errorf("%w: no container engine for services: %w", errServicesConfig, err)
	}
	// The co-located node agent registers under this host's name; the
	// services this node launches are owned by it, and a service another
	// node's agent owns is refused here rather than run or halted locally.
	node, err := serviceHostName()
	if err != nil {
		return nil, fmt.Errorf("%w: no node name for the service owner: %w", errServicesConfig, err)
	}
	dataDir := ""
	if s.config != nil {
		dataDir = s.config.Storage.DataDir
	}
	// Last, so no later error leaves the staging dir's lock held.
	engine, volumes, err := serviceVolumeEngine(engine, rt.Volumes, dataDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errServicesConfig, err)
	}
	s.serviceVolumes = volumes
	s.serviceHealth = newServiceHealth(logger.NewAdapter(s.logger))
	s.serviceLauncher = &containerLauncher{
		node:   node,
		engine: engine,
		credentials: func() grants.SecretStore {
			if s.secretsManager == nil {
				return nil
			}
			return s.secretsManager
		},
		credentialRoot: filepath.Join(dataDir, "services", "identity"),
		parameters: func() serviceParameterReader {
			if s.quicBaaSService == nil {
				return nil
			}
			if store := s.quicBaaSService.ParameterStoreService(); store != nil {
				return store
			}
			return nil
		},
		authorizer: newQRDBPEPRBACAuthorizer(s),
		configRoot: filepath.Join(dataDir, "services", "config"),
		health:     s.serviceHealth,
		providers:  rt.SandboxProviders,
	}
	rt.Launcher = s.serviceLauncher
	return &rt, nil
}

// serviceEngine answers the engine the node's launcher runs services on: with
// measured launch (WithMeasuredLaunch) one that starts every container
// through the service's measuring runtime, otherwise the plain container
// engine. It must be called before the service is built from
// s.opts.measuredLaunch (newMeasuredContainers).
func (s *Server) serviceEngine() (serviceContainers, error) {
	plain := func() (serviceContainers, error) { return newServiceContainers(logger.NewAdapter(s.logger)) }
	if s.opts.measuredLaunch == nil {
		return plain()
	}
	return newMeasuredContainers(s.opts.measuredLaunch, plain, func() *orchestration.TPMAttestingRuntime {
		provider, ok := s.quicBaaSService.(service.MeasuredLaunchRuntimeProvider)
		if !ok {
			return nil
		}
		return provider.MeasuredLaunchRuntime()
	})
}

// containerLauncher is a serviceplane.Launcher over a container engine: one
// container per service instance, named from tenant, name and slot.
type containerLauncher struct {
	// node is the node agent whose engine this launcher reaches: the
	// co-located agent, named as it registers (this host's name).
	node   string
	engine serviceContainers
	// credentials answers the store the identity and certificate grants
	// keep the workload's SVID and TLS leaf in. It is resolved per launch,
	// since the secrets manager attaches after the plane is configured;
	// nil, or a nil store, refuses the launch.
	credentials func() grants.SecretStore
	// credentialRoot is the host directory each instance's credentials
	// are written under, one private directory per instance, mounted
	// read-only into the instance at serviceIdentityMount.
	credentialRoot string
	// freePort answers a free host port for the protocol ("tcp" or
	// "udp"), or reports that want, when non-zero, is free by answering
	// it. Nil uses the host's own allocator (freeHostPort).
	freePort func(proto string, want int) (int, error)
	// parameters answers the parameter store the service's parameter
	// references are read from, in the service's tenant. It is resolved per
	// launch; nil, or a nil store, refuses a launch that references one.
	parameters func() serviceParameterReader
	// authorizer decides whether the service's role may read parameters;
	// nil refuses a launch that references one.
	authorizer iam.RBACAuthorizer
	// configRoot is the host directory each instance's parameter files are
	// written under, one private directory per instance, each file mounted
	// read-only at its volume's mount path.
	configRoot string
	// initTimeout bounds the init containers of one launch together; zero
	// means serviceInitTimeout.
	initTimeout time.Duration
	// health probes the instances this launcher runs; nil probes none.
	health *serviceHealth
	// deliveryMu guards the credential directories and deliveries.
	// deliveries maps a credential directory to the number of its latest
	// delivery (deliverIdentity), taken from deliverySeq: a launch that
	// failed removes the directory only while it holds its own delivery,
	// never the one a later launch of the same instance wrote. The map is
	// made on first use.
	deliveryMu  sync.Mutex
	deliverySeq uint64
	deliveries  map[string]uint64
	// providers holds the sandbox providers that run units of the
	// confidential-vm isolation class; nil has none.
	providers *orchestration.SandboxProviderRegistry
	// platformClass answers this node's attested platform class, by which a
	// provider is selected. It is resolved per call; nil, an error or an
	// empty class selects no provider. The node's composition does not set
	// it yet.
	platformClass func() (string, error)
}

// hostPort picks the host port an instance's port is published at: want,
// the port the instance held before, when it is still free, so a relaunch
// keeps its registered endpoint; otherwise a fresh one.
func (l *containerLauncher) hostPort(proto string, want int) (int, error) {
	free := l.freePort
	if free == nil {
		free = freeHostPort
	}
	if want > 0 {
		if port, err := free(proto, want); err == nil {
			return port, nil
		}
	}
	return free(proto, 0)
}

// stickyPort returns the host port of endpoint when it is this node's, or 0.
func (l *containerLauncher) stickyPort(endpoint string) int {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil || host != l.node {
		return 0
	}
	n, err := strconv.Atoi(port)
	if err != nil || n <= 0 || n > 65535 {
		return 0
	}
	return n
}

// freeHostPort binds want (0 for any) on every interface for proto and
// releases it, answering the port bound.
func freeHostPort(proto string, want int) (int, error) {
	addr := ":" + strconv.Itoa(want)
	if proto == "udp" {
		c, err := net.ListenPacket("udp", addr)
		if err != nil {
			return 0, err
		}
		udp, ok := c.LocalAddr().(*net.UDPAddr)
		if err := c.Close(); err != nil {
			return 0, err
		}
		if !ok {
			return 0, net.UnknownNetworkError(proto)
		}
		return udp.Port, nil
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return 0, err
	}
	tcp, ok := ln.Addr().(*net.TCPAddr)
	if err := ln.Close(); err != nil {
		return 0, err
	}
	if !ok {
		return 0, net.UnknownNetworkError(proto)
	}
	return tcp.Port, nil
}

// serviceIdentityMount is where a service instance finds its initial
// identity: svid.pem (its X.509-SVID then the key) and tls.pem (its TLS
// leaf then the key), mounted read-only.
const serviceIdentityMount = "/run/quicbaas/identity"

// Environment variables naming the delivered credential files.
const (
	serviceEnvSVID = "QUICBAAS_SVID_FILE"
	serviceEnvTLS  = "QUICBAAS_TLS_FILE"
)

// deliverIdentity writes the SVID and TLS leaf bundles the grants stored
// for svc into the instance's private credential directory and mounts it
// read-only into spec. The workload authenticates with what it finds
// there; nothing is injected on its behalf. It answers the delivery's
// number, which a launch that fails passes to dropCredentials.
func (l *containerLauncher) deliverIdentity(ctx context.Context, svc *serviceplane.Service, spec *orchestration.ContainerSpec) (uint64, error) {
	var store grants.SecretStore
	if l.credentials != nil {
		store = l.credentials()
	}
	if store == nil || reflect.ValueOf(store).IsNil() {
		return 0, fmt.Errorf("%w: no secrets store holds the service identity", errServiceUnenforceable)
	}
	if l.credentialRoot == "" {
		return 0, fmt.Errorf("%w: no directory to deliver the service identity in", errServiceUnenforceable)
	}
	svid, tls, err := grants.WorkloadCredentials(ctx, store, &svc.Manifest)
	if err != nil {
		return 0, fmt.Errorf("deliver the initial identity: %w", err)
	}
	dir := l.credentialDir(svc)
	delivery, err := l.writeCredentials(dir, map[string][]byte{"svid.pem": svid, "tls.pem": tls})
	if err != nil {
		return 0, err
	}
	mountIdentity(spec, dir)
	return delivery, nil
}

// mountIdentity mounts the credential directory dir read-only into spec and
// names its files in the environment.
func mountIdentity(spec *orchestration.ContainerSpec, dir string) {
	spec.Mounts = append(spec.Mounts, orchestration.ContainerMount{
		Source:   dir,
		Target:   serviceIdentityMount,
		ReadOnly: true,
		Type:     orchestration.MountTypeBind,
	})
	if spec.Env == nil {
		spec.Env = map[string]string{}
	}
	spec.Env[serviceEnvSVID] = serviceIdentityMount + "/svid.pem"
	spec.Env[serviceEnvTLS] = serviceIdentityMount + "/tls.pem"
}

// writeCredentials replaces the credential directory dir with one holding
// files, records the delivery as dir's latest, and answers its number. A
// failure once the directory exists removes it.
func (l *containerLauncher) writeCredentials(dir string, files map[string][]byte) (uint64, error) {
	l.deliveryMu.Lock()
	defer l.deliveryMu.Unlock()
	if l.deliveries == nil {
		l.deliveries = map[string]uint64{}
	}
	l.deliverySeq++
	delivery := l.deliverySeq
	// The directory's earlier delivery is replaced, whatever happens next.
	delete(l.deliveries, dir)
	if err := os.RemoveAll(dir); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, errors.Join(err, os.RemoveAll(dir))
	}
	for file, data := range files {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o400); err != nil {
			return 0, errors.Join(err, os.RemoveAll(dir))
		}
	}
	l.deliveries[dir] = delivery
	return delivery, nil
}

// dropCredentials removes svc's credential directory after a failed launch,
// but only while delivery is still the directory's latest: a launch that
// lost its claim leaves the credentials of the launch that replaced it.
func (l *containerLauncher) dropCredentials(svc *serviceplane.Service, delivery uint64) error {
	dir := l.credentialDir(svc)
	l.deliveryMu.Lock()
	defer l.deliveryMu.Unlock()
	if l.deliveries[dir] != delivery {
		return nil
	}
	delete(l.deliveries, dir)
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove the credentials of %s/%s: %w", svc.Tenant, svc.Name, err)
	}
	return nil
}

// initLimit is the limit on the init containers of one launch together.
func (l *containerLauncher) initLimit() time.Duration {
	if l.initTimeout > 0 {
		return l.initTimeout
	}
	return serviceInitTimeout
}

// Refresh hands a running instance the renewed SVID and TLS leaf: the
// files in its read-only credential mount are replaced by rename, so the
// workload reads either the prior or the renewed bundle, never a partial
// one. Only the owning node delivers; another node's instance is refused.
func (l *containerLauncher) Refresh(ctx context.Context, svc *serviceplane.Service) error {
	if _, err := l.owner(svc, false); err != nil {
		return err
	}
	var store grants.SecretStore
	if l.credentials != nil {
		store = l.credentials()
	}
	if store == nil || reflect.ValueOf(store).IsNil() || l.credentialRoot == "" {
		return fmt.Errorf("%w: no credentials to refresh the service identity from", errServiceUnenforceable)
	}
	svid, tls, err := grants.WorkloadCredentials(ctx, store, &svc.Manifest)
	if err != nil {
		return fmt.Errorf("refresh the identity: %w", err)
	}
	dir := l.credentialDir(svc)
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("refresh the identity: the instance has no credential mount: %w", err)
	}
	for file, data := range map[string][]byte{"svid.pem": svid, "tls.pem": tls} {
		tmp, err := os.CreateTemp(dir, "."+file+".*")
		if err != nil {
			return err
		}
		_, werr := tmp.Write(data)
		cerr := tmp.Close()
		if err := errors.Join(werr, cerr, os.Chmod(tmp.Name(), 0o400)); err != nil {
			return errors.Join(err, os.Remove(tmp.Name()))
		}
		if err := os.Rename(tmp.Name(), filepath.Join(dir, file)); err != nil {
			return errors.Join(err, os.Remove(tmp.Name()))
		}
	}
	return nil
}

// credentialDir is the host directory svc's instance credentials live in.
func (l *containerLauncher) credentialDir(svc *serviceplane.Service) string {
	return filepath.Join(l.credentialRoot, serviceInstanceName(svc))
}

// ServiceNodeUnreachableError is a launch or halt for a service owned by a
// node agent this node cannot reach. The verb fails: the service is never
// relaunched elsewhere nor recorded as halted while its container may run.
type ServiceNodeUnreachableError struct {
	Tenant, Name string
	Node         string
	Local        string
}

func (e *ServiceNodeUnreachableError) Error() string {
	if e.Node == "" {
		return fmt.Sprintf("service %s/%s: no owning node agent is recorded", e.Tenant, e.Name)
	}
	return fmt.Sprintf("service %s/%s: owning node agent %q is not reachable from node %q", e.Tenant, e.Name, e.Node, e.Local)
}

// Is matches serviceplane.ErrNodeUnreachable, so the plane's recovery
// leaves a service another node owns to that node.
func (e *ServiceNodeUnreachableError) Is(target error) bool {
	return target == serviceplane.ErrNodeUnreachable
}

// owner answers the engine of the agent that owns svc, recording this
// launcher's node on a service not yet placed when place is set. The owning
// node is checked first; the engine is then the one of the unit's isolation
// class (engineFor). A confidential-vm unit without a provider is refused
// with serviceplane.ErrSandboxProvider, never answered the node's engine. A
// refused service is left as it was: no node is recorded on it.
func (l *containerLauncher) owner(svc *serviceplane.Service, place bool) (serviceContainers, error) {
	if l.node == "" {
		return nil, &ServiceNodeUnreachableError{Tenant: svc.Tenant, Name: svc.Name, Node: svc.Node}
	}
	unplaced := svc.Node == "" && place
	if svc.Node != l.node && !unplaced {
		return nil, &ServiceNodeUnreachableError{Tenant: svc.Tenant, Name: svc.Name, Node: svc.Node, Local: l.node}
	}
	engine, err := l.engineFor(&svc.Manifest)
	if err != nil {
		return nil, err
	}
	if unplaced {
		svc.Node = l.node
	}
	return engine, nil
}

// engineFor answers the engine that runs units of m's isolation class: the
// node's own engine for node, and for confidential-vm the sandbox provider of
// the node's attested platform class. Without such a provider a
// confidential-vm unit is refused with serviceplane.ErrSandboxProvider; a
// class that does not resolve is refused too.
func (l *containerLauncher) engineFor(m *serviceplane.Manifest) (serviceContainers, error) {
	class, err := serviceplane.ResolveIsolationClass(m.IsolationClass)
	if err != nil {
		return nil, err
	}
	switch class {
	case serviceplane.IsolationNode:
		return l.engine, nil
	case serviceplane.IsolationConfidentialVM:
		return l.sandboxProvider()
	default:
		return nil, fmt.Errorf("%w: isolationClass %q", errServiceUnenforceable, class)
	}
}

// sandboxProvider answers the sandbox provider of the node's attested
// platform class, or refuses with serviceplane.ErrSandboxProvider.
func (l *containerLauncher) sandboxProvider() (serviceContainers, error) {
	platform := ""
	if l.platformClass != nil {
		var err error
		if platform, err = l.platformClass(); err != nil {
			return nil, fmt.Errorf("%w: read the node's attested platform class: %w", serviceplane.ErrSandboxProvider, err)
		}
	}
	if platform == "" {
		return nil, fmt.Errorf("%w: the node has no attested platform class", serviceplane.ErrSandboxProvider)
	}
	provider, ok := l.providers.For(platform)
	if !ok {
		return nil, fmt.Errorf("%w: none is registered for platform class %q", serviceplane.ErrSandboxProvider, platform)
	}
	return provider, nil
}

// serviceUnit is a manifest's containers by role, each list in manifest
// order; unknown holds the containers of a role the launcher does not know.
type serviceUnit struct {
	inits    []serviceplane.Container
	mains    []serviceplane.Container
	sidecars []serviceplane.Container
	unknown  []serviceplane.Container
}

// serviceUnitByRole sorts a manifest's containers by role.
func serviceUnitByRole(m *serviceplane.Manifest) serviceUnit {
	var u serviceUnit
	for _, c := range m.Containers {
		switch c.RoleOrMain() {
		case serviceplane.RoleInit:
			u.inits = append(u.inits, c)
		case serviceplane.RoleMain:
			u.mains = append(u.mains, c)
		case serviceplane.RoleSidecar:
			u.sidecars = append(u.sidecars, c)
		default:
			u.unknown = append(u.unknown, c)
		}
	}
	return u
}

// running is every container that runs for the life of the instance: the
// sidecars, then the main containers, the order they start in.
func (u serviceUnit) running() []serviceplane.Container {
	return append(append([]serviceplane.Container(nil), u.sidecars...), u.mains...)
}

// serviceUnitOf sorts a manifest's containers by role. A unit with no main
// container, or a container of an unknown role, is refused with
// errServiceUnenforceable; so is any unit but one main container alone when
// the engine has no sandbox (serviceSandboxes). Nothing of a unit the
// launcher cannot run whole is started.
func serviceUnitOf(m *serviceplane.Manifest, sandboxed bool) (serviceUnit, error) {
	u := serviceUnitByRole(m)
	if len(u.unknown) > 0 {
		c := u.unknown[0]
		return serviceUnit{}, fmt.Errorf("%w: container %q has role %q", errServiceUnenforceable, c.Name, c.Role)
	}
	if len(u.mains) == 0 {
		return serviceUnit{}, fmt.Errorf("%w: a unit with no main container", errServiceUnenforceable)
	}
	if !sandboxed && len(m.Containers) != 1 {
		return serviceUnit{}, fmt.Errorf("%w: a unit of %d containers needs a sandbox, which this node's engine does not provide",
			errServiceUnenforceable, len(m.Containers))
	}
	return u, nil
}

// serviceInstanceName names one service instance: its sandbox and its
// delivered credentials. The instance Deploy launched has no slot and is
// named "live". Tenants and names may hold hyphens, so the pair is hashed
// with a separator neither can contain: two services never share a name.
func serviceInstanceName(svc *serviceplane.Service) string {
	slot := svc.Slot
	if slot == "" {
		slot = "live"
	}
	sum := sha256.Sum256([]byte(svc.Tenant + "\x00" + svc.Name))
	return "qbsvc-" + hex.EncodeToString(sum[:12]) + "-" + slot
}

// serviceContainerName names one container of a service instance: the
// instance's name and the container's, a DNS label the manifest checks.
func serviceContainerName(svc *serviceplane.Service, container string) string {
	return serviceInstanceName(svc) + "-" + container
}

// unitContainerName names container c of svc's instance. In a sandbox each
// container carries its own name after the instance's
// (serviceContainerName). A container that runs alone, on an engine without
// sandboxes, keeps the instance's name, the name it had before units: after
// an upgrade the launcher still finds, halts and replaces the container an
// earlier release launched.
func unitContainerName(svc *serviceplane.Service, c string, sandboxed bool) string {
	if !sandboxed {
		return serviceInstanceName(svc)
	}
	return serviceContainerName(svc, c)
}

// Launch runs one instance of the service's unit. On an engine with
// sandboxes (serviceSandboxes) it pulls every container's image by digest,
// creates the instance's sandbox with the unit's ports, runs each init
// container in manifest order to exit 0, then starts the sidecars and the
// main containers joined to the sandbox, which holds the unit's declared
// volumes and mounts them in each (launchUnit). On any other engine a unit of one main container
// runs as that container alone (launchOne). A unit the engine cannot run
// whole is refused before the engine is touched (serviceUnitOf). Anything
// left over under the instance's names is removed first, so a relaunch
// replaces it. Every container takes the manifest's literal environment
// (deliverConfig); parameter references are taken by a unit of one
// container only, and any other unit that names one is refused. On an engine
// that measures (serviceMeasurer) every container start, init included, is
// its own measured launch: one whose measurement fails does not start, and
// the launch fails and unwinds. The instance's probes run
// once it does (serviceHealth).
func (l *containerLauncher) Launch(ctx context.Context, svc *serviceplane.Service) error {
	engine, err := l.owner(svc, true)
	if err != nil {
		return err
	}
	m := svc.Manifest
	sandboxes, sandboxed := engine.(serviceSandboxes)
	// A unit this launcher cannot run whole is refused before the engine is
	// touched.
	unit, err := serviceUnitOf(&m, sandboxed)
	if err != nil {
		return fmt.Errorf("launch %s/%s: %w", svc.Tenant, svc.Name, err)
	}
	// Each instance publishes its ports on host ports of its own, never
	// port:port: the A/B slots of a service, and services of other tenants
	// exposing the same port, run side by side on one node. The first
	// port's host port is the instance's endpoint, which the plane
	// registers the name at once the instance runs.
	ports := make([]string, 0, len(m.Ports))
	endpoint := ""
	// A broker-class instance runs on the host network: its ports are the
	// host's own (DHCP, TFTP, the NBD export), so none is remapped and the
	// first port is the endpoint as it stands.
	broker := m.Class == serviceplane.ClassBroker
	if broker && len(m.Ports) > 0 {
		endpoint = net.JoinHostPort(l.node, strconv.Itoa(int(m.Ports[0].Port)))
	}
	for i, p := range m.Ports {
		if broker {
			break
		}
		proto := strings.ToLower(p.Protocol)
		if proto == "" {
			proto = "tcp"
		}
		sticky := 0
		if i == 0 {
			sticky = l.stickyPort(svc.Endpoint)
		}
		hostPort, err := l.hostPort(proto, sticky)
		if err != nil {
			return fmt.Errorf("publish port %d/%s of %s/%s: %w", p.Port, proto, svc.Tenant, svc.Name, err)
		}
		mapping := strconv.Itoa(hostPort) + ":" + strconv.Itoa(int(p.Port))
		if proto != "tcp" {
			mapping += "/" + proto
		}
		ports = append(ports, mapping)
		if i == 0 {
			endpoint = net.JoinHostPort(l.node, strconv.Itoa(hostPort))
		}
	}
	sort.Strings(ports)
	// base is what every container of the instance shares; each container's
	// spec is a copy of it (unitContainerSpec).
	base, measured, err := instanceSpec(engine, svc, ports)
	if err != nil {
		return err
	}
	// The instance starts with its identity or not at all.
	delivery, err := l.deliverIdentity(ctx, svc, base)
	if err != nil {
		return err
	}
	// Parameter references ride the spec as references: the engine resolves
	// them after it measures the launch. One that does not resolve starts
	// nothing.
	cfg, err := l.deliverConfig(svc, base)
	if err != nil {
		return errors.Join(err, l.dropCredentials(svc, delivery))
	}
	// The instance this launch replaces is probed until here: a launch that
	// was refused left it running.
	l.health.stop(serviceInstanceName(svc))
	if measured {
		// Each launch is admitted under the service's own tenant.
		ctx = tenantctx.WithTenant(ctx, svc.Tenant)
	}
	if !sandboxed {
		err = launchOne(ctx, engine, svc, base, unit.mains[0], cfg)
	} else {
		err = launchUnit(ctx, engine, sandboxes, svc, base, unit, l.initLimit(), cfg)
	}
	if err != nil {
		// The containers are torn down; the credentials delivered for them
		// go too, also when the launch's context has ended or the teardown
		// failed.
		return errors.Join(err, l.dropCredentials(svc, delivery))
	}
	svc.Endpoint = endpoint
	svc.Config = cfg.resolutions()
	// A recovery that ran beside this launch may have started a monitor of
	// the instance it replaced.
	l.health.stop(serviceInstanceName(svc))
	l.health.start(svc, engine, 0)
	return nil
}

// instanceSpec is the spec every container of svc's instance shares, before
// its identity and configuration are delivered, and whether engine measures
// its launches. It touches nothing, and refuses a unit the node cannot run as
// its manifest says.
func instanceSpec(engine serviceContainers, svc *serviceplane.Service, ports []string) (*orchestration.ContainerSpec, bool, error) {
	m := svc.Manifest
	base := &orchestration.ContainerSpec{
		Ports:       ports,
		MemoryBytes: m.Resources.MemoryBytes,
		Labels: map[string]string{
			"quicbaas.service.tenant": svc.Tenant,
			"quicbaas.service.name":   svc.Name,
			"quicbaas.service.slot":   svc.Slot,
		},
	}
	// The signed manifest's constraints are applied before anything touches
	// the engine: a constraint this node cannot enforce refuses the launch,
	// so nothing runs on engine defaults and no running state is recorded.
	if err := applyServiceIsolation(&m, base); err != nil {
		return nil, false, err
	}
	// On a node with measured launch each container start is one measured
	// launch. One that cannot be appraised is refused before anything is
	// touched.
	measurer, measured := engine.(serviceMeasurer)
	if measured {
		if err := measurer.requireMeasured(svc, base); err != nil {
			return nil, false, fmt.Errorf("launch %s/%s: %w", svc.Tenant, svc.Name, err)
		}
	}
	// A parameter is read only after the launch is measured, so an engine
	// that does not measure one cannot start a unit that references any.
	// The refusal comes before the prior instance's identity and container
	// are touched.
	if referencesParameters(&m) && !orchestration.ResolvesConfig(engine) {
		return nil, false, fmt.Errorf("launch %s/%s: %w: the engine does not measure the launch its parameters need: %w",
			svc.Tenant, svc.Name, errServiceUnenforceable, orchestration.ErrConfigUnresolved)
	}
	// An instance's parameter files live in one directory, which each
	// resolution replaces: only a unit of one container takes parameters.
	if referencesParameters(&m) && len(m.Containers) != 1 {
		return nil, false, fmt.Errorf("launch %s/%s: %w: a unit of %d containers cannot take parameter references; a unit of one container can",
			svc.Tenant, svc.Name, errServiceUnenforceable, len(m.Containers))
	}
	return base, measured, nil
}

// ContainerExit reads, without waiting, whether the named container of svc's
// instance has exited and its code. A container that neither runs nor
// answers an exit code, such as one that was created and never started, has
// exited with -1; one that is gone wraps serviceplane.ErrInstanceGone. A
// report of the node's probes (serviceHealth) is refused once their monitor
// has ended: it is about an instance that was halted or replaced since.
func (l *containerLauncher) ContainerExit(ctx context.Context, svc *serviceplane.Service, container string) (serviceplane.ExitStatus, error) {
	none := serviceplane.ExitStatus{}
	engine, err := l.owner(svc, false)
	if err != nil {
		return none, err
	}
	if i := failureFrom(ctx); i != nil && !l.health.current(i) {
		return none, errStaleFailure
	}
	_, sandboxed := engine.(serviceSandboxes)
	name := unitContainerName(svc, container, sandboxed)
	failed := func(err error) error {
		if errors.Is(err, orchestration.ErrContainerNotFound) {
			return fmt.Errorf("%w: container %q of %s/%s: %w", serviceplane.ErrInstanceGone, container, svc.Tenant, svc.Name, err)
		}
		return fmt.Errorf("inspect container %q of %s/%s: %w", container, svc.Tenant, svc.Name, err)
	}
	code, exited, err := engine.ExitCode(ctx, name)
	if err != nil {
		return none, failed(err)
	}
	if exited {
		return serviceplane.ExitStatus{Exited: true, Code: code}, nil
	}
	running, err := engine.IsRunning(ctx, name)
	if err != nil {
		return none, failed(err)
	}
	if running {
		return none, nil
	}
	// It may have exited between the two reads.
	if code, exited, err = engine.ExitCode(ctx, name); err != nil {
		return none, failed(err)
	}
	if !exited {
		code = -1
	}
	return serviceplane.ExitStatus{Exited: true, Code: code}, nil
}

// RestartContainer replaces the named container of svc's running instance.
// In a sandbox only that container is stopped, removed and started again,
// joined to the sandbox: the other containers, the ports and the endpoint
// stay, and the instance's identity is delivered anew into the directory its
// containers mount. An instance whose sandbox or credential directory is gone
// answers serviceplane.ErrSandboxLost. On an engine without sandboxes the
// container is the instance, and is launched again at its endpoint.
//
// In a sandbox nothing is stopped before the new container's spec, identity
// and image are at hand. The instance's probes start over.
func (l *containerLauncher) RestartContainer(ctx context.Context, svc *serviceplane.Service, container string) error {
	engine, err := l.owner(svc, false)
	if err != nil {
		return err
	}
	sandboxes, sandboxed := engine.(serviceSandboxes)
	failed := func(err error) error {
		return fmt.Errorf("restart container %q of %s/%s: %w", container, svc.Tenant, svc.Name, err)
	}
	unit, err := serviceUnitOf(&svc.Manifest, sandboxed)
	if err != nil {
		return failed(err)
	}
	running := unit.running()
	at := slices.IndexFunc(running, func(c serviceplane.Container) bool { return c.Name == container })
	if at < 0 {
		return failed(fmt.Errorf("%w: the unit runs no such container", errServiceUnenforceable))
	}
	if !sandboxed {
		// The instance's host port is free again only once it has stopped.
		if err := ignoreContainerNotFound(engine.Stop(ctx, unitContainerName(svc, container, false))); err != nil {
			return failed(fmt.Errorf("stop it: %w", err))
		}
		return l.Launch(ctx, svc)
	}
	base, measured, err := instanceSpec(engine, svc, nil)
	if err != nil {
		return err
	}
	// The directory is refreshed, never recreated: the unit's other
	// containers have it mounted.
	dir := l.credentialDir(svc)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return failed(fmt.Errorf("%w: its credentials are gone: %w", serviceplane.ErrSandboxLost, err))
	}
	if err := l.Refresh(ctx, svc); err != nil {
		return failed(err)
	}
	mountIdentity(base, dir)
	cfg, err := l.deliverConfig(svc, base)
	if err != nil {
		return err
	}
	if measured {
		ctx = tenantctx.WithTenant(ctx, svc.Tenant)
	}
	if err := engine.Pull(ctx, containerImage(running[at])); err != nil {
		return failed(err)
	}
	name := unitContainerName(svc, container, true)
	if err := ignoreContainerNotFound(engine.Stop(ctx, name)); err != nil {
		return failed(fmt.Errorf("stop it: %w", err))
	}
	// Until here the container may still run, and its probes report again.
	l.health.stop(serviceInstanceName(svc))
	if err := ignoreContainerNotFound(engine.Remove(ctx, name)); err != nil {
		return failed(fmt.Errorf("remove it: %w", err))
	}
	spec := sandboxedSpec(base, svc, running[at])
	id, err := sandboxes.RunInSandbox(ctx, serviceInstanceName(svc), spec)
	if err == nil && id == "" {
		err = errors.New("the engine answered no container ID")
	}
	if err != nil {
		if errors.Is(err, orchestration.ErrContainerNotFound) {
			err = fmt.Errorf("%w: %w", serviceplane.ErrSandboxLost, err)
		}
		errs := []error{failed(err)}
		if id != "" {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), serviceCleanupTimeout)
			defer cancel()
			errs = append(errs, ignoreContainerNotFound(engine.Stop(cleanup, id)), ignoreContainerNotFound(engine.Remove(cleanup, id)))
		}
		if len(spec.ConfigRefs) > 0 {
			errs = append(errs, cfg.cleanup())
		}
		return errors.Join(errs...)
	}
	svc.Config = cfg.resolutions()
	// A recovery that ran beside this restart may have started a monitor.
	l.health.stop(serviceInstanceName(svc))
	l.health.start(svc, engine, 0)
	return nil
}

// launchOne runs a unit of one main container on an engine without
// sandboxes: the container holds the unit's network and ports itself.
// Parameter files are written only inside Run. Until then the directory
// holds the files of the instance this launch replaces, which still runs
// when the pull or the removal fails: neither failure removes them; a Run
// that fails does (cfg).
func launchOne(ctx context.Context, engine serviceContainers, svc *serviceplane.Service, base *orchestration.ContainerSpec, c serviceplane.Container,
	cfg *serviceConfig) error {
	spec := unitContainerSpec(base, svc, c, false)
	if err := engine.Pull(ctx, containerImage(c)); err != nil {
		return err
	}
	if err := ignoreContainerNotFound(engine.Remove(ctx, spec.Name)); err != nil {
		return err
	}
	// Run can start a container and still fail: the engine verifies the
	// pinned image after a detached start and reports the started ID with
	// the error. That container is removed here, so a rejected image never
	// keeps running while the plane records a failed launch.
	id, err := engine.Run(ctx, spec)
	if err == nil {
		return nil
	}
	if id == "" {
		id = spec.Name
	}
	return errors.Join(err, ignoreContainerNotFound(engine.Remove(ctx, id)), cfg.cleanup())
}

// launchUnit runs a unit in one sandbox. Every image is pulled before the
// sandbox exists, so a pull that fails starts nothing. The sandbox takes
// the unit's network, ports, resource limits and volume claims; each init
// container runs in manifest order and must exit 0 before the next
// container starts, and is removed once it has; the init containers
// together must finish within initLimit. Then the sidecars and the main
// containers start, in that order. A failure at any step stops and removes
// every container the launch started, then the sandbox: an init container
// that exits with another code is reported as
// *serviceplane.UnitInitFailedError, and one still running at the limit
// with an error wrapping context.DeadlineExceeded. A container whose
// start fails after its parameters were resolved removes their files (cfg),
// as launchOne does.
func launchUnit(ctx context.Context, engine serviceContainers, sandboxes serviceSandboxes, svc *serviceplane.Service,
	base *orchestration.ContainerSpec, unit serviceUnit, initLimit time.Duration, cfg *serviceConfig) error {
	pulled := map[string]bool{}
	for _, c := range append(append([]serviceplane.Container(nil), unit.inits...), unit.running()...) {
		image := containerImage(c)
		if pulled[image] {
			continue
		}
		if err := engine.Pull(ctx, image); err != nil {
			return fmt.Errorf("pull container %q of %s/%s: %w", c.Name, svc.Tenant, svc.Name, err)
		}
		pulled[image] = true
	}
	// A previous instance's containers and sandbox go first.
	if err := removeUnit(ctx, engine, sandboxes, svc, unit, true); err != nil {
		return err
	}
	// The sandbox holds the unit's network, ports, limits, labels and
	// volume claims, and nothing else.
	box := &orchestration.ContainerSpec{
		Name:        serviceInstanceName(svc),
		Network:     base.Network,
		Ports:       append([]string(nil), base.Ports...),
		MemoryBytes: base.MemoryBytes,
		MilliCPU:    base.MilliCPU,
		Labels:      copyStringMap(base.Labels),
		Volumes:     append([]orchestration.VolumeClaim(nil), base.Volumes...),
	}
	sandboxID, err := sandboxes.CreateSandbox(ctx, box)
	if err == nil && sandboxID == "" {
		err = errors.New("the engine answered no sandbox ID")
	}
	// started lists the IDs of the containers the engine answered, so a
	// failed launch removes only what it created, never a competing
	// launch's containers or sandbox under the same names.
	var started []string
	// fail stops and removes, newest first, every container the launch
	// started, then removes the sandbox when the engine answered its ID, on
	// a context the launch's own deadline does not end.
	fail := func(cause error) error {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), serviceCleanupTimeout)
		defer cancel()
		errs := []error{cause}
		for i := len(started) - 1; i >= 0; i-- {
			errs = append(errs, ignoreContainerNotFound(engine.Stop(cleanup, started[i])),
				ignoreContainerNotFound(engine.Remove(cleanup, started[i])))
		}
		if sandboxID == "" {
			return errors.Join(errs...)
		}
		removed := ignoreContainerNotFound(sandboxes.RemoveSandbox(cleanup, sandboxID))
		if removed != nil {
			removed = fmt.Errorf("remove the sandbox of %s/%s: %w", svc.Tenant, svc.Name, removed)
		}
		return errors.Join(append(errs, removed)...)
	}
	if err != nil {
		return fail(fmt.Errorf("create the sandbox of %s/%s: %w", svc.Tenant, svc.Name, err))
	}
	run := func(c serviceplane.Container) (string, error) {
		spec := sandboxedSpec(base, svc, c)
		id, err := sandboxes.RunInSandbox(ctx, sandboxID, spec)
		if id != "" {
			started = append(started, id)
		} else if err == nil {
			err = errors.New("the engine answered no container ID")
		}
		if err != nil {
			err = fmt.Errorf("start %s container %q of %s/%s: %w", c.RoleOrMain(), c.Name, svc.Tenant, svc.Name, err)
			if len(spec.ConfigRefs) > 0 {
				err = errors.Join(err, cfg.cleanup())
			}
			return "", err
		}
		return id, nil
	}
	// The init containers share one limit, initLimit, which the launch's
	// context need not carry: a hung init container ends the launch.
	initCtx, cancelInit := context.WithTimeout(ctx, initLimit)
	defer cancelInit()
	for _, c := range unit.inits {
		id, err := run(c)
		if err != nil {
			return fail(err)
		}
		code, err := sandboxes.Wait(initCtx, id)
		if err != nil && ctx.Err() == nil && errors.Is(initCtx.Err(), context.DeadlineExceeded) {
			return fail(fmt.Errorf("init container %q of %s/%s still runs: the init containers of a launch must finish within %s: %w",
				c.Name, svc.Tenant, svc.Name, initLimit, context.DeadlineExceeded))
		}
		if err != nil {
			return fail(fmt.Errorf("wait for init container %q of %s/%s: %w", c.Name, svc.Tenant, svc.Name, err))
		}
		if code != 0 {
			return fail(&serviceplane.UnitInitFailedError{Tenant: svc.Tenant, Name: svc.Name, Container: c.Name, ExitCode: code})
		}
		if err := ignoreContainerNotFound(engine.Remove(ctx, id)); err != nil {
			return fail(fmt.Errorf("remove init container %q of %s/%s: %w", c.Name, svc.Tenant, svc.Name, err))
		}
		started = started[:len(started)-1]
	}
	cancelInit()
	for _, c := range unit.running() {
		if _, err := run(c); err != nil {
			return fail(err)
		}
	}
	return nil
}

// removeUnit stops and removes an instance's containers, the main
// containers first and then the sidecars, then removes its sandbox when the
// engine has sandboxes. The init containers are removed too: a launch that
// ended early may have left one. On an engine without sandboxes the
// instance is the one container named after it (unitContainerName), which
// is stopped and removed once, whatever containers the manifest lists. A
// container or sandbox that is gone is not an error.
func removeUnit(ctx context.Context, engine serviceContainers, sandboxes serviceSandboxes, svc *serviceplane.Service,
	unit serviceUnit, sandboxed bool) error {
	if !sandboxed {
		name := unitContainerName(svc, "", false)
		if err := ignoreContainerNotFound(engine.Stop(ctx, name)); err != nil {
			return fmt.Errorf("stop the container of %s/%s: %w", svc.Tenant, svc.Name, err)
		}
		if err := ignoreContainerNotFound(engine.Remove(ctx, name)); err != nil {
			return fmt.Errorf("remove the container of %s/%s: %w", svc.Tenant, svc.Name, err)
		}
		return nil
	}
	order := append(append(append(append([]serviceplane.Container(nil), unit.mains...), unit.sidecars...), unit.inits...), unit.unknown...)
	for _, c := range order {
		name := unitContainerName(svc, c.Name, true)
		if err := ignoreContainerNotFound(engine.Stop(ctx, name)); err != nil {
			return fmt.Errorf("stop container %q of %s/%s: %w", c.Name, svc.Tenant, svc.Name, err)
		}
	}
	for _, c := range order {
		name := unitContainerName(svc, c.Name, true)
		if err := ignoreContainerNotFound(engine.Remove(ctx, name)); err != nil {
			return fmt.Errorf("remove container %q of %s/%s: %w", c.Name, svc.Tenant, svc.Name, err)
		}
	}
	if err := ignoreContainerNotFound(sandboxes.RemoveSandbox(ctx, serviceInstanceName(svc))); err != nil {
		return fmt.Errorf("remove the sandbox of %s/%s: %w", svc.Tenant, svc.Name, err)
	}
	return nil
}

// containerImage is the reference a container's image is pulled by: its
// repository pinned to its digest.
func containerImage(c serviceplane.Container) string {
	return c.Image.Reference + "@" + c.Image.Digest
}

// unitContainerSpec is one container's spec: a copy of the instance's base
// spec, its slices and maps not shared, with the container's name
// (unitContainerName) and image.
func unitContainerSpec(base *orchestration.ContainerSpec, svc *serviceplane.Service, c serviceplane.Container, sandboxed bool) *orchestration.ContainerSpec {
	spec := *base
	spec.Name = unitContainerName(svc, c.Name, sandboxed)
	spec.Image = c.Image.Reference
	spec.ImageDigest = c.Image.Digest
	spec.Ports = append([]string(nil), base.Ports...)
	spec.Mounts = append([]orchestration.ContainerMount(nil), base.Mounts...)
	spec.Volumes = append([]orchestration.VolumeClaim(nil), base.Volumes...)
	spec.Devices = append([]orchestration.ContainerDevice(nil), base.Devices...)
	spec.CapAdd = append([]string(nil), base.CapAdd...)
	spec.CapDrop = append([]string(nil), base.CapDrop...)
	spec.Ulimits = append([]orchestration.ContainerUlimit(nil), base.Ulimits...)
	spec.ConfigRefs = append([]orchestration.ContainerConfigRef(nil), base.ConfigRefs...)
	spec.Env = copyStringMap(base.Env)
	spec.Labels = copyStringMap(base.Labels)
	return &spec
}

// sandboxedSpec is unitContainerSpec for a container that joins the
// instance's sandbox, which holds the network, the ports, the resource limits
// and the volume claims.
func sandboxedSpec(base *orchestration.ContainerSpec, svc *serviceplane.Service, c serviceplane.Container) *orchestration.ContainerSpec {
	spec := unitContainerSpec(base, svc, c, true)
	spec.Network, spec.Ports, spec.MemoryBytes, spec.MilliCPU, spec.Volumes = "", nil, 0, 0, nil
	return spec
}

func copyStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// errServiceUnenforceable is returned when a service's signed manifest
// requires a constraint the node's runtime cannot enforce.
var errServiceUnenforceable = errors.New("services: constraint cannot be enforced on this node")

// Built-in policy names the node's container runtime enforces. A manifest
// naming any other policy is refused at launch: the signed policy documents
// (SPEC row service-policy) have no store to resolve them from yet, and
// running a service on engine defaults would silently drop its isolation.
const (
	serviceSandboxDefault  = "default"     // every capability dropped, pids bounded
	serviceMountReadOnly   = "ro-root"     // read-only root filesystem
	serviceMountReadWrite  = "rw-root"     // writable root filesystem
	serviceNetworkNone     = "egress-none" // loopback only: no egress
	serviceNetworkEgress   = "egress-allow"
	serviceVolumeFSDefault = "ext4"
)

// applyServiceIsolation maps the manifest's sandbox, mount and network
// policies, CPU limit and volume claims onto spec, or refuses with
// errServiceUnenforceable. Volume claims are carried as claims, each named
// by the manifest's tenant, service and volume (serviceVolumeName), so a
// relaunch finds the same data and no two services share a volume: a runtime
// without a volume attacher refuses a spec that carries them rather than
// launch the service without its storage. A manifest without a tenant or a
// name cannot scope its claims and is refused.
func applyServiceIsolation(m *serviceplane.Manifest, spec *orchestration.ContainerSpec) error {
	switch m.Policy.Sandbox {
	case serviceSandboxDefault:
		spec.CapDrop = []string{"ALL"}
		spec.PidsLimit = orchestration.DefaultSandboxPidsLimit
	default:
		return fmt.Errorf("%w: sandbox policy %q", errServiceUnenforceable, m.Policy.Sandbox)
	}
	switch m.Policy.Mount {
	case serviceMountReadOnly:
		spec.ReadOnlyRootfs = true
	case serviceMountReadWrite:
	default:
		return fmt.Errorf("%w: mount policy %q", errServiceUnenforceable, m.Policy.Mount)
	}
	switch m.Policy.Network {
	case serviceNetworkNone:
		spec.Network = string(orchestration.SandboxNetworkNone)
	case serviceNetworkEgress:
		spec.Network = string(orchestration.SandboxNetworkBridge)
	default:
		return fmt.Errorf("%w: network policy %q", errServiceUnenforceable, m.Policy.Network)
	}
	if m.Resources.MilliCPU <= 0 {
		return fmt.Errorf("%w: a CPU limit is required", errServiceUnenforceable)
	}
	spec.MilliCPU = m.Resources.MilliCPU
	fsType := serviceVolumeFSDefault
	if m.Class == serviceplane.ClassBroker {
		if err := applyBrokerClass(m, spec); err != nil {
			return err
		}
		// The broker reaches its go-blockstore volumes as block devices.
		fsType = ""
	}
	// Literal environment variables and parameter references are delivered
	// by deliverConfig. This node does not deliver secret references yet: a
	// launch that dropped them would start the service without its values.
	for _, e := range m.Env {
		if e.ValueFrom != nil && e.ValueFrom.SecretRef != nil {
			return fmt.Errorf("%w: environment variable %q references a secret, which cannot be delivered", errServiceUnenforceable, e.Name)
		}
	}
	// The check at launch: the plane asked AdmitManifest before it stored
	// the record, and a launch still refuses what this node does not run.
	if err := healthServed(m); err != nil {
		return fmt.Errorf("%w: %s", errServiceUnenforceable, err.Error())
	}
	for _, v := range m.Volumes {
		if v.Secret != nil {
			return fmt.Errorf("%w: volume %q references a secret, which cannot be delivered", errServiceUnenforceable, v.Name)
		}
	}
	for _, v := range m.Volumes {
		if v.Parameters != nil {
			continue
		}
		if m.Tenant == "" || m.Name == "" {
			return fmt.Errorf("%w: volume %q: the manifest names no tenant or service to scope it by", errServiceUnenforceable, v.Name)
		}
		spec.Volumes = append(spec.Volumes, orchestration.VolumeClaim{
			Name:      serviceVolumeName(m.Tenant, m.Name, v.Name),
			SizeBytes: v.SizeBytes,
			FSType:    fsType,
			Target:    v.MountPath,
		})
	}
	return nil
}

// healthServed refuses the probes this node cannot run: a launch that dropped
// one would serve an instance nothing checks.
func healthServed(m *serviceplane.Manifest) error {
	for i, c := range m.Containers {
		for _, p := range []struct {
			name  string
			probe *serviceplane.Probe
		}{
			{"readinessProbe", c.ReadinessProbe},
			{"livenessProbe", c.LivenessProbe},
			{"startupProbe", c.StartupProbe},
		} {
			if reason := probeUnreachable(m, p.probe); reason != "" {
				return &serviceplane.ProbeError{Field: fmt.Sprintf("containers[%d].%s", i, p.name), Reason: reason}
			}
		}
	}
	return nil
}

// probeUnreachable answers why the node cannot run p, a probe over the
// network it cannot reach the instance for, and "" when it can.
func probeUnreachable(m *serviceplane.Manifest, p *serviceplane.Probe) string {
	port := ""
	switch {
	case p == nil:
		return ""
	case p.HTTPGet != nil:
		port = p.HTTPGet.Port
	case p.TCPSocket != nil:
		port = p.TCPSocket.Port
	default:
		return ""
	}
	if len(m.Ports) == 0 || m.Ports[0].Name != port {
		return fmt.Sprintf("port %q: %s", port, errProbeAddress)
	}
	if m.Policy.Network == serviceNetworkNone {
		return fmt.Sprintf("the node cannot reach an instance under network policy %q", serviceNetworkNone)
	}
	return ""
}

// EnforcesIsolation reports true for confidential-vm: engineFor answers such
// a unit its sandbox provider or refuses it, and never the node's engine
// (serviceplane IsolationEnforcer).
func (l *containerLauncher) EnforcesIsolation(class serviceplane.IsolationClass) bool {
	return class == serviceplane.IsolationConfidentialVM
}

// AdmitManifest refuses a manifest this launcher would refuse at every
// launch: a probe over the network it cannot reach the instance for, or an isolation class it
// has no engine for (engineFor), a confidential-vm unit without a sandbox
// provider with serviceplane.ErrSandboxProvider. The plane asks it before it
// stores the record or issues a grant (serviceplane ManifestAdmitter); it
// changes nothing.
func (l *containerLauncher) AdmitManifest(m *serviceplane.Manifest) error {
	if err := healthServed(m); err != nil {
		return err
	}
	_, err := l.engineFor(m)
	return err
}

// brokerCapabilities are the only capabilities a broker-class instance gets
// back after dropping ALL: raw sockets for DHCP and binding the privileged
// DHCP, TFTP and NBD ports.
var brokerCapabilities = []string{"NET_BIND_SERVICE", "NET_RAW"}

// applyBrokerClass grants a broker-class manifest what the class carries
// (docs/service-plane/architecture.md): the host network, raw DHCP and TFTP
// sockets, its ports on the host, and block-device access to its volumes.
// The plane admits the class only for its broker tenants. A broker whose
// network policy is none cannot be enforced on the host network and is
// refused.
func applyBrokerClass(m *serviceplane.Manifest, spec *orchestration.ContainerSpec) error {
	if m.Policy.Network != serviceNetworkEgress {
		return fmt.Errorf("%w: a broker-class service runs on the host network, not under network policy %q",
			errServiceUnenforceable, m.Policy.Network)
	}
	spec.PrivilegeClass = orchestration.PrivilegeClassBroker
	spec.Network = string(orchestration.SandboxNetworkHost)
	spec.CapAdd = append([]string(nil), brokerCapabilities...)
	spec.Ports = nil
	return nil
}

// BrokerTenants names the tenants the node runs broker-class services for:
// the system tenant only, which delivers the platform's boot node and NBD
// export. No customer tenant gets the class.
func (l *containerLauncher) BrokerTenants() []string {
	return []string{tenantctx.SystemTenantID}
}

// Halt stops the instance's main containers, then its sidecars, removes
// them, and removes its sandbox when the engine has sandboxes
// (removeUnit). A container or sandbox that is already gone is halted. Its
// probes end first; an instance whose halt failed is probed again from the
// next recovery on.
func (l *containerLauncher) Halt(ctx context.Context, svc *serviceplane.Service) error {
	engine, err := l.owner(svc, false)
	if err != nil {
		return err
	}
	l.health.stop(serviceInstanceName(svc))
	sandboxes, sandboxed := engine.(serviceSandboxes)
	if err := removeUnit(ctx, engine, sandboxes, svc, serviceUnitByRole(&svc.Manifest), sandboxed); err != nil {
		return err
	}
	// The halted instance's delivered credentials and parameter files go
	// with it.
	if l.configRoot != "" {
		if err := os.RemoveAll(l.configDir(svc)); err != nil {
			return err
		}
	}
	if l.credentialRoot == "" {
		return nil
	}
	dir := l.credentialDir(svc)
	l.deliveryMu.Lock()
	defer l.deliveryMu.Unlock()
	delete(l.deliveries, dir)
	return os.RemoveAll(dir)
}

// Running reports whether svc's active instance still runs on this
// launcher's engine: only when every main and sidecar container of its unit
// runs. One that has exited, or is gone, answers false. A service owned by
// another node agent, or by none, is refused with
// ServiceNodeUnreachableError (matching serviceplane.ErrNodeUnreachable),
// never reported exited.
func (l *containerLauncher) Running(ctx context.Context, svc *serviceplane.Service) (bool, error) {
	engine, err := l.owner(svc, false)
	if err != nil {
		return false, err
	}
	if _, sandboxed := engine.(serviceSandboxes); !sandboxed {
		// The instance is the one container named after it, whatever the
		// manifest lists.
		running, err := engine.IsRunning(ctx, unitContainerName(svc, "", false))
		if errors.Is(err, orchestration.ErrContainerNotFound) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("inspect the container of %s/%s: %w", svc.Tenant, svc.Name, err)
		}
		return running, nil
	}
	containers := serviceUnitByRole(&svc.Manifest).running()
	if len(containers) == 0 {
		return false, nil
	}
	for _, c := range containers {
		running, err := engine.IsRunning(ctx, unitContainerName(svc, c.Name, true))
		if errors.Is(err, orchestration.ErrContainerNotFound) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("inspect container %q of %s/%s: %w", c.Name, svc.Tenant, svc.Name, err)
		}
		if !running {
			return false, nil
		}
	}
	return true, nil
}

// Wait reads, without blocking, whether the job instance svc names has
// exited and with what code. On an engine without sandboxes that is the one
// container named after the instance. In a sandbox it is every main
// container: the instance has exited only when all have, with the first
// non-zero code in manifest order, else 0; the sidecars are not read. A
// main container that is gone, or a unit with none, wraps
// serviceplane.ErrInstanceGone; an instance another node owns is refused.
func (l *containerLauncher) Wait(ctx context.Context, svc *serviceplane.Service) (serviceplane.ExitStatus, error) {
	engine, err := l.owner(svc, false)
	if err != nil {
		return serviceplane.ExitStatus{}, err
	}
	gone := func(err error) error {
		return fmt.Errorf("%w: %s/%s slot %s: %w", serviceplane.ErrInstanceGone, svc.Tenant, svc.Name, svc.Slot, err)
	}
	if _, sandboxed := engine.(serviceSandboxes); !sandboxed {
		code, exited, err := engine.ExitCode(ctx, unitContainerName(svc, "", false))
		if errors.Is(err, orchestration.ErrContainerNotFound) {
			return serviceplane.ExitStatus{}, gone(err)
		}
		if err != nil {
			return serviceplane.ExitStatus{}, err
		}
		return serviceplane.ExitStatus{Exited: exited, Code: code}, nil
	}
	mains := serviceUnitByRole(&svc.Manifest).mains
	if len(mains) == 0 {
		return serviceplane.ExitStatus{}, gone(errors.New("the unit has no main container"))
	}
	status := serviceplane.ExitStatus{Exited: true}
	for _, c := range mains {
		code, exited, err := engine.ExitCode(ctx, unitContainerName(svc, c.Name, true))
		if errors.Is(err, orchestration.ErrContainerNotFound) {
			return serviceplane.ExitStatus{}, gone(fmt.Errorf("container %q: %w", c.Name, err))
		}
		if err != nil {
			return serviceplane.ExitStatus{}, fmt.Errorf("read the exit code of container %q of %s/%s: %w", c.Name, svc.Tenant, svc.Name, err)
		}
		if !exited {
			status.Exited = false
			continue
		}
		if status.Code == 0 {
			status.Code = code
		}
	}
	if !status.Exited {
		return serviceplane.ExitStatus{}, nil
	}
	return status, nil
}

func ignoreContainerNotFound(err error) error {
	if errors.Is(err, orchestration.ErrContainerNotFound) {
		return nil
	}
	return err
}
