// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package orchestration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"reflect"
	"strconv"
	"strings"
)

// ContainerRuntime abstracts OCI container operations.
//
// The default implementation (ExecContainerRuntime) shells out to docker or
// podman via exec.Command. It implements Tier 0 of the standalone
// trusted-agent model — launching and verifying an image by immutable content
// digest — and nothing above it: Tier 0 needs no hardware, so every host can
// satisfy it.
//
// Tiers 1 and 2 (host TPM quote against expected PCRs, and measured launch)
// are NOT on this interface. They live on AttestingContainerRuntime, which
// embeds this one and adds Attest; see container_attestation.go. A caller
// that needs attestation type-asserts for AttestingContainerRuntime rather
// than requiring every runtime to carry a TPM dependency it cannot use.
//
// Tier 3 — fleet-scale device registry, scheduled re-attestation, quarantine,
// golden-PCR policy management, network isolation — is deliberately absent.
// That is go-trusted-platform's domain; it fills the AttestingContainerRuntime
// seam and the Security().Attestation() orchestration seam rather than
// extending this interface.
type ContainerRuntime interface {
	// Run creates and starts a detached container. Returns the container ID.
	Run(ctx context.Context, spec *ContainerSpec) (string, error)

	// RunInteractive starts a container with stdin/stdout pipes for interactive
	// stdio communication (e.g., ACP JSON-RPC). The container runs in
	// foreground mode (-i) and the caller gets pipes to communicate with the
	// container's entrypoint process. Returns an InteractiveProcess that owns
	// the pipes and container lifecycle.
	RunInteractive(ctx context.Context, spec *ContainerSpec) (*InteractiveProcess, error)

	// Exec runs one command inside a container that is already running and
	// returns what it did. A non-zero exit status is reported on the result,
	// not raised as an error; an error means the command could not be run.
	// See container_exec.go — it is the engine's own publish path, and no
	// transport exposes it.
	Exec(ctx context.Context, containerID string, spec *ExecSpec) (*ExecResult, error)

	// Stop stops a running container.
	Stop(ctx context.Context, containerID string) error

	// Remove removes a container (force removes if running).
	Remove(ctx context.Context, containerID string) error

	// Logs returns the container's stdout/stderr logs.
	Logs(ctx context.Context, containerID string) (io.ReadCloser, error)

	// IsRunning checks if a container is running.
	IsRunning(ctx context.Context, containerID string) (bool, error)

	// IsAvailable checks if the container runtime (docker/podman) is installed.
	IsAvailable() bool

	// Pull fetches a container image from the remote registry. Used by agent
	// daemons at startup to pre-load the image map so first-spawn latency is
	// not gated on a network round-trip. Returns ContainerImagePullError on
	// failure; nil on success or when the image is already cached locally.
	Pull(ctx context.Context, image string) error
}

// RuntimeUnwrapper is a ContainerRuntime that wraps another one and names it,
// so a caller looking for an optional capability can find it on the wrapped
// runtime.
type RuntimeUnwrapper interface {
	Unwrap() ContainerRuntime
}

// ContainerVolumeReleaser is a runtime that holds volumes for containers and
// releases them for the container known under the first of keys (its ID or
// its name) that has a record. A caller that removed the container under
// another key than the one it was launched under releases them with it.
type ContainerVolumeReleaser interface {
	ReleaseContainer(ctx context.Context, keys ...string) error
}

// RecoveredVolumeReleaser is a runtime that recovered, at start, the volumes
// an earlier run of the node held, and releases them once their containers
// are gone.
type RecoveredVolumeReleaser interface {
	ReleaseRecovered(ctx context.Context) error
}

// PendingVolumeReleaser retries volume releases that failed earlier; the
// fleet reaper calls it each pass.
type PendingVolumeReleaser interface {
	RetryPendingReleases(ctx context.Context) error
}

// ContainerVolumeReconciler lists owner's containers through lister and
// releases the volumes of the containers it launched that the listing no
// longer shows; the fleet reaper lists through it each pass.
type ContainerVolumeReconciler interface {
	ReconcileVolumes(ctx context.Context, owner string, lister OwnedContainerLister) ([]OwnedContainer, error)
}

// RuntimeAs returns the first runtime in rt's wrapper chain, rt itself
// first, that implements T. The walk follows Unwrap and stops after 8 hops.
func RuntimeAs[T any](rt ContainerRuntime) (T, bool) {
	for i := 0; rt != nil && i < 8; i++ {
		if t, ok := rt.(T); ok {
			return t, true
		}
		u, ok := rt.(RuntimeUnwrapper)
		if !ok {
			break
		}
		rt = u.Unwrap()
	}
	var zero T
	return zero, false
}

// InteractiveProcess represents a running interactive container with stdio pipes.
// The caller uses Stdin and Stdout to communicate with the container's entrypoint
// process over newline-delimited JSON-RPC.
type InteractiveProcess struct {
	// ContainerID is the container name used to identify the container for
	// stop/remove operations. For interactive containers, this is always the
	// generated name passed via --name.
	ContainerID string

	// Stdin is a writer connected to the container's stdin. Close it to
	// signal EOF to the container process.
	Stdin io.WriteCloser

	// Stdout is a reader connected to the container's stdout.
	Stdout io.ReadCloser

	// Cleanup releases the private files the launch needed — currently the
	// 0600 --env-file that carries the container's environment (see
	// container_env_file.go). The runtime process reads that file at its own
	// pace, so the runtime cannot delete it itself; the OWNER of the returned
	// process is responsible for calling Cleanup exactly once when the
	// container is torn down. Nil when the spec carried no environment.
	Cleanup func()

	// Wait reports how the container's entrypoint process ended. Call it only
	// once Stdout has reached EOF: it reaps the runtime's foreground process,
	// which closes Stdout. It returns an unknown exit when ctx ends first, and
	// it is safe to call more than once. Nil when the runtime cannot report an
	// exit, which callers must read as "unknown", never as a clean exit.
	//
	// It is what tells a worker that crashed apart from a container stream the
	// infrastructure closed (go-quicbaas#1064): only the former has an exit
	// code of its own.
	Wait func(ctx context.Context) ContainerExit
}

// ContainerExit is how a container's entrypoint process ended, as far as the
// runtime could tell.
type ContainerExit struct {
	// Known is set when the runtime's foreground process exited on its own
	// with a status. It is unset when the process was killed by a signal, when
	// the wait failed, or when it did not finish within the caller's bound.
	Known bool

	// Code is the exit status, meaningful only when Known.
	Code int
}

// containerRuntimeFailureExitCode is the status docker and podman give their
// own failure — the runtime lost its daemon, or could not run the container —
// as opposed to a status the container's process chose.
const containerRuntimeFailureExitCode = 125

// WorkerCrashed reports whether the exit is the worker's own non-zero exit: a
// known status that is neither success nor the runtime's own failure.
func (e ContainerExit) WorkerCrashed() bool {
	return e.Known && e.Code != 0 && e.Code != containerRuntimeFailureExitCode
}

// ContainerSpec defines a container to run. No external library dependencies.
//
// The trust fields at the bottom are additive: every one of them is inert at
// its zero value, so a spec built before the trust dimension existed launches
// byte-for-byte the same command line it always did.
type ContainerSpec struct {
	Name       string            `json:"name"`
	Image      string            `json:"image"`
	Env        map[string]string `json:"env,omitempty"`
	Mounts     []ContainerMount  `json:"mounts,omitempty"`
	Ports      []string          `json:"ports,omitempty"` // "host:container"
	WorkDir    string            `json:"work_dir,omitempty"`
	Entrypoint []string          `json:"entrypoint,omitempty"` // override container entrypoint
	Command    []string          `json:"command,omitempty"`
	Args       []string          `json:"args,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	AutoRemove bool              `json:"auto_remove,omitempty"` // --rm flag
	Network    string            `json:"network,omitempty"`     // host, bridge, or custom
	GPUEnabled bool              `json:"gpu_enabled,omitempty"` // --gpus all
	User       string            `json:"user,omitempty"`        // --user uid:gid

	// MemoryBytes is the container's memory cgroup limit in bytes (--memory).
	// Zero leaves the runtime's own default, which is usually unbounded. A
	// tmpfs mount (ContainerMount.TmpfsSizeBytes) is backed by this same
	// memory cgroup, so a spec that sizes a tmpfs workspace without also
	// bounding this field can be OOM-killed by its own scratch space —
	// see ValidateTmpfsBudget, which a caller invokes explicitly once it
	// knows its own build/test memory headroom.
	MemoryBytes int64 `json:"memory_bytes,omitempty"`

	// MilliCPU is the container's CPU limit in thousandths of a CPU
	// (--cpus). Zero leaves the runtime's own default, which is unbounded.
	// It enters the digest only when set, so a spec without it keeps its
	// digest.
	MilliCPU int64 `json:"milli_cpu,omitempty"`

	// ReadOnlyRootfs mounts the container's root filesystem read-only
	// (--read-only). It enters the digest only when set.
	ReadOnlyRootfs bool `json:"read_only_rootfs,omitempty"`

	// PidsLimit bounds how many processes and threads the container may hold
	// at once (--pids-limit). Zero leaves the runtime's own default, which is
	// usually unbounded. A fork past the limit fails with EAGAIN inside the
	// container instead of exhausting the host's pid space. See
	// SandboxSecurity, which sets it on every sandboxed agent container.
	PidsLimit int64 `json:"pids_limit,omitempty"`

	// Ulimits sets per-process resource limits inside the container
	// (--ulimit name=soft:hard). Empty leaves the runtime's defaults — for
	// Docker an 8 MiB RLIMIT_MEMLOCK, which a suite holding mlocked secrets
	// exhausts (#1038). Ordering is not significant: the digest and the
	// emitted command line both sort by name. A resource may be named once.
	// See ContainerUlimit and SandboxSecurity, which sets the memlock limit on
	// every sandboxed agent container.
	Ulimits []ContainerUlimit `json:"ulimits,omitempty"`

	// --- Privilege dimension (measured; see ContainerConfigDigest) ---
	//
	// These three fields decide how much of the host a container can reach.
	// They are part of the launch configuration, not of the trust policy, so
	// they are folded into ContainerConfigDigest: a container flipped to
	// privileged, or granted CAP_SYS_ADMIN, MUST NOT measure the same as the
	// safe one an operator approved. Each is inert at its zero value, so a
	// spec that never sets them produces the command line it always did.

	// Privileged runs the container with the runtime's isolation removed
	// (--privileged): the full capability set, unmasked /proc and /sys, and
	// no seccomp or AppArmor confinement. It is close to host-equivalent
	// access and is therefore the single most important bit of the launch
	// configuration to measure.
	Privileged bool `json:"privileged,omitempty"`

	// CapAdd lists Linux capabilities granted on top of the runtime's
	// default set (--cap-add), in either the "CAP_SYS_ADMIN" or the bare
	// "SYS_ADMIN" spelling the runtime accepts. Ordering is not significant:
	// the digest and the emitted command line both sort the list, so two
	// specs naming the same capabilities measure and launch identically.
	CapAdd []string `json:"cap_add,omitempty"`

	// CapDrop lists Linux capabilities removed from the default set
	// (--cap-drop); "ALL" drops every one. Ordering is normalized exactly as
	// for CapAdd.
	CapDrop []string `json:"cap_drop,omitempty"`

	// PrivilegeClass names the service privilege class the container runs
	// in. Empty is the ordinary class; PrivilegeClassBroker is the only other
	// and the only one Validate lets carry Devices. Measured.
	PrivilegeClass string `json:"privilege_class,omitempty"`

	// Devices are host device nodes passed into the container (--device),
	// broker class only. A VolumeRuntime fills them from raw volume claims.
	// Measured.
	Devices []ContainerDevice `json:"devices,omitempty"`

	// --- Trust dimension (see container_trust.go and trust_policy.go) ---

	// ImageDigest pins the container to an immutable OCI content digest in
	// canonical "sha256:<hex>" form. When set, the runtime launches
	// "repository@sha256:<hex>" instead of the mutable tag in Image, and
	// verifies after launch that the container resolves to that digest.
	// It may also be supplied inline as "repository@sha256:<hex>" in Image;
	// when both are present they must agree.
	ImageDigest string `json:"image_digest,omitempty"`

	// ImageSignature carries optional detached endorsement material for
	// ImageDigest: a signature over the canonical digest string plus the
	// signer certificate chain. Verification is performed by the
	// Security().Attestation() surface, which composes the go-xkms
	// attestation verifier.
	ImageSignature *ImageSignature `json:"image_signature,omitempty"`

	// ReferenceValues names the signed reference values the Verifier
	// appraises a Tier 1 host quote against (see
	// Security().Attestation().PutReferenceValues). The runtime quotes the
	// PCRs those reference values cover. Required at TrustLevelAttested
	// and above.
	ReferenceValues string `json:"reference_values,omitempty"`

	// TrustLevel is the integrity tier required of this container. The zero
	// value (TrustLevelDefault) defers to the server's TrustPolicy, which
	// itself defaults to opt-in — so an unset TrustLevel changes nothing.
	TrustLevel TrustLevel `json:"trust_level,omitempty"`

	// TrustLabel is an operator-assigned name for the approved workload
	// identity. It is folded into the configuration digest, so one image
	// and configuration can carry two distinct measured identities.
	TrustLabel string `json:"trust_label,omitempty"`

	// MeasurementPCR is the PCR index extended with the image and
	// configuration digest at measured launch (Tier 2). Zero resolves to
	// MeasurementPCRDefault, PCR 23, the TCG application-support register,
	// which provisioning leaves at its reset value. PCR 16 carries the
	// provisioned platform measurement and is not a launch register.
	MeasurementPCR int `json:"measurement_pcr,omitempty"`

	// MeasurementBank names the PCR bank hash algorithm used for measured
	// launch: sha256, sha384 or sha512. Empty resolves to sha256. sha1 is
	// refused: the Verifier does not appraise a SHA-1 quote.
	MeasurementBank string `json:"measurement_bank,omitempty"`

	// Volumes are go-blockstore block volumes the workload claims. Only a
	// VolumeRuntime can honour them: it attaches each claim on the node and
	// hands the runtime it wraps a copy with the volumes resolved into bind
	// Mounts (which is what ContainerConfigDigest measures). Any other
	// runtime refuses a spec that still carries volumes, through Validate,
	// rather than launch the workload without its storage.
	Volumes []VolumeClaim `json:"volumes,omitempty"`

	// ConfigRefs are the parameters and secrets the instance receives,
	// by reference: ContainerConfigDigest measures the references, and a
	// value is read only after the launch is measured, by ConfigResolver
	// (see ResolveContainerConfig). A spec that carries them is launched
	// only by a ConfigResolvingRuntime or after ResolveContainerConfig;
	// Validate refuses it anywhere else, so nothing starts without them.
	ConfigRefs []ContainerConfigRef `json:"config_refs,omitempty"`

	// ConfigResolver resolves ConfigRefs for this launch. It is never
	// serialized or measured.
	ConfigResolver ConfigResolver `json:"-"`
}

// ContainerMount defines a mount between host and container.
type ContainerMount struct {
	Source   string `json:"source"`   // host path
	Target   string `json:"target"`   // container path
	ReadOnly bool   `json:"readonly"` // :ro or :rw

	// Type names the OCI mount kind: MountTypeBind, MountTypeVolume or
	// MountTypeTmpfs. The zero value keeps the historical short form
	// (-v source:target[:ro]), whose kind the runtime infers from the
	// source, so existing specs are unaffected. Naming the kind explicitly
	// makes it part of the measured configuration: a bind mount of the host
	// filesystem cannot then be substituted for a tmpfs — or the reverse —
	// without changing ContainerConfigDigest.
	Type string `json:"type,omitempty"`

	// TmpfsSizeBytes bounds a MountTypeTmpfs mount's size in bytes
	// (rendered as "tmpfs-size=<bytes>" in the docker/podman --mount CSV
	// form). Zero leaves the mount unbounded, up to the container's whole
	// memory cgroup — see ContainerSpec.MemoryBytes and
	// ValidateTmpfsBudget. Meaningless, and rejected by Validate, on any
	// mount kind other than tmpfs.
	TmpfsSizeBytes int64 `json:"tmpfs_size_bytes,omitempty"`
}

// Mount kinds accepted by ContainerMount.Type. They are the docker/podman
// --mount types; the empty string keeps the untyped short form.
const (
	// MountTypeBind mounts a host path into the container.
	MountTypeBind = "bind"

	// MountTypeVolume mounts a runtime-managed named volume.
	MountTypeVolume = "volume"

	// MountTypeTmpfs mounts a kernel tmpfs, which has no host source.
	MountTypeTmpfs = "tmpfs"
)

// supportedMountTypes is the set of kinds ContainerMount.Type accepts. An
// unrecognized kind is rejected at validation rather than passed through to
// the runtime, where it would fail with a runtime-specific message long after
// the configuration was measured.
var supportedMountTypes = map[string]struct{}{
	MountTypeBind:   {},
	MountTypeVolume: {},
	MountTypeTmpfs:  {},
}

// Configuration reference sources: where a ContainerConfigRef's value lives.
const (
	// ConfigSourceParameter is a path in the tenant's parameter store.
	ConfigSourceParameter = "parameter"
	// ConfigSourceSecret is a path in the tenant's secret store, released
	// through go-xkms key release.
	ConfigSourceSecret = "secret"
)

// ErrConfigUnresolved is matched by a launch refused because a spec still
// carries configuration references no resolver has turned into values.
var ErrConfigUnresolved = errors.New("container configuration references not resolved")

// ContainerConfigRef is one reference to a configuration value the launch
// resolves for the instance: a parameter or a secret, delivered as the
// environment variable Env or as a file in the read-only directory mounted
// at MountPath. Exactly one of Env and MountPath is set. The reference, not
// its value, is part of the measured configuration (ContainerConfigDigest):
// a value is read only after the launch is measured, and never enters the
// measurement or the measurement log.
type ContainerConfigRef struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	// Version pins a secret's version; zero is the current one.
	Version   int64  `json:"version,omitempty"`
	Env       string `json:"env,omitempty"`
	MountPath string `json:"mount_path,omitempty"`
}

// ResolvedConfig is what a ConfigResolver delivers for a spec's references:
// the environment variables they name, and the read-only mounts holding
// the files they name.
type ResolvedConfig struct {
	Env    map[string]string
	Mounts []ContainerMount
}

// ConfigResolver resolves a spec's ConfigRefs into values for one instance.
// It is called once per launch, after the launch is measured and before the
// container starts; an error fails the launch and nothing is started.
type ConfigResolver interface {
	ResolveConfig(ctx context.Context, refs []ContainerConfigRef) (*ResolvedConfig, error)
}

// ConfigResolvingRuntime is a runtime that resolves a spec's ConfigRefs
// itself, after it measures the launch (TPMAttestingRuntime). A caller
// hands such a runtime the spec with its references; any other runtime
// refuses them (ContainerSpec.Validate), so the caller resolves them first
// with ResolveContainerConfig.
type ConfigResolvingRuntime interface {
	ResolvesConfigAfterMeasure() bool
}

// ResolvesConfig reports whether rt, or the runtime it wraps
// (RuntimeUnwrapper), resolves a spec's ConfigRefs itself.
func ResolvesConfig(rt any) bool {
	r, ok := rt.(ConfigResolvingRuntime)
	if !ok {
		var u RuntimeUnwrapper
		if u, ok = rt.(RuntimeUnwrapper); ok {
			r, ok = RuntimeAs[ConfigResolvingRuntime](u.Unwrap())
		}
	}
	return ok && r.ResolvesConfigAfterMeasure()
}

// ResolveContainerConfig answers the spec a runtime launches: spec itself
// when it carries no ConfigRefs, otherwise a copy holding the values
// spec.ConfigResolver delivered, merged into its environment and mounts,
// with the references and the resolver cleared. spec is left unchanged, so
// the configuration that was measured stays the one with references. A
// resolver error, a missing resolver, or a value for a variable the spec
// already sets refuses the launch.
func ResolveContainerConfig(ctx context.Context, spec *ContainerSpec) (*ContainerSpec, error) {
	if spec == nil || len(spec.ConfigRefs) == 0 {
		return spec, nil
	}
	if err := validateConfigRefs(spec); err != nil {
		return nil, err
	}
	resolved, err := spec.ConfigResolver.ResolveConfig(ctx, append([]ContainerConfigRef(nil), spec.ConfigRefs...))
	if err != nil {
		return nil, fmt.Errorf("resolve the configuration of %s: %w", spec.Name, err)
	}
	if resolved == nil {
		return nil, fmt.Errorf("%w: the resolver of %s delivered nothing", ErrConfigUnresolved, spec.Name)
	}
	out := *spec
	out.ConfigRefs = nil
	out.ConfigResolver = nil
	out.Env = make(map[string]string, len(spec.Env)+len(resolved.Env))
	for k, v := range spec.Env {
		out.Env[k] = v
	}
	for _, ref := range spec.ConfigRefs {
		if ref.Env == "" {
			continue
		}
		v, ok := resolved.Env[ref.Env]
		if !ok {
			return nil, fmt.Errorf("%w: no value delivered for environment variable %q (%s %s)", ErrConfigUnresolved, ref.Env, ref.Source, ref.Path)
		}
		out.Env[ref.Env] = v
	}
	for name := range resolved.Env {
		if !configRefsNameEnv(spec.ConfigRefs, name) {
			return nil, &InputValidationError{Field: "config_refs", Message: "the resolver delivered environment variable " + name + ", which no reference names"}
		}
	}
	if out.Mounts, err = resolvedConfigMounts(spec, resolved.Mounts); err != nil {
		return nil, err
	}
	return &out, nil
}

// resolvedConfigMounts answers spec's mounts followed by the delivered ones:
// exactly one read-only bind mount at each mount path a reference names, and
// no other.
func resolvedConfigMounts(spec *ContainerSpec, delivered []ContainerMount) ([]ContainerMount, error) {
	pending := make(map[string]bool, len(spec.ConfigRefs))
	for _, ref := range spec.ConfigRefs {
		if ref.MountPath != "" {
			pending[ref.MountPath] = true
		}
	}
	for i := range delivered {
		m := &delivered[i]
		if !pending[m.Target] {
			return nil, &InputValidationError{Field: "config_refs", Message: "the resolver delivered a mount at " + strconv.Quote(m.Target) + ", which no reference names or which it already delivered"}
		}
		if m.Type != MountTypeBind || !m.ReadOnly {
			return nil, &InputValidationError{Field: "config_refs", Message: "the resolver delivered a mount at " + strconv.Quote(m.Target) + " that is not a read-only " + MountTypeBind + " mount"}
		}
		if err := m.Validate(); err != nil {
			return nil, err
		}
		delete(pending, m.Target)
	}
	for _, ref := range spec.ConfigRefs {
		if pending[ref.MountPath] {
			return nil, fmt.Errorf("%w: no mount delivered at %q (%s %s)", ErrConfigUnresolved, ref.MountPath, ref.Source, ref.Path)
		}
	}
	return append(append([]ContainerMount(nil), spec.Mounts...), delivered...), nil
}

// configRefsNameEnv reports whether one of refs is delivered as name.
func configRefsNameEnv(refs []ContainerConfigRef, name string) bool {
	for _, ref := range refs {
		if ref.Env == name {
			return true
		}
	}
	return false
}

// validateConfigRefs checks spec's references (validateConfigRefShapes) and
// that a spec with references names its resolver.
func validateConfigRefs(spec *ContainerSpec) error {
	if len(spec.ConfigRefs) > 0 && nilConfigResolver(spec.ConfigResolver) {
		return fmt.Errorf("%w: %d reference(s) and no resolver", ErrConfigUnresolved, len(spec.ConfigRefs))
	}
	return validateConfigRefShapes(spec)
}

// nilConfigResolver reports whether r is nil or holds a nil value. The zero
// value of a type that needs no state is a resolver.
func nilConfigResolver(r ConfigResolver) bool {
	if r == nil {
		return true
	}
	switch v := reflect.ValueOf(r); v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

// validateConfigRefShapes checks spec's references: each names a known source
// and a path, and exactly one of an environment variable no other entry
// sets or a clean absolute mount path nothing else is mounted at.
func validateConfigRefShapes(spec *ContainerSpec) error {
	if len(spec.ConfigRefs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(spec.ConfigRefs))
	mounted := make(map[string]bool, len(spec.Mounts)+len(spec.ConfigRefs))
	for _, m := range spec.Mounts {
		mounted[path.Clean(m.Target)] = true
	}
	for i, ref := range spec.ConfigRefs {
		field := "config_refs[" + intToStr(i) + "]"
		switch ref.Source {
		case ConfigSourceParameter, ConfigSourceSecret:
		default:
			return &InputValidationError{Field: field + ".source", Message: "must be " + ConfigSourceParameter + " or " + ConfigSourceSecret}
		}
		if ref.Path == "" {
			return &InputValidationError{Field: field + ".path", Message: "cannot be empty"}
		}
		if ref.Version < 0 {
			return &InputValidationError{Field: field + ".version", Message: "cannot be negative"}
		}
		if (ref.Env == "") == (ref.MountPath == "") {
			return &InputValidationError{Field: field, Message: "exactly one of env and mount_path must be set"}
		}
		if ref.Env == "" {
			if err := validateConfigMountPath(field+".mount_path", ref.MountPath, mounted); err != nil {
				return err
			}
			mounted[ref.MountPath] = true
			continue
		}
		if _, set := spec.Env[ref.Env]; set || seen[ref.Env] {
			return &InputValidationError{Field: field + ".env", Message: "variable " + ref.Env + " is set twice"}
		}
		if err := validateContainerEnv(map[string]string{ref.Env: ""}); err != nil {
			return err
		}
		seen[ref.Env] = true
	}
	return nil
}

// validateConfigMountPath checks a reference's mount path: a clean absolute
// path other than /, that a --mount value can carry, and that is not in
// mounted.
func validateConfigMountPath(field, target string, mounted map[string]bool) error {
	if !path.IsAbs(target) || path.Clean(target) != target || target == "/" {
		return &InputValidationError{Field: field, Message: "must be a clean absolute path other than /"}
	}
	if strings.ContainsAny(target, mountSpecReserved) {
		return &InputValidationError{Field: field, Message: mountSpecReservedMessage}
	}
	if mounted[target] {
		return &InputValidationError{Field: field, Message: "is mounted twice"}
	}
	return nil
}

// Validate checks that the ContainerSpec has all required fields. A spec
// that still carries ConfigRefs is refused (ErrConfigUnresolved): only a
// ConfigResolvingRuntime launches one, after measuring it, and every other
// runtime must be handed the resolved spec (ResolveContainerConfig).
func (s *ContainerSpec) Validate() error {
	if len(s.ConfigRefs) > 0 {
		return fmt.Errorf("%w: %d reference(s) on a runtime that does not resolve them", ErrConfigUnresolved, len(s.ConfigRefs))
	}
	return s.validateLaunch()
}

// validateMeasured is what the measured launch checks: the spec as
// Validate checks it, with its ConfigRefs, which it resolves after the
// measurement, allowed when they are valid.
func (s *ContainerSpec) validateMeasured() error {
	if err := validateConfigRefs(s); err != nil {
		return err
	}
	return s.validateLaunch()
}

// validateLaunch checks every field but ConfigRefs.
func (s *ContainerSpec) validateLaunch() error {
	if s.Image == "" {
		return &InputValidationError{Field: "image", Message: "cannot be empty"}
	}
	if s.MilliCPU < 0 {
		return &InputValidationError{Field: "milli_cpu", Message: "must not be negative"}
	}
	if s.MemoryBytes < 0 {
		return &InputValidationError{Field: "memory_bytes", Message: "cannot be negative"}
	}
	if s.PidsLimit < 0 {
		return &InputValidationError{Field: "pids_limit", Message: "cannot be negative"}
	}
	if len(s.Volumes) > 0 {
		return fmt.Errorf("%w: %d volume claim(s) not attached: the spec needs a VolumeRuntime", ErrVolumeUnsupported, len(s.Volumes))
	}
	if err := s.validatePrivilegeClass(); err != nil {
		return err
	}
	if err := validateUlimits(s.Ulimits); err != nil {
		return err
	}
	// The environment reaches the runtime through a line-oriented --env-file,
	// so an entry that cannot be represented there is rejected here — before
	// any file is written and before the launch is measured.
	if err := validateContainerEnv(s.Env); err != nil {
		return err
	}
	for i, m := range s.Mounts {
		if err := m.Validate(); err != nil {
			return &InputValidationError{
				Field:   "mounts[" + intToStr(i) + "]",
				Message: err.Error(),
			}
		}
	}
	// A tmpfs mount is memory, not disk, so a spec may be individually valid
	// in every field and still describe a container that cannot run: see
	// ValidateMemoryBudget. It is checked HERE rather than by the caller that
	// sized the tmpfs, because Validate is what every launch path already
	// calls (ExecContainerRuntime.Run and RunInteractive both do), and a check
	// a caller could forget is a check the fleet does not have.
	if err := ValidateMemoryBudget(s); err != nil {
		return err
	}
	return s.validateTrust()
}

// mountSpecReserved holds the characters that end or quote a field of the
// CSV value MountSpec renders. A path that carries one would add mount
// options of its own, another source among them.
const (
	mountSpecReserved        = ",\"\r\n"
	mountSpecReservedMessage = "cannot contain a comma, a double quote or a line break"
)

// Validate checks that the ContainerMount has all required fields.
func (m *ContainerMount) Validate() error {
	if m.Type != "" {
		if _, ok := supportedMountTypes[m.Type]; !ok {
			return &InputValidationError{
				Field:   "type",
				Message: "must be one of: " + MountTypeBind + ", " + MountTypeVolume + ", " + MountTypeTmpfs,
			}
		}
	}
	if m.TmpfsSizeBytes < 0 {
		return &InputValidationError{Field: "tmpfs_size_bytes", Message: "cannot be negative"}
	}
	if m.TmpfsSizeBytes > 0 && m.Type != MountTypeTmpfs {
		return &InputValidationError{
			Field:   "tmpfs_size_bytes",
			Message: "may only be set on a " + MountTypeTmpfs + " mount",
		}
	}
	// A tmpfs is materialized by the kernel and has no host source. Requiring
	// one would be unsatisfiable; accepting one and dropping it would let a
	// measured field vanish from the launched container.
	if m.Type == MountTypeTmpfs {
		if m.Source != "" {
			return &InputValidationError{
				Field:   "source",
				Message: "must be empty for a " + MountTypeTmpfs + " mount",
			}
		}
	} else if m.Source == "" {
		return &InputValidationError{Field: "source", Message: "cannot be empty"}
	}
	if m.Target == "" {
		return &InputValidationError{Field: "target", Message: "cannot be empty"}
	}
	return m.validateMountSpec()
}

// validateMountSpec refuses a typed mount whose paths MountSpec cannot carry.
// An untyped mount is rendered by Format, which has no fields.
func (m *ContainerMount) validateMountSpec() error {
	if m.Type == "" {
		return nil
	}
	if strings.ContainsAny(m.Source, mountSpecReserved) {
		return &InputValidationError{Field: "source", Message: mountSpecReservedMessage}
	}
	if strings.ContainsAny(m.Target, mountSpecReserved) {
		return &InputValidationError{Field: "target", Message: mountSpecReservedMessage}
	}
	return nil
}

// Format returns the mount as a docker-compatible short-form volume string.
// Format: source:target[:ro]. It carries no mount kind; a mount that names
// one is rendered by MountSpec instead. Use RunArgs to obtain the flags for
// either shape.
func (m *ContainerMount) Format() string {
	s := m.Source + ":" + m.Target
	if m.ReadOnly {
		s += ":ro"
	}
	return s
}

// MountSpec renders the mount in docker/podman --mount CSV form, which is the
// only form that can express the mount kind.
func (m *ContainerMount) MountSpec() string {
	fields := make([]string, 0, 5)
	fields = append(fields, "type="+m.Type)
	if m.Source != "" {
		fields = append(fields, "source="+m.Source)
	}
	fields = append(fields, "destination="+m.Target)
	if m.ReadOnly {
		fields = append(fields, "readonly")
	}
	if m.TmpfsSizeBytes > 0 {
		fields = append(fields, "tmpfs-size="+strconv.FormatInt(m.TmpfsSizeBytes, 10))
	}
	return strings.Join(fields, ",")
}

// RunArgs returns the command-line flags that materialize the mount. An
// untyped mount keeps the short -v form, so a spec written before Type existed
// produces a byte-identical command line; a typed mount uses --mount, because
// -v cannot express the kind that was measured.
func (m *ContainerMount) RunArgs() []string {
	if m.Type == "" {
		return []string{"-v", m.Format()}
	}
	return []string{"--mount", m.MountSpec()}
}

// intToStr converts an integer to a string without importing strconv.
func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		pos--
		buf[pos] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}
