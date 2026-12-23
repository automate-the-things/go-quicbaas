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
	"sort"
	"strconv"
	"strings"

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
}

// newServiceContainers builds the engine the configured launcher runs
// services on. Tests replace it with a fake; production detects docker or
// podman.
// serviceHostName names the node agent co-located with this server.
var serviceHostName = func() (string, error) {
	h, err := os.Hostname()
	if err == nil && h == "" {
		err = errors.New("empty hostname")
	}
	return h, err
}

var newServiceContainers = func(log interfaces.Logger) (serviceContainers, error) {
	return orchestration.NewExecContainerRuntime(log)
}

// composedServicePlaneRuntime returns the service plane the node was
// composed with (WithServicePlane), or nil when it was composed without one:
// there is no operator switch for it. The composer's Verifier is the only
// manifest trust; the node adds none. A runtime without a Launcher gets the
// node's own container launcher. No Appraiser is added, so without the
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
	engine, err := newServiceContainers(logger.NewAdapter(s.logger))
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
	rt.Launcher = &containerLauncher{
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
	}
	return &rt, nil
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
// there; nothing is injected on its behalf.
func (l *containerLauncher) deliverIdentity(ctx context.Context, svc *serviceplane.Service, spec *orchestration.ContainerSpec) error {
	var store grants.SecretStore
	if l.credentials != nil {
		store = l.credentials()
	}
	if store == nil || reflect.ValueOf(store).IsNil() {
		return fmt.Errorf("%w: no secrets store holds the service identity", errServiceUnenforceable)
	}
	if l.credentialRoot == "" {
		return fmt.Errorf("%w: no directory to deliver the service identity in", errServiceUnenforceable)
	}
	svid, tls, err := grants.WorkloadCredentials(ctx, store, &svc.Manifest)
	if err != nil {
		return fmt.Errorf("deliver the initial identity: %w", err)
	}
	dir := l.credentialDir(svc)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for file, data := range map[string][]byte{"svid.pem": svid, "tls.pem": tls} {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o400); err != nil {
			return errors.Join(err, os.RemoveAll(dir))
		}
	}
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
	return nil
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
	return filepath.Join(l.credentialRoot, serviceContainerName(svc))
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
// launcher's node on a service not yet placed when place is set.
func (l *containerLauncher) owner(svc *serviceplane.Service, place bool) (serviceContainers, error) {
	if l.node == "" {
		return nil, &ServiceNodeUnreachableError{Tenant: svc.Tenant, Name: svc.Name, Node: svc.Node}
	}
	if svc.Node == "" && place {
		svc.Node = l.node
	}
	if svc.Node != l.node {
		return nil, &ServiceNodeUnreachableError{Tenant: svc.Tenant, Name: svc.Name, Node: svc.Node, Local: l.node}
	}
	return l.engine, nil
}

// singleServiceContainer is the one container a service runs on this node.
// A unit of more than one container, or whose one container is not main,
// is refused with errServiceUnenforceable: this launcher runs one container
// per instance, and starts no part of a unit it cannot run whole.
func singleServiceContainer(m *serviceplane.Manifest) (serviceplane.Container, error) {
	if len(m.Containers) != 1 {
		return serviceplane.Container{}, fmt.Errorf("%w: a unit of %d containers; this node runs one main container per service",
			errServiceUnenforceable, len(m.Containers))
	}
	c := m.Containers[0]
	if c.RoleOrMain() != serviceplane.RoleMain {
		return serviceplane.Container{}, fmt.Errorf("%w: container %q has role %q; this node runs one main container per service",
			errServiceUnenforceable, c.Name, c.Role)
	}
	return c, nil
}

// serviceContainerName names the container of one service instance. The
// instance Deploy launched has no slot and is named "live". Tenants and
// names may hold hyphens, so the pair is hashed with a separator neither
// can contain: two services never share a container name.
func serviceContainerName(svc *serviceplane.Service) string {
	slot := svc.Slot
	if slot == "" {
		slot = "live"
	}
	sum := sha256.Sum256([]byte(svc.Tenant + "\x00" + svc.Name))
	return "qbsvc-" + hex.EncodeToString(sum[:12]) + "-" + slot
}

// Launch pulls the image of the manifest's one container by digest and runs
// it; a unit of more than one container is refused (singleServiceContainer).
// A container left over under the same name is removed first, so a relaunch
// replaces it.
func (l *containerLauncher) Launch(ctx context.Context, svc *serviceplane.Service) error {
	engine, err := l.owner(svc, true)
	if err != nil {
		return err
	}
	m := svc.Manifest
	// A unit this launcher cannot run whole is refused before the engine is
	// touched.
	container, err := singleServiceContainer(&m)
	if err != nil {
		return fmt.Errorf("launch %s/%s: %w", svc.Tenant, svc.Name, err)
	}
	name := serviceContainerName(svc)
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
	spec := &orchestration.ContainerSpec{
		Name:        name,
		Image:       container.Image.Reference,
		ImageDigest: container.Image.Digest,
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
	if err := applyServiceIsolation(&m, spec); err != nil {
		return err
	}
	// A parameter is read only after the launch is measured, so an engine
	// that does not measure one cannot start a unit that references any.
	// The refusal comes before the prior instance's identity and container
	// are touched.
	if referencesParameters(&m) && !orchestration.ResolvesConfig(engine) {
		return fmt.Errorf("launch %s/%s: %w: the engine does not measure the launch its parameters need: %w",
			svc.Tenant, svc.Name, errServiceUnenforceable, orchestration.ErrConfigUnresolved)
	}
	// The instance starts with its identity or not at all.
	if err := l.deliverIdentity(ctx, svc, spec); err != nil {
		return err
	}
	// Parameter references ride the spec as references: the engine resolves
	// them after it measures the launch. One that does not resolve starts
	// nothing.
	cfg, err := l.deliverConfig(svc, spec)
	if err != nil {
		return err
	}
	// Parameter files are written only inside Run. Until then the directory
	// holds the files of the instance this launch replaces, which still runs
	// when the pull or the removal fails: neither failure removes them.
	image := container.Image.Reference + "@" + container.Image.Digest
	if err := engine.Pull(ctx, image); err != nil {
		return err
	}
	if err := ignoreContainerNotFound(engine.Remove(ctx, name)); err != nil {
		return err
	}
	// Run can start a container and still fail: the engine verifies the
	// pinned image after a detached start and reports the started ID with
	// the error. That container is removed here, so a rejected image never
	// keeps running while the plane records a failed launch.
	id, err := engine.Run(ctx, spec)
	if err == nil {
		svc.Endpoint = endpoint
		svc.Config = cfg.resolutions()
		return nil
	}
	if id == "" {
		id = name
	}
	return errors.Join(err, ignoreContainerNotFound(engine.Remove(ctx, id)), cfg.cleanup())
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
// errServiceUnenforceable. Volume claims are carried as claims: a runtime
// without a volume attacher refuses a spec that carries them rather than
// launch the service without its storage.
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
		spec.Volumes = append(spec.Volumes, orchestration.VolumeClaim{
			Name:      v.Name,
			SizeBytes: v.SizeBytes,
			FSType:    fsType,
			Target:    v.MountPath,
		})
	}
	return nil
}

// healthServed refuses a probe and a restart policy other than Always,
// which this node does not run yet (row unit-health): a launch that dropped
// them would serve an instance nothing checks and restart one its policy
// leaves down. An empty policy is Always, a service's default.
func healthServed(m *serviceplane.Manifest) error {
	for i, c := range m.Containers {
		for _, p := range []struct {
			name string
			set  bool
		}{
			{"livenessProbe", c.LivenessProbe != nil},
			{"readinessProbe", c.ReadinessProbe != nil},
			{"startupProbe", c.StartupProbe != nil},
		} {
			if p.set {
				return &serviceplane.ProbeError{
					Field:  fmt.Sprintf("containers[%d].%s", i, p.name),
					Reason: fmt.Sprintf("container %q sets a %s, which this node does not run", c.Name, p.name),
				}
			}
		}
	}
	if m.RestartPolicy != "" && m.RestartPolicy != serviceplane.RestartAlways {
		return &serviceplane.ManifestError{
			Field:  "restartPolicy",
			Reason: fmt.Sprintf("%q is a restart policy this node does not apply", m.RestartPolicy),
		}
	}
	return nil
}

// AdmitManifest refuses a manifest this launcher would refuse at every
// launch: a probe or a restart policy it does not run. The plane asks it
// before it stores the record or issues a grant (serviceplane
// ManifestAdmitter); it changes nothing.
func (l *containerLauncher) AdmitManifest(m *serviceplane.Manifest) error {
	return healthServed(m)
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

// Halt stops and removes the instance's container. A container that is
// already gone is halted.
func (l *containerLauncher) Halt(ctx context.Context, svc *serviceplane.Service) error {
	engine, err := l.owner(svc, false)
	if err != nil {
		return err
	}
	name := serviceContainerName(svc)
	if err := ignoreContainerNotFound(engine.Stop(ctx, name)); err != nil {
		return err
	}
	if err := ignoreContainerNotFound(engine.Remove(ctx, name)); err != nil {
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
	return os.RemoveAll(l.credentialDir(svc))
}

// Running reports whether svc's active instance still runs on this
// launcher's engine: a container that has exited, or is gone, answers
// false. A service owned by another node agent, or by none, is refused
// with ServiceNodeUnreachableError (matching
// serviceplane.ErrNodeUnreachable), never reported exited.
func (l *containerLauncher) Running(ctx context.Context, svc *serviceplane.Service) (bool, error) {
	engine, err := l.owner(svc, false)
	if err != nil {
		return false, err
	}
	running, err := engine.IsRunning(ctx, serviceContainerName(svc))
	if errors.Is(err, orchestration.ErrContainerNotFound) {
		return false, nil
	}
	return running, err
}

// Wait reads, without blocking, whether the job instance svc names has
// exited and with what code. A container that is gone wraps
// serviceplane.ErrInstanceGone; an instance another node owns is refused.
func (l *containerLauncher) Wait(ctx context.Context, svc *serviceplane.Service) (serviceplane.ExitStatus, error) {
	engine, err := l.owner(svc, false)
	if err != nil {
		return serviceplane.ExitStatus{}, err
	}
	code, exited, err := engine.ExitCode(ctx, serviceContainerName(svc))
	if errors.Is(err, orchestration.ErrContainerNotFound) {
		return serviceplane.ExitStatus{}, fmt.Errorf("%w: %s/%s slot %s: %w", serviceplane.ErrInstanceGone, svc.Tenant, svc.Name, svc.Slot, err)
	}
	if err != nil {
		return serviceplane.ExitStatus{}, err
	}
	return serviceplane.ExitStatus{Exited: exited, Code: code}, nil
}

func ignoreContainerNotFound(err error) error {
	if errors.Is(err, orchestration.ErrContainerNotFound) {
		return nil
	}
	return err
}
