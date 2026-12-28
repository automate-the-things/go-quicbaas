package processunit

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// Launch is an admitted process unit: what the supervisor starts. Its
// capabilities, seccomp profile, uid, gid, paths and network are exactly
// the policy's; the template never widens them.
type Launch struct {
	Binary               Binary
	Command              []string
	Args                 []string
	Env                  map[string]string
	WorkingDir           string
	Capabilities         []string
	SeccompProfile       *specs.LinuxSeccomp
	SeccompProfileDigest string
	RunAsUser            int64
	RunAsGroup           int64
	Limits               Resources
	Paths                []Path
	Network              Network
	HoldsProcesses       bool
	NoNewPrivileges      bool
	PolicyDigest         string
}

// Admit validates a process template against its verified policy and
// returns the launch, or refuses a template that asks for more than the
// policy grants.
func Admit(t *Template, p Policy) (*Launch, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}

	granted := make(map[string]bool, len(p.Capabilities))
	for _, c := range p.Capabilities {
		name, _ := normalizeCapability(c) // p.Validate checked every name
		granted[name] = true
	}
	for _, c := range t.Security.Capabilities {
		name, _ := normalizeCapability(c) // t.Validate checked every name
		if !granted[name] {
			return nil, &PolicyExceededError{
				Field:   "securityContext.capabilities",
				Asked:   name,
				Granted: strings.Join(p.normalizedCapabilities(), ","),
			}
		}
	}
	if d := t.Security.SeccompProfileDigest; d != "" {
		alg, _, _ := strings.Cut(d, ":")
		if want := p.seccompProfileDigest(alg); d != want {
			return nil, &PolicyExceededError{Field: "securityContext.seccompProfileDigest", Asked: d, Granted: want}
		}
	}
	if u := t.Security.RunAsUser; u != nil && *u != p.RunAsUser {
		return nil, &PolicyExceededError{Field: "securityContext.runAsUser", Asked: itoa(*u), Granted: itoa(p.RunAsUser)}
	}
	if g := t.Security.RunAsGroup; g != nil && *g != p.RunAsGroup {
		return nil, &PolicyExceededError{Field: "securityContext.runAsGroup", Asked: itoa(*g), Granted: itoa(p.RunAsGroup)}
	}
	if err := withinPolicy("requests", t.Requests, p.Limits); err != nil {
		return nil, err
	}
	if err := withinPolicy("limits", t.Limits, p.Limits); err != nil {
		return nil, err
	}

	limits := t.Limits
	if limits.CPUMillis == 0 {
		limits.CPUMillis = p.Limits.CPUMillis
	}
	if limits.MemoryBytes == 0 {
		limits.MemoryBytes = p.Limits.MemoryBytes
	}
	if limits.Pids == 0 {
		limits.Pids = p.Limits.Pids
	}

	return &Launch{
		Binary:               t.Binary,
		Command:              slices.Clone(t.Command),
		Args:                 slices.Clone(t.Args),
		Env:                  maps.Clone(t.Env),
		WorkingDir:           t.WorkingDir,
		Capabilities:         slices.Clone(p.Capabilities),
		SeccompProfile:       cloneSeccompProfile(p.SeccompProfile),
		SeccompProfileDigest: p.SeccompProfileDigest(),
		RunAsUser:            p.RunAsUser,
		RunAsGroup:           p.RunAsGroup,
		Limits:               limits,
		Paths:                slices.Clone(p.Paths),
		Network:              p.Network.orDefault(),
		HoldsProcesses:       p.HoldsProcesses,
		NoNewPrivileges:      true,
		PolicyDigest:         p.Digest(),
	}, nil
}

// cloneSeccompProfile copies the profile so that a launch shares nothing
// with the policy it came from.
func cloneSeccompProfile(sp *specs.LinuxSeccomp) *specs.LinuxSeccomp {
	c := *sp
	c.DefaultErrnoRet = cloneUint(sp.DefaultErrnoRet)
	c.Architectures = slices.Clone(sp.Architectures)
	c.Flags = slices.Clone(sp.Flags)
	c.Syscalls = slices.Clone(sp.Syscalls)
	for i := range c.Syscalls {
		call := &c.Syscalls[i]
		call.Names = slices.Clone(call.Names)
		call.ErrnoRet = cloneUint(call.ErrnoRet)
		call.Args = slices.Clone(call.Args)
	}
	return &c
}

func cloneUint(v *uint) *uint {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}

func withinPolicy(field string, asked, granted Resources) error {
	check := func(name string, a, g int64) error {
		if a > g {
			return &PolicyExceededError{Field: field + "." + name, Asked: itoa(a), Granted: itoa(g)}
		}
		return nil
	}
	if err := check("cpu", asked.CPUMillis, granted.CPUMillis); err != nil {
		return err
	}
	if err := check("memory", asked.MemoryBytes, granted.MemoryBytes); err != nil {
		return err
	}
	return check("pids", asked.Pids, granted.Pids)
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }
