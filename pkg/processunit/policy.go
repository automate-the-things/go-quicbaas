package processunit

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
)

// policyDigestDomain separates the process policy digest from every other
// digest the node records.
const policyDigestDomain = "quicbaas-process-policy/v1"

// Network is the network a process unit sees.
type Network string

const (
	// NetworkNone gives the unit no network. It is the default.
	NetworkNone Network = "none"
	// NetworkNode gives the unit the network of its node.
	NetworkNode Network = "node"
)

// orDefault names the default network when n is not set.
func (n Network) orDefault() Network {
	if n == "" {
		return NetworkNone
	}
	return n
}

// Path is a path of the node that a process unit sees. The unit only reads
// it unless Writable is set.
type Path struct {
	Path     string `json:"path"`
	Writable bool   `json:"writable"`
}

// SeccompProfile is a seccomp profile in the JSON form of the OCI runtime
// specification (linux.seccomp), field for field. It is declared here so
// that a program that embeds the policy engine needs no further module.
type SeccompProfile struct {
	DefaultAction    string           `json:"defaultAction"`
	DefaultErrnoRet  *uint            `json:"defaultErrnoRet,omitempty"`
	Architectures    []string         `json:"architectures,omitempty"`
	Flags            []string         `json:"flags,omitempty"`
	ListenerPath     string           `json:"listenerPath,omitempty"`
	ListenerMetadata string           `json:"listenerMetadata,omitempty"`
	Syscalls         []SeccompSyscall `json:"syscalls,omitempty"`
}

// SeccompSyscall is a rule of a seccomp profile.
type SeccompSyscall struct {
	Names    []string     `json:"names"`
	Action   string       `json:"action"`
	ErrnoRet *uint        `json:"errnoRet,omitempty"`
	Args     []SeccompArg `json:"args,omitempty"`
}

// SeccompArg is a condition of a rule on one argument of the system call.
type SeccompArg struct {
	Index    uint   `json:"index"`
	Value    uint64 `json:"value"`
	ValueTwo uint64 `json:"valueTwo,omitempty"`
	Op       string `json:"op"`
}

// Policy is the policy of a process unit: the only source of its
// capabilities, seccomp profile, uid and gid, paths and network, and the
// ceiling of its resources.
type Policy struct {
	Capabilities []string
	// SeccompProfile is the profile itself, in the form of the OCI runtime
	// specification.
	SeccompProfile *SeccompProfile
	RunAsUser      int64
	RunAsGroup     int64
	Limits         Resources
	// Paths are the only paths of the node the unit sees.
	Paths []Path
	// Network is NetworkNone when it is not set.
	Network Network
	// HoldsProcesses says the unit may hand the node agent processes to hold.
	HoldsProcesses bool
}

// policyResources is Resources with the policy's snake_case JSON names.
type policyResources struct {
	CPUMillis   int64 `json:"cpu_millis"`
	MemoryBytes int64 `json:"memory_bytes"`
	Pids        int64 `json:"pids"`
}

// policyWire is the document's form. The ids are pointers so that a policy
// that names none is refused instead of read as id 0.
type policyWire struct {
	Capabilities   []string        `json:"capabilities"`
	SeccompProfile *SeccompProfile `json:"seccomp_profile"`
	RunAsUser      *int64          `json:"run_as_user"`
	RunAsGroup     *int64          `json:"run_as_group"`
	Limits         policyResources `json:"limits"`
	Paths          []Path          `json:"paths"`
	Network        Network         `json:"network"`
	HoldsProcesses bool            `json:"holds_processes"`
}

func (p Policy) wire() policyWire {
	return policyWire{
		Capabilities:   p.Capabilities,
		SeccompProfile: p.SeccompProfile,
		RunAsUser:      &p.RunAsUser,
		RunAsGroup:     &p.RunAsGroup,
		Limits:         policyResources(p.Limits),
		Paths:          p.Paths,
		Network:        p.Network.orDefault(),
		HoldsProcesses: p.HoldsProcesses,
	}
}

// MarshalJSON writes the policy with snake_case field names; the seccomp
// profile keeps the names of the OCI runtime specification.
func (p Policy) MarshalJSON() ([]byte, error) {
	return json.Marshal(p.wire())
}

// UnmarshalJSON reads the form MarshalJSON writes. It refuses unknown
// fields and a policy that does not name its uid and gid.
func (p *Policy) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var w policyWire
	if err := dec.Decode(&w); err != nil {
		return fieldErr("policy", "decode: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fieldErr("policy", "trailing data after the policy")
	}
	if w.RunAsUser == nil {
		return fieldErr("policy.run_as_user", "is required")
	}
	if w.RunAsGroup == nil {
		return fieldErr("policy.run_as_group", "is required")
	}
	*p = Policy{
		Capabilities:   w.Capabilities,
		SeccompProfile: w.SeccompProfile,
		RunAsUser:      *w.RunAsUser,
		RunAsGroup:     *w.RunAsGroup,
		Limits:         Resources(w.Limits),
		Paths:          w.Paths,
		Network:        w.Network.orDefault(),
		HoldsProcesses: w.HoldsProcesses,
	}
	return nil
}

// Validate checks the policy's own rules.
func (p Policy) Validate() error {
	seen := make(map[string]bool, len(p.Capabilities))
	for _, c := range p.Capabilities {
		name, err := normalizeCapability(c)
		if err != nil {
			return fieldErr("policy.capabilities", "%v", err)
		}
		if seen[name] {
			return fieldErr("policy.capabilities", "duplicate capability %s", name)
		}
		seen[name] = true
	}
	if err := validateSeccompProfile(p.SeccompProfile); err != nil {
		return err
	}
	if p.RunAsUser < 0 {
		return fieldErr("policy.run_as_user", "must not be negative")
	}
	if p.RunAsGroup < 0 {
		return fieldErr("policy.run_as_group", "must not be negative")
	}
	if p.Limits.CPUMillis <= 0 {
		return fieldErr("policy.limits.cpu_millis", "must be above zero")
	}
	if p.Limits.MemoryBytes <= 0 {
		return fieldErr("policy.limits.memory_bytes", "must be above zero")
	}
	if p.Limits.Pids <= 0 {
		return fieldErr("policy.limits.pids", "must be above zero")
	}
	if err := validatePaths(p.Paths); err != nil {
		return err
	}
	switch p.Network.orDefault() {
	case NetworkNone, NetworkNode:
		return nil
	default:
		return fieldErr("policy.network", "must be %q or %q, got %q", NetworkNone, NetworkNode, p.Network)
	}
}

func validatePaths(paths []Path) error {
	seen := make(map[string]bool, len(paths))
	for i, p := range paths {
		field := fmt.Sprintf("policy.paths[%d].path", i)
		if err := validateAbsPath(field, p.Path, true); err != nil {
			return err
		}
		if seen[p.Path] {
			return fieldErr(field, "duplicate path %q", p.Path)
		}
		seen[p.Path] = true
	}
	return nil
}

// maxSeccompArg is the index of the last argument of a system call.
const maxSeccompArg = 5

func validateSeccompProfile(sp *SeccompProfile) error {
	const field = "policy.seccomp_profile"
	if sp == nil {
		return fieldErr(field, "is required")
	}
	if !knownSeccompAction(sp.DefaultAction) {
		return fieldErr(field+".defaultAction", "unknown action %q", sp.DefaultAction)
	}
	for i, call := range sp.Syscalls {
		rule := fmt.Sprintf("%s.syscalls[%d]", field, i)
		if len(call.Names) == 0 || slices.Contains(call.Names, "") {
			return fieldErr(rule+".names", "must name every system call")
		}
		if !knownSeccompAction(call.Action) {
			return fieldErr(rule+".action", "unknown action %q", call.Action)
		}
		for j, arg := range call.Args {
			if arg.Index > maxSeccompArg {
				return fieldErr(fmt.Sprintf("%s.args[%d].index", rule, j), "must be at most %d, got %d", maxSeccompArg, arg.Index)
			}
			if !knownSeccompOperator(arg.Op) {
				return fieldErr(fmt.Sprintf("%s.args[%d].op", rule, j), "unknown operator %q", arg.Op)
			}
		}
	}
	return nil
}

func knownSeccompAction(a string) bool {
	switch a {
	case "SCMP_ACT_KILL", "SCMP_ACT_KILL_PROCESS", "SCMP_ACT_KILL_THREAD", "SCMP_ACT_TRAP", "SCMP_ACT_ERRNO",
		"SCMP_ACT_TRACE", "SCMP_ACT_ALLOW", "SCMP_ACT_LOG", "SCMP_ACT_NOTIFY":
		return true
	}
	return false
}

func knownSeccompOperator(op string) bool {
	switch op {
	case "SCMP_CMP_NE", "SCMP_CMP_LT", "SCMP_CMP_LE", "SCMP_CMP_EQ",
		"SCMP_CMP_GE", "SCMP_CMP_GT", "SCMP_CMP_MASKED_EQ":
		return true
	}
	return false
}

// SeccompProfileDigest is the sha256 digest of the policy's profile, over
// its JSON in the field order of the OCI runtime specification without
// white space. A template may name the profile by it.
func (p Policy) SeccompProfileDigest() string {
	return p.seccompProfileDigest("sha256")
}

// seccompProfileDigest digests the profile with an algorithm ValidateDigest
// accepts; any other name is read as sha256.
func (p Policy) seccompProfileDigest(alg string) string {
	data, err := json.Marshal(p.SeccompProfile)
	if err != nil {
		// A struct of strings and integers always marshals.
		panic(fmt.Sprintf("processunit: marshal seccomp profile: %v", err))
	}
	switch alg {
	case "sha384":
		return fmt.Sprintf("sha384:%x", sha512.Sum384(data))
	case "sha512":
		return fmt.Sprintf("sha512:%x", sha512.Sum512(data))
	default:
		return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	}
}

// normalizedCapabilities returns the policy's capabilities normalized and
// sorted; a malformed name is kept as written so the digest still covers it.
func (p Policy) normalizedCapabilities() []string {
	caps := make([]string, 0, len(p.Capabilities))
	for _, c := range p.Capabilities {
		if name, err := normalizeCapability(c); err == nil {
			caps = append(caps, name)
		} else {
			caps = append(caps, c)
		}
	}
	sort.Strings(caps)
	return caps
}

// Digest is the policy hash of the launch measurement: sha256 over the
// domain string, NUL and the canonical JSON with capabilities and paths
// sorted.
func (p Policy) Digest() string {
	w := p.wire()
	w.Capabilities = p.normalizedCapabilities()
	w.Paths = append([]Path{}, p.Paths...)
	slices.SortFunc(w.Paths, func(a, b Path) int { return strings.Compare(a.Path, b.Path) })
	data, err := json.Marshal(w)
	if err != nil {
		// A struct of strings, integers and bools always marshals.
		panic(fmt.Sprintf("processunit: marshal policy: %v", err))
	}
	h := sha256.New()
	h.Write([]byte(policyDigestDomain))
	h.Write([]byte{0})
	h.Write(data)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}
