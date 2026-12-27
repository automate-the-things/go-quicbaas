package serviceplane

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
)

// Manifest is what a service is: the image it runs, the policies it runs
// under, what it is given and where it may run. It is signed as a whole
// (SignedManifest) and stored as signed; a change is a redeploy.
type Manifest struct {
	// Tenant scopes the service.
	Tenant string `json:"tenant"`
	// Name is the service's registered name, unique within the tenant: a DNS
	// label.
	Name string `json:"name"`
	// Namespace qualifies the name: the service is <name>.<namespace>, and
	// its workload identity path is svc/<name>.<namespace>, one segment. A
	// DNS label; empty is DefaultNamespace. A tenant's own manifest may not
	// use a namespace beginning sys- or ext-.
	Namespace string `json:"namespace,omitempty"`
	// Containers are the containers of the service's unit, each with a role
	// (docs/native-descriptor/engineering.md §4.1): at least one main, every
	// name a DNS label unique in the list. Init containers run in list order,
	// each to completion, before the main and sidecar containers start in
	// the unit's one sandbox (row unit-composition).
	Containers []Container `json:"containers"`
	// Policy names the sandbox, mount and network policies.
	Policy PolicyRefs `json:"policy"`
	// Resources bounds what the service may use.
	Resources Resources `json:"resources"`
	// Env is the service's environment: each variable a literal value or a
	// reference to a parameter or a secret, resolved at launch for that
	// instance (row unit-config). Names are unique. Absent leaves the signed
	// payload as it was before env existed.
	Env []EnvVar `json:"env,omitempty"`
	// Volumes the node agent attaches at launch.
	Volumes []Volume `json:"volumes,omitempty"`
	// Ports the service listens on.
	Ports []Port `json:"ports,omitempty"`
	// Role names a stored role of the tenant, built-in or the tenant's own,
	// the service runs under; deploy grants its RBAC from it, and a role the
	// tenant has not stored refuses the deploy at the RBAC grant.
	Role string `json:"role"`
	// Placement constrains the nodes the service may run on.
	Placement Placement `json:"placement"`
	// Class is the privilege class the service runs in. Empty means
	// standard. The broker class is refused until its grants exist.
	Class Class `json:"class,omitempty"`
	// Scale is how many instances the service runs. Absent is one replica;
	// an absent scale leaves the signed payload as it was before scale
	// existed.
	Scale *Scale `json:"scale,omitempty"`
	// Rollout is how a release replaces the running instances. Absent is
	// ab-switch.
	Rollout *RolloutSpec `json:"rollout,omitempty"`
	// RestartPolicy is what becomes of a failed instance of the service:
	// Always, OnFailure or Never; empty is Always. A job sets its own,
	// JobManifest.RestartPolicy, and refuses this one. Absent leaves the
	// signed payload as it was before the policy existed.
	RestartPolicy RestartPolicy `json:"restartPolicy,omitempty"`
	// IsolationClass is the isolation the unit runs in: node or
	// confidential-vm. kata-qemu-snp and kata-qemu-tdx are accepted for
	// confidential-vm, and do not require the platform they name; empty is
	// node. The field stays as it was signed:
	// ResolveIsolationClass answers the class it names. Absent leaves the
	// signed payload as it was before the field existed. A confidential-vm
	// unit runs through the node's sandbox provider, and is refused with
	// ErrSandboxProvider where there is none.
	IsolationClass IsolationClass `json:"isolationClass,omitempty"`
}

// restartPolicyOrDefault is the service's restart policy.
func (m *Manifest) restartPolicyOrDefault() RestartPolicy {
	if m.RestartPolicy == "" {
		return RestartAlways
	}
	return m.RestartPolicy
}

// Class is a service's privilege class.
type Class string

const (
	// ClassStandard is the default class: an unprivileged tenant service.
	ClassStandard Class = "standard"
	// ClassBroker is the privileged broker class.
	ClassBroker Class = "broker"
)

// Image pins the service's image.
type Image struct {
	// Reference is the repository the image is pulled from.
	Reference string `json:"reference"`
	// Digest is the content digest, "<algorithm>:<hex>".
	Digest string `json:"digest"`
	// Provenance references the image's provenance attestation.
	Provenance string `json:"provenance"`
}

// ContainerRole is the part a container plays in its unit.
type ContainerRole string

const (
	// RoleMain is the unit's workload: the role of a container that names
	// none.
	RoleMain ContainerRole = "main"
	// RoleInit runs, in list order, to completion before any main or
	// sidecar container starts.
	RoleInit ContainerRole = "init"
	// RoleSidecar starts with the main containers and stops after them.
	RoleSidecar ContainerRole = "sidecar"
)

// Container is one container of a service's unit.
type Container struct {
	// Name is the container's name: a DNS label unique in the unit.
	Name string `json:"name"`
	// Role is main, init or sidecar; empty is main.
	Role ContainerRole `json:"role,omitempty"`
	// Image is the image the container runs, pinned by digest.
	Image Image `json:"image"`
	// LivenessProbe, when set, checks that the container still works; a
	// failed liveness probe fails the instance. Refused on an init
	// container.
	LivenessProbe *Probe `json:"livenessProbe,omitempty"`
	// ReadinessProbe, when set, checks that the container can be served; an
	// unready instance is not registered. Refused on an init container.
	ReadinessProbe *Probe `json:"readinessProbe,omitempty"`
	// StartupProbe, when set, holds the liveness and readiness probes until
	// it first succeeds; a failed startup probe fails the instance. Refused
	// on an init container.
	StartupProbe *Probe `json:"startupProbe,omitempty"`
}

// RoleOrMain is the container's role, main when it names none.
func (c *Container) RoleOrMain() ContainerRole {
	if c.Role == "" {
		return RoleMain
	}
	return c.Role
}

// MainContainer is the first container of the unit whose role is main, and
// false when the unit has none.
func (m *Manifest) MainContainer() (Container, bool) {
	for _, c := range m.Containers {
		if c.RoleOrMain() == RoleMain {
			return c, true
		}
	}
	return Container{}, false
}

// PolicyRefs names the policies the service runs under.
type PolicyRefs struct {
	Sandbox string `json:"sandbox"`
	Mount   string `json:"mount"`
	Network string `json:"network"`
}

// Resources bounds a service's CPU and memory.
type Resources struct {
	MilliCPU    int64 `json:"milli_cpu"`
	MemoryBytes int64 `json:"memory_bytes"`
}

// Volume is a volume attached at launch.
type Volume struct {
	Name      string `json:"name"`
	MountPath string `json:"mount_path"`
	// SizeBytes sizes a volume the node provisions. It is the volume's
	// source unless Secret or Parameters is set, and then it is zero.
	SizeBytes int64 `json:"size_bytes"`
	// Secret delivers a secret as read-only files at MountPath, resolved at
	// launch through go-xkms key release.
	Secret *SecretRef `json:"secret,omitempty"`
	// Parameters delivers parameters as read-only files at MountPath,
	// resolved at launch from the tenant's parameter store.
	Parameters *ParameterRef `json:"parameters,omitempty"`
}

// EnvVar is one environment variable of the service. Exactly one of Value
// and ValueFrom is set; an empty literal is a Value pointing at "".
type EnvVar struct {
	Name      string       `json:"name"`
	Value     *string      `json:"value,omitempty"`
	ValueFrom *ValueSource `json:"valueFrom,omitempty"`
}

// ValueSource is where an environment variable's value comes from: exactly
// one of ParameterRef and SecretRef.
type ValueSource struct {
	ParameterRef *ParameterRef `json:"parameterRef,omitempty"`
	SecretRef    *SecretRef    `json:"secretRef,omitempty"`
}

// ParameterRef names a path in the tenant's parameter store. The manifest
// carries the reference only; the value is read at launch for the instance.
type ParameterRef struct {
	Path string `json:"path"`
	// RollOnChange starts a rollout of the service when the referenced
	// value changes. Default false.
	RollOnChange bool `json:"rollOnChange,omitempty"`
}

// SecretRef names a path in the tenant's secret store. The manifest carries
// the reference only; the value is released at launch to the instance.
type SecretRef struct {
	Path string `json:"path"`
	// Version pins the secret's version; zero is the current version.
	Version int64 `json:"version,omitempty"`
	// RollOnChange starts a rollout of the service when the referenced
	// value changes. Default false.
	RollOnChange bool `json:"rollOnChange,omitempty"`
}

// Port is a port the service listens on.
type Port struct {
	Name     string `json:"name"`
	Port     uint16 `json:"port"`
	Protocol string `json:"protocol"`
}

// Placement is where a service's instances may run, declared in the
// placement engine's own terms (pkg/scheduler/placement, PlacementRequest)
// with the engine's field names (docs/native-descriptor/engineering.md
// §3.1). It is applied once per instance (Manifest.PlacementRequest): the
// workload is the instance and the group is the service's full name. The
// fleet PlacementSpec is not used.
type Placement struct {
	// Constraints are hard requirements on node labels: In, NotIn, Exists
	// or DoesNotExist, the last two with no values.
	Constraints []placement.Constraint `json:"constraints,omitempty"`
	// Affinity attracts each instance to the nodes hosting the services
	// whose full names (<name>.<namespace>) the terms' groups are.
	Affinity []placement.AffinityTerm `json:"affinity,omitempty"`
	// AntiAffinity repels each instance from those nodes.
	AntiAffinity []placement.AffinityTerm `json:"anti_affinity,omitempty"`
	// Spread spreads the service's instances across a topology domain.
	Spread *placement.SpreadConstraint `json:"spread,omitempty"`
	// Strategy ranks the feasible nodes: binpack or spread, spread when
	// empty.
	Strategy placement.Strategy `json:"strategy,omitempty"`
}

// Scale is the instance count of a service: a replica count, or one
// instance on every node PerNode matches.
type Scale struct {
	// Replicas is the instance count, 0 or more; absent is 1. Mutually
	// exclusive with PerNode.
	Replicas *int `json:"replicas,omitempty"`
	// PerNode runs one instance on every node these label constraints
	// match; an empty list matches every node. Nil is no perNode: a
	// pointer, so an empty list survives signing as "perNode": [].
	PerNode *[]placement.Constraint `json:"perNode,omitempty"`
	// StableIdentity keeps each ordinal's name and volumes, and rolls the
	// instances out in ordinal order.
	StableIdentity bool `json:"stableIdentity,omitempty"`
	// MinAvailable is the instance count kept available during drain and
	// rollout: 0 to Replicas.
	MinAvailable int `json:"minAvailable,omitempty"`
}

// RolloutSpec is the strategy a release rolls out by.
type RolloutSpec struct {
	// Strategy is ab-switch or rolling; empty is ab-switch.
	Strategy string `json:"strategy,omitempty"`
	// MaxSurge is how many instances rolling may run above the scale;
	// absent is 1.
	MaxSurge *int `json:"maxSurge,omitempty"`
	// MaxUnavailable is how many instances rolling may take below the
	// scale; absent is 0. MaxSurge and MaxUnavailable are not both 0.
	MaxUnavailable *int `json:"maxUnavailable,omitempty"`
}

// The rollout strategies a manifest may name.
const (
	strategyABSwitch = "ab-switch"
	strategyRolling  = "rolling"
)

// replicas is the manifest's replica count, 1 when it declares none. A
// perNode scale has no count of its own: it answers 0.
func (m *Manifest) replicas() int {
	switch {
	case m.Scale == nil:
		return 1
	case m.Scale.Replicas != nil:
		return *m.Scale.Replicas
	case m.Scale.PerNode != nil:
		return 0
	}
	return 1
}

// perNode reports whether the manifest runs one instance per matching node.
func (m *Manifest) perNode() bool { return m.Scale != nil && m.Scale.PerNode != nil }

// minAvailable is the manifest's minimum available instance count, 0 when
// it declares none.
func (m *Manifest) minAvailable() int {
	if m.Scale == nil {
		return 0
	}
	return m.Scale.MinAvailable
}

// strategy is the manifest's rollout strategy, ab-switch when it names none.
func (m *Manifest) strategy() string {
	if m.Rollout == nil || m.Rollout.Strategy == "" {
		return strategyABSwitch
	}
	return m.Rollout.Strategy
}

// maxSurge is the rolling surge bound, 1 when the manifest declares none.
func (m *Manifest) maxSurge() int {
	if m.Rollout == nil || m.Rollout.MaxSurge == nil {
		return 1
	}
	return *m.Rollout.MaxSurge
}

// maxUnavailable is the rolling unavailable bound, 0 when the manifest
// declares none.
func (m *Manifest) maxUnavailable() int {
	if m.Rollout == nil || m.Rollout.MaxUnavailable == nil {
		return 0
	}
	return *m.Rollout.MaxUnavailable
}

// validateScale checks the scale and rollout fields.
func (m *Manifest) validateScale() error {
	if sc := m.Scale; sc != nil {
		switch {
		case sc.Replicas != nil && sc.PerNode != nil:
			return &ManifestError{Field: "scale", Reason: "replicas and perNode are mutually exclusive"}
		case sc.PerNode != nil && *sc.PerNode == nil:
			// A pointer to a nil list signs as "perNode": null, which
			// verification refuses: an empty list is written [].
			return &ManifestError{Field: "scale.perNode", Reason: "is null: give a list, empty for every node"}
		case sc.Replicas != nil && *sc.Replicas < 0:
			return &ManifestError{Field: "scale.replicas", Reason: "must be 0 or more"}
		case sc.MinAvailable < 0:
			return &ManifestError{Field: "scale.minAvailable", Reason: "must be 0 or more"}
		case m.minAvailable() > m.replicas():
			// A perNode scale has no count of its own (replicas answers
			// 0), so its minAvailable is bounded at 0 as the plan reads.
			return &ManifestError{Field: "scale.minAvailable", Reason: "exceeds replicas"}
		}
		if sc.PerNode != nil {
			req, err := m.PlacementRequest(m.InstanceName(0))
			if err != nil {
				return err
			}
			req.Constraints = append(req.Constraints, *sc.PerNode...)
			if err := placement.ValidatePlacementRequest(req); err != nil {
				return &ManifestError{Field: "scale.perNode", Reason: err.Error()}
			}
		}
	}
	if ro := m.Rollout; ro != nil {
		switch {
		case ro.Strategy != "" && ro.Strategy != strategyABSwitch && ro.Strategy != strategyRolling:
			return &ManifestError{Field: "rollout.strategy", Reason: "must be ab-switch or rolling"}
		case ro.MaxSurge != nil && *ro.MaxSurge < 0:
			return &ManifestError{Field: "rollout.maxSurge", Reason: "must be 0 or more"}
		case ro.MaxUnavailable != nil && *ro.MaxUnavailable < 0:
			return &ManifestError{Field: "rollout.maxUnavailable", Reason: "must be 0 or more"}
		case m.maxSurge() == 0 && m.maxUnavailable() == 0:
			return &ManifestError{Field: "rollout", Reason: "maxSurge and maxUnavailable are both 0"}
		}
	}
	return nil
}

// perNodeProbe reads a manifest's perNode as the JSON it was written as. A
// struct decode gives "perNode": null the same nil as an absent perNode,
// which runs one replica; the probe tells the two apart. It decodes with
// encoding/json, so it matches the key the struct decode matched.
type perNodeProbe struct {
	Scale *struct {
		PerNode json.RawMessage `json:"perNode"`
	} `json:"scale"`
}

// refuse refuses a perNode written as null, as an empty perNode is.
func (p *perNodeProbe) refuse() error {
	if p.Scale != nil && string(p.Scale.PerNode) == "null" {
		return &ManifestError{Field: "scale.perNode", Reason: "is null: omit it, or give the node constraints"}
	}
	return nil
}

// refuseNullPerNode refuses a manifest payload that writes "perNode": null.
// payload has already decoded as a Manifest.
func refuseNullPerNode(payload []byte) error {
	var p perNodeProbe
	if err := json.Unmarshal(payload, &p); err != nil {
		return &ManifestError{Field: "manifest", Reason: "does not decode: " + err.Error()}
	}
	return p.refuse()
}

// Placement resources an instance requests: the engine's resource names.
const (
	PlacementResourceCPU    = "cpu_millis"
	PlacementResourceMemory = "memory_bytes"
)

// FullName is the service's full name, <name>.<namespace>, the namespace
// "default" when the manifest gives none. It is the placement group of the
// service's instances.
func (m *Manifest) FullName() string {
	return m.Name + "." + m.NamespaceOrDefault()
}

// InstanceName is the name of the service's instance of the given ordinal:
// <name>-<ordinal>.<namespace>.
func (m *Manifest) InstanceName(ordinal int) string {
	return m.Name + "-" + strconv.Itoa(ordinal) + "." + m.NamespaceOrDefault()
}

// PlacementRequest is the placement engine's request for one instance of
// the service: the workload is the instance, the group the service's full
// name, the resources the manifest's, and the constraints, affinity,
// anti-affinity, spread and strategy the manifest's placement, the strategy
// spread when the manifest names none. A request the engine would refuse
// is refused here with a ManifestError on placement, and an empty instance
// is refused.
func (m *Manifest) PlacementRequest(instance string) (*placement.PlacementRequest, error) {
	if strings.TrimSpace(instance) == "" {
		return nil, &ManifestError{Field: "placement", Reason: "the instance to place is empty"}
	}
	p := m.Placement
	strategy := p.Strategy
	if strategy == "" {
		strategy = placement.StrategySpread
	}
	req := &placement.PlacementRequest{
		WorkloadID: instance,
		Group:      m.FullName(),
		Resources: map[string]int64{
			PlacementResourceCPU:    m.Resources.MilliCPU,
			PlacementResourceMemory: m.Resources.MemoryBytes,
		},
		Constraints:  append([]placement.Constraint(nil), p.Constraints...),
		Affinity:     append([]placement.AffinityTerm(nil), p.Affinity...),
		AntiAffinity: append([]placement.AffinityTerm(nil), p.AntiAffinity...),
		Strategy:     strategy,
	}
	if p.Spread != nil {
		spread := *p.Spread
		req.Spread = &spread
	}
	if err := validatePlacement(m.FullName(), req); err != nil {
		return nil, err
	}
	return req, nil
}

// validatePlacement refuses a request the placement engine would refuse,
// an affinity or anti-affinity group that is not a service's full name, and
// a strategy other than binpack or spread.
func validatePlacement(self string, req *placement.PlacementRequest) error {
	if err := placement.ValidatePlacementRequest(req); err != nil {
		return &ManifestError{Field: "placement", Reason: err.Error()}
	}
	for field, terms := range map[string][]placement.AffinityTerm{"affinity": req.Affinity, "anti_affinity": req.AntiAffinity} {
		for _, t := range terms {
			name, ns, ok := strings.Cut(t.Group, ".")
			if !ok || !dnsLabel.MatchString(name) || !dnsLabel.MatchString(ns) {
				return &ManifestError{Field: "placement." + field, Reason: "group " + strconv.Quote(t.Group) + " is not a service's full name <name>.<namespace>"}
			}
			if t.Group == self {
				return &ManifestError{Field: "placement." + field, Reason: "group " + strconv.Quote(t.Group) + " is the service itself; spread places a service's own instances"}
			}
		}
	}
	if req.Strategy != placement.StrategyBinPack && req.Strategy != placement.StrategySpread {
		return &ManifestError{Field: "placement.strategy", Reason: "must be binpack or spread"}
	}
	return nil
}

var (
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	digests  = map[string]int{"sha256": 64, "sha384": 96, "sha512": 128}
	hexLower = regexp.MustCompile(`^[0-9a-f]+$`)
)

// Validate reports the first field that makes the manifest unusable.
func (m *Manifest) Validate() error {
	switch {
	case strings.TrimSpace(m.Tenant) == "":
		return &ManifestError{Field: "tenant", Reason: "is empty"}
	case strings.ContainsAny(m.Tenant, "/ \t\n"):
		return &ManifestError{Field: "tenant", Reason: "contains a slash or a space"}
	case !dnsLabel.MatchString(m.Name):
		return &ManifestError{Field: "name", Reason: "is not a DNS label"}
	case m.Namespace != "" && !dnsLabel.MatchString(m.Namespace):
		return &ManifestError{Field: "namespace", Reason: "is not a DNS label"}
	case pluginns.IsReserved(pluginns.SurfaceDescriptor, m.Namespace) && !qrdbsdk.IsSystemTenant(m.Tenant):
		return &ManifestError{Field: "namespace", Reason: "begins sys- or ext-, which a tenant's own manifest may not use"}
	case m.Policy.Sandbox == "" || m.Policy.Mount == "" || m.Policy.Network == "":
		return &ManifestError{Field: "policy", Reason: "sandbox, mount and network policies are all required"}
	case m.Resources.MilliCPU <= 0:
		return &ManifestError{Field: "resources.milli_cpu", Reason: "must be positive"}
	case m.Resources.MemoryBytes <= 0:
		return &ManifestError{Field: "resources.memory_bytes", Reason: "must be positive"}
	case m.Class != "" && m.Class != ClassStandard && m.Class != ClassBroker:
		return &ManifestError{Field: "class", Reason: "must be standard or broker"}
	}
	switch m.restartPolicyOrDefault() {
	case RestartAlways, RestartOnFailure, RestartNever:
	default:
		return &ManifestError{Field: "restartPolicy", Reason: "must be Always, OnFailure or Never"}
	}
	if _, err := ResolveIsolationClass(m.IsolationClass); err != nil {
		return err
	}
	// The ports come before the containers: a probe names its port, and a
	// repeated name is reported as such, never as a probe fault.
	if err := validatePorts(m.Ports); err != nil {
		return err
	}
	if err := validateContainers(m.Containers, m.Ports); err != nil {
		return err
	}
	if err := validateRole(m.Role); err != nil {
		return err
	}
	if err := validateEnv(m.Env); err != nil {
		return err
	}
	if err := validateVolumes(m.Volumes); err != nil {
		return err
	}
	if err := m.validateScale(); err != nil {
		return err
	}
	// The placement is checked as the engine will receive it, for a
	// stand-in instance: the instance's own name is the only part of the
	// request the manifest does not give.
	_, err := m.PlacementRequest(m.FullName() + "-0")
	return err
}

// validateContainers refuses a unit with no main container, a container
// whose name is not a DNS label or repeats another's, a role other than
// main, init or sidecar (empty is main), and an image without a reference,
// a provenance or a digest. Each probe a container sets is checked against
// the manifest's ports (Probe.Validate), and a probe on an init container is
// refused: an init container runs to completion and is never served. Each
// refusal names the container's field.
func validateContainers(cs []Container, ports []Port) error {
	if len(cs) == 0 {
		return &ManifestError{Field: "containers", Reason: "is empty: a unit needs one main container"}
	}
	seen := make(map[string]int, len(cs))
	hasMain := false
	for i := range cs {
		c := &cs[i]
		field := "containers[" + strconv.Itoa(i) + "]"
		if !dnsLabel.MatchString(c.Name) {
			return &ManifestError{Field: field + ".name", Reason: "is not a DNS label"}
		}
		if j, dup := seen[c.Name]; dup {
			return &ManifestError{Field: field + ".name", Reason: "repeats containers[" + strconv.Itoa(j) + "].name " + strconv.Quote(c.Name)}
		}
		seen[c.Name] = i
		switch c.RoleOrMain() {
		case RoleMain:
			hasMain = true
		case RoleInit, RoleSidecar:
		default:
			return &ManifestError{Field: field + ".role", Reason: "must be main, init or sidecar"}
		}
		switch {
		case strings.TrimSpace(c.Image.Reference) == "":
			return &ManifestError{Field: field + ".image.reference", Reason: "is empty"}
		case strings.TrimSpace(c.Image.Provenance) == "":
			return &ManifestError{Field: field + ".image.provenance", Reason: "is empty"}
		}
		if err := validateDigest(field+".image.digest", c.Image.Digest); err != nil {
			return err
		}
		if err := validateContainerProbes(field, c, ports); err != nil {
			return err
		}
	}
	if !hasMain {
		return &ManifestError{Field: "containers", Reason: "has no main container"}
	}
	return nil
}

// ReadinessGated reports whether m's instance is served only once its probes
// report it ready: some container sets a readiness or a startup probe.
func (m *Manifest) ReadinessGated() bool {
	for i := range m.Containers {
		if m.Containers[i].ReadinessGated() {
			return true
		}
	}
	return false
}

// ReadinessGated reports whether c sets a readiness or a startup probe.
func (c *Container) ReadinessGated() bool {
	return c.ReadinessProbe != nil || c.StartupProbe != nil
}

// validateContainerProbes checks each probe c sets, at field.livenessProbe,
// field.readinessProbe and field.startupProbe, and refuses any probe on an
// init container.
func validateContainerProbes(field string, c *Container, ports []Port) error {
	for _, p := range []struct {
		name  string
		probe *Probe
	}{
		{"livenessProbe", c.LivenessProbe},
		{"readinessProbe", c.ReadinessProbe},
		{"startupProbe", c.StartupProbe},
	} {
		if p.probe == nil {
			continue
		}
		at := field + "." + p.name
		if c.RoleOrMain() == RoleInit {
			return &ProbeError{Field: at, Reason: "is set on an init container, which runs to completion and is never served"}
		}
		if err := p.probe.Validate(at, ports); err != nil {
			return err
		}
	}
	return nil
}

func validateDigest(field, d string) error {
	alg, hex, ok := strings.Cut(d, ":")
	want, known := digests[alg]
	if !ok || !known || len(hex) != want || !hexLower.MatchString(hex) {
		return &ManifestError{Field: field, Reason: "is not a sha256, sha384 or sha512 digest"}
	}
	return nil
}

// validateRole admits a go-qrdb built-in role other than the Security
// Officer's: a service does cryptographic work, which the SO role is denied.
func validateRole(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return &ManifestError{Field: "role", Reason: "is empty"}
	case strings.ContainsAny(name, "@/ \t\n"):
		return &ManifestError{Field: "role", Reason: "contains an @, a slash or a space"}
	case name == role.RoleNameSO:
		return &ManifestError{Field: "role", Reason: "a service cannot run as the Security Officer"}
	}
	return nil
}

// DefaultNamespace is the namespace of a manifest that names none.
const DefaultNamespace = "default"

// NamespaceOrDefault answers the manifest's namespace, DefaultNamespace when
// it names none.
func (m *Manifest) NamespaceOrDefault() string {
	if m.Namespace == "" {
		return DefaultNamespace
	}
	return m.Namespace
}

// validateVolumes checks each volume has a unique DNS-label name, an
// absolute mount path and exactly one of a size, a secret and a parameter
// path. The mount path of a parameters volume must also be one a launch
// accepts, and no other parameters volume's.
func validateVolumes(vols []Volume) error {
	seen := make(map[string]bool, len(vols))
	mounted := make(map[string]bool)
	for i, v := range vols {
		switch {
		case !dnsLabel.MatchString(v.Name):
			return &ManifestError{Field: "volumes.name", Reason: "is not a DNS label"}
		case seen[v.Name]:
			return &ManifestError{Field: "volumes.name", Reason: "is repeated"}
		case !strings.HasPrefix(v.MountPath, "/"):
			return &ManifestError{Field: "volumes.mount_path", Reason: "is not absolute"}
		}
		seen[v.Name] = true
		field := fmt.Sprintf("volumes[%d]", i)
		switch {
		case v.Secret != nil && v.Parameters != nil:
			return &ConfigRefError{Field: field, Reason: "sets both secret and parameters: exactly one source"}
		case (v.Secret != nil || v.Parameters != nil) && v.SizeBytes != 0:
			return &ConfigRefError{Field: field + ".size_bytes", Reason: "is set beside a secret or parameters source: exactly one source"}
		case v.Secret != nil:
			if err := v.Secret.validate(field + ".secret"); err != nil {
				return err
			}
		case v.Parameters != nil:
			if err := v.Parameters.validate(field + ".parameters"); err != nil {
				return err
			}
			if err := validateParametersMountPath(field+".mount_path", v.MountPath, mounted); err != nil {
				return err
			}
		case v.SizeBytes <= 0:
			return &ManifestError{Field: "volumes.size_bytes", Reason: "must be positive"}
		}
	}
	return nil
}

// validateEnv checks each variable has a unique name and exactly one of a
// literal value and a reference, and that the name and the literal value are
// ones a launch accepts.
func validateEnv(env []EnvVar) error {
	seen := make(map[string]bool, len(env))
	for i, e := range env {
		field := fmt.Sprintf("env[%d]", i)
		switch {
		case e.Name == "":
			return &ConfigRefError{Field: field + ".name", Reason: "is empty"}
		case strings.ContainsAny(e.Name, "=\x00"):
			return &ConfigRefError{Field: field + ".name", Reason: "contains '=' or a NUL byte"}
		case seen[e.Name]:
			return &ConfigRefError{Field: field + ".name", Reason: fmt.Sprintf("%q is repeated", e.Name)}
		case e.Value != nil && e.ValueFrom != nil:
			return &ConfigRefError{Field: field, Reason: "sets both value and valueFrom: exactly one"}
		case e.Value == nil && e.ValueFrom == nil:
			return &ConfigRefError{Field: field, Reason: "sets neither value nor valueFrom: exactly one"}
		}
		if err := validateEnvEntry(field, &e); err != nil {
			return err
		}
		seen[e.Name] = true
		if e.ValueFrom != nil {
			if err := e.ValueFrom.validate(field + ".valueFrom"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *ValueSource) validate(field string) error {
	switch {
	case s.ParameterRef != nil && s.SecretRef != nil:
		return &ConfigRefError{Field: field, Reason: "sets both parameterRef and secretRef: exactly one"}
	case s.ParameterRef != nil:
		return s.ParameterRef.validate(field + ".parameterRef")
	case s.SecretRef != nil:
		return s.SecretRef.validate(field + ".secretRef")
	}
	return &ConfigRefError{Field: field, Reason: "sets neither parameterRef nor secretRef: exactly one"}
}

func (r *ParameterRef) validate(field string) error {
	if err := validateRefPath(field+".path", r.Path); err != nil {
		return err
	}
	return validateParameterPath(field+".path", r.Path)
}

func (r *SecretRef) validate(field string) error {
	if err := validateRefPath(field+".path", r.Path); err != nil {
		return err
	}
	if r.Version < 0 {
		return &ConfigRefError{Field: field + ".version", Reason: "is negative: omit it for the current version"}
	}
	return nil
}

// validateRefPath refuses an empty path, or one with a surrounding space or
// a control character, which no store resolves to the value meant.
func validateRefPath(field, path string) error {
	switch {
	case strings.TrimSpace(path) == "":
		return &ConfigRefError{Field: field, Reason: "is empty"}
	case strings.TrimSpace(path) != path:
		return &ConfigRefError{Field: field, Reason: "has leading or trailing space"}
	case strings.IndexFunc(path, unicode.IsControl) >= 0:
		return &ConfigRefError{Field: field, Reason: "contains a control character"}
	}
	return nil
}

func validatePorts(ports []Port) error {
	seen := make(map[string]bool, len(ports))
	names := make(map[string]bool, len(ports))
	for _, p := range ports {
		key := p.Protocol + "/" + strconv.Itoa(int(p.Port))
		switch {
		case !dnsLabel.MatchString(p.Name):
			return &ManifestError{Field: "ports.name", Reason: "is not a DNS label"}
		case p.Port == 0:
			return &ManifestError{Field: "ports.port", Reason: "must be positive"}
		case p.Protocol != "tcp" && p.Protocol != "udp":
			return &ManifestError{Field: "ports.protocol", Reason: "must be tcp or udp"}
		case names[p.Name]:
			// A probe names its port: a repeated name would make the port it
			// reaches depend on the order of the entries.
			return &ManifestError{Field: "ports.name", Reason: "is repeated"}
		case seen[key]:
			return &ManifestError{Field: "ports.port", Reason: "is repeated"}
		}
		seen[key] = true
		names[p.Name] = true
	}
	return nil
}

// ManifestDomain separates a manifest signature from every other signature
// the same key makes: the signature covers it, then the manifest's JSON
// encoding.
const ManifestDomain = "quicbaas.serviceplane.manifest.v1\n"

// signingPayload is the exact byte string a manifest signature covers: the
// domain, then the manifest's JSON encoding. encoding/json writes struct
// fields in declaration order and map keys sorted, so the encoding is stable.
func signingPayload(m *Manifest) ([]byte, error) {
	body, err := json.Marshal(m)
	if err != nil {
		return nil, &ManifestError{Field: "manifest", Reason: "does not encode: " + err.Error()}
	}
	return append([]byte(ManifestDomain), body...), nil
}
