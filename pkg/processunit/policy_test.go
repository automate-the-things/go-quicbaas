package processunit

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testProfile is a small seccomp profile in the form of the OCI runtime
// specification.
func testProfile() *SeccompProfile {
	return &SeccompProfile{
		DefaultAction: "SCMP_ACT_ERRNO",
		Architectures: []string{"SCMP_ARCH_X86_64"},
		Syscalls: []SeccompSyscall{
			{Names: []string{"read", "write", "exit_group"}, Action: "SCMP_ACT_ALLOW"},
			{Names: []string{"personality"}, Action: "SCMP_ACT_ALLOW", Args: []SeccompArg{{Index: 0, Value: 8, Op: "SCMP_CMP_EQ"}}},
		},
	}
}

func validPolicy() Policy {
	return Policy{
		Capabilities:   []string{"NET_BIND_SERVICE", "CHOWN"},
		SeccompProfile: testProfile(),
		RunAsUser:      1000,
		RunAsGroup:     1000,
		Limits:         Resources{CPUMillis: 500, MemoryBytes: 64 << 20, Pids: 64},
		Paths:          []Path{{Path: "/var/lib/unit", Writable: true}, {Path: "/etc/unit"}},
		Network:        NetworkNode,
	}
}

// policyJSON is validPolicy's spec with one text replaced.
func policyJSON(t *testing.T, old, repl string) []byte {
	t.Helper()
	raw, err := json.Marshal(validPolicy())
	require.NoError(t, err)
	out := strings.Replace(string(raw), old, repl, 1)
	if old != "" {
		require.NotEqual(t, string(raw), out, "the spec has no %s", old)
	}
	return []byte(out)
}

func TestPolicy_Validate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Policy)
		field  string
	}{
		{"valid", func(*Policy) {}, ""},
		{"cap prefix and case normalized", func(p *Policy) { p.Capabilities = []string{"cap_chown"} }, ""},
		{"no capabilities", func(p *Policy) { p.Capabilities = nil }, ""},
		{"cap ALL", func(p *Policy) { p.Capabilities = []string{"CAP_ALL"} }, "policy.capabilities"},
		{"cap malformed", func(p *Policy) { p.Capabilities = []string{"NET-ADMIN"} }, "policy.capabilities"},
		{"cap empty", func(p *Policy) { p.Capabilities = []string{" "} }, "policy.capabilities"},
		{"cap duplicate", func(p *Policy) { p.Capabilities = []string{"CHOWN", "cap_chown"} }, "policy.capabilities"},
		{"seccomp missing", func(p *Policy) { p.SeccompProfile = nil }, "policy.seccomp_profile"},
		{"seccomp without a default action", func(p *Policy) { p.SeccompProfile.DefaultAction = "" }, "policy.seccomp_profile.defaultAction"},
		{"seccomp default action unknown", func(p *Policy) { p.SeccompProfile.DefaultAction = "ALLOW" }, "policy.seccomp_profile.defaultAction"},
		{"seccomp rule without a name", func(p *Policy) { p.SeccompProfile.Syscalls[1].Names = nil }, "policy.seccomp_profile.syscalls[1].names"},
		{"seccomp rule with an empty name", func(p *Policy) { p.SeccompProfile.Syscalls[0].Names[1] = "" }, "policy.seccomp_profile.syscalls[0].names"},
		{"seccomp rule action unknown", func(p *Policy) { p.SeccompProfile.Syscalls[0].Action = "SCMP_ACT_ANY" }, "policy.seccomp_profile.syscalls[0].action"},
		{"seccomp argument out of range", func(p *Policy) { p.SeccompProfile.Syscalls[1].Args[0].Index = 6 }, "policy.seccomp_profile.syscalls[1].args[0].index"},
		{"seccomp operator unknown", func(p *Policy) { p.SeccompProfile.Syscalls[1].Args[0].Op = "==" }, "policy.seccomp_profile.syscalls[1].args[0].op"},
		{"network unknown", func(p *Policy) { p.Network = "host" }, "policy.network"},
		{"uid negative", func(p *Policy) { p.RunAsUser = -1 }, "policy.run_as_user"},
		{"gid negative", func(p *Policy) { p.RunAsGroup = -1 }, "policy.run_as_group"},
		{"cpu zero", func(p *Policy) { p.Limits.CPUMillis = 0 }, "policy.limits.cpu_millis"},
		{"memory zero", func(p *Policy) { p.Limits.MemoryBytes = 0 }, "policy.limits.memory_bytes"},
		{"pids zero", func(p *Policy) { p.Limits.Pids = 0 }, "policy.limits.pids"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := validPolicy()
			tc.mutate(&p)
			err := p.Validate()
			if tc.field == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			var fe *FieldError
			require.True(t, errors.As(err, &fe))
			assert.Equal(t, tc.field, fe.Field)
		})
	}
}

func TestPolicy_Digest(t *testing.T) {
	base := validPolicy()
	d := base.Digest()
	assert.True(t, strings.HasPrefix(d, "sha256:"))
	require.NoError(t, ValidateDigest(d))

	t.Run("stable under capability order", func(t *testing.T) {
		p := validPolicy()
		p.Capabilities = []string{"CHOWN", "NET_BIND_SERVICE"}
		assert.Equal(t, d, p.Digest())
		p.Capabilities = []string{"cap_chown", "net_bind_service"}
		assert.Equal(t, d, p.Digest())
	})

	t.Run("stable under path order", func(t *testing.T) {
		p := validPolicy()
		p.Paths[0], p.Paths[1] = p.Paths[1], p.Paths[0]
		assert.Equal(t, d, p.Digest())
	})

	changes := map[string]func(*Policy){
		"capabilities": func(p *Policy) { p.Capabilities = []string{"CHOWN"} },
		"seccomp":      func(p *Policy) { p.SeccompProfile.Syscalls[0].Names[0] = "openat" },
		"uid":          func(p *Policy) { p.RunAsUser = 1001 },
		"gid":          func(p *Policy) { p.RunAsGroup = 1001 },
		"cpu":          func(p *Policy) { p.Limits.CPUMillis++ },
		"memory":       func(p *Policy) { p.Limits.MemoryBytes++ },
		"pids":         func(p *Policy) { p.Limits.Pids++ },
		"network":      func(p *Policy) { p.Network = NetworkNone },
		"path":         func(p *Policy) { p.Paths[1].Path = "/etc/other" },
		"path count":   func(p *Policy) { p.Paths = p.Paths[:1] },
		"writable":     func(p *Policy) { p.Paths[1].Writable = true },
		"holds":        func(p *Policy) { p.HoldsProcesses = true },
	}
	for name, mutate := range changes {
		t.Run("changes with "+name, func(t *testing.T) {
			p := validPolicy()
			mutate(&p)
			assert.NotEqual(t, d, p.Digest())
		})
	}
}

func TestPolicy_RoundTripsAsJSON(t *testing.T) {
	want := validPolicy()
	want.HoldsProcesses = true
	raw, err := json.Marshal(want)
	require.NoError(t, err)
	var got Policy
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, want, got)
	assert.Equal(t, want.Digest(), got.Digest())
}

func TestPolicy_PathsAreAbsoluteCleanAndUnique(t *testing.T) {
	tests := []struct {
		name  string
		paths []Path
		field string
	}{
		{"none", nil, ""},
		{"a directory and a file in it", []Path{{Path: "/srv"}, {Path: "/srv/data", Writable: true}}, ""},
		{"empty", []Path{{}}, "policy.paths[0].path"},
		{"relative", []Path{{Path: "/srv"}, {Path: "srv/data"}}, "policy.paths[1].path"},
		{"parent element", []Path{{Path: "/srv/../etc"}}, "policy.paths[0].path"},
		{"trailing slash", []Path{{Path: "/srv/"}}, "policy.paths[0].path"},
		{"double slash", []Path{{Path: "//srv"}}, "policy.paths[0].path"},
		{"NUL", []Path{{Path: "/srv\x00"}}, "policy.paths[0].path"},
		{"twice", []Path{{Path: "/srv"}, {Path: "/srv", Writable: true}}, "policy.paths[1].path"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := validPolicy()
			p.Paths = tc.paths
			err := p.Validate()
			if tc.field == "" {
				require.NoError(t, err)
				return
			}
			var fe *FieldError
			require.ErrorAs(t, err, &fe)
			assert.Equal(t, tc.field, fe.Field)
		})
	}

	t.Run("read-only unless the policy says writable", func(t *testing.T) {
		var p Policy
		require.NoError(t, json.Unmarshal(policyJSON(t, `{"path":"/etc/unit","writable":false}`, `{"path":"/etc/unit"}`), &p))
		assert.Equal(t, validPolicy().Paths, p.Paths)
	})
}

func TestPolicy_NetworkIsNoneByDefault(t *testing.T) {
	var absent Policy
	require.NoError(t, json.Unmarshal(policyJSON(t, `"network":"node",`, ``), &absent))
	require.NoError(t, absent.Validate())
	assert.Equal(t, NetworkNone, absent.Network)

	var named Policy
	require.NoError(t, json.Unmarshal(policyJSON(t, `"network":"node"`, `"network":"none"`), &named))
	assert.Equal(t, named.Digest(), absent.Digest(), "the default and its name are one policy")

	unset := validPolicy()
	unset.Network = ""
	require.NoError(t, unset.Validate())
	assert.Equal(t, named.Digest(), unset.Digest())
	l, err := Admit(validTemplate(), unset)
	require.NoError(t, err)
	assert.Equal(t, NetworkNone, l.Network)

	var old Policy
	require.Error(t, json.Unmarshal(policyJSON(t, `"network":"node"`, `"network":true`), &old), "the network is named, not switched on")
}

func TestPolicy_UnknownFieldRefused(t *testing.T) {
	tests := map[string][2]string{
		"of the policy":            {`"network":"node"`, `"network":"node","privileged":true`},
		"of the limits":            {`"pids":64`, `"pids":64,"gpus":1`},
		"of a path":                {`"path":"/etc/unit"`, `"path":"/etc/unit","exec":true`},
		"of the seccomp profile":   {`"defaultAction":"SCMP_ACT_ERRNO"`, `"defaultAction":"SCMP_ACT_ERRNO","includes":{}`},
		"of a seccomp rule":        {`"names":["personality"]`, `"names":["personality"],"comment":"x"`},
		"the profile's digest":     {`"network":"node"`, `"network":"node","seccomp_profile_digest":"` + testDigest256 + `"`},
		"a user that is not named": {`"run_as_user":1000,`, ``},
		"a group not named":        {`"run_as_group":1000,`, ``},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var p Policy
			err := p.UnmarshalJSON(policyJSON(t, tc[0], tc[1]))
			require.ErrorIs(t, err, ErrInvalidTemplate)
			assert.Equal(t, Policy{}, p)
		})
	}
}

func TestPolicy_SeccompProfileDigest(t *testing.T) {
	p := validPolicy()
	raw, err := json.Marshal(p.SeccompProfile)
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), p.SeccompProfileDigest())

	p.SeccompProfile.DefaultAction = "SCMP_ACT_ALLOW"
	assert.NotEqual(t, validPolicy().SeccompProfileDigest(), p.SeccompProfileDigest())
}

// jsonForm lists the JSON fields of a struct, with those of the structs in
// it, in order.
func jsonForm(typ reflect.Type) []string {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return []string{typ.Kind().String()}
	}
	var out []string
	for i := range typ.NumField() {
		f := typ.Field(i)
		for _, inner := range jsonForm(f.Type) {
			out = append(out, f.Type.Kind().String()+" "+string(f.Tag)+" "+inner)
		}
	}
	return out
}

func TestSeccompProfile_HasTheFormOfTheOCIRuntimeSpecification(t *testing.T) {
	assert.Equal(t, jsonForm(reflect.TypeFor[specs.LinuxSeccomp]()), jsonForm(reflect.TypeFor[SeccompProfile]()))

	for _, a := range []specs.LinuxSeccompAction{
		specs.ActKill, specs.ActKillProcess, specs.ActKillThread, specs.ActTrap, specs.ActErrno,
		specs.ActTrace, specs.ActAllow, specs.ActLog, specs.ActNotify,
	} {
		assert.True(t, knownSeccompAction(string(a)), a)
	}
	for _, op := range []specs.LinuxSeccompOperator{
		specs.OpNotEqual, specs.OpLessThan, specs.OpLessEqual, specs.OpEqualTo,
		specs.OpGreaterEqual, specs.OpGreaterThan, specs.OpMaskedEqual,
	} {
		assert.True(t, knownSeccompOperator(string(op)), op)
	}
}
