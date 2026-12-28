package processunit

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validPolicy() Policy {
	return Policy{
		Capabilities:         []string{"NET_BIND_SERVICE", "CHOWN"},
		SeccompProfileDigest: testDigest384,
		RunAsUser:            1000,
		RunAsGroup:           1000,
		Limits:               Resources{CPUMillis: 500, MemoryBytes: 64 << 20, Pids: 64},
		Network:              true,
	}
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
		{"seccomp missing", func(p *Policy) { p.SeccompProfileDigest = "" }, "policy.seccomp_profile_digest"},
		{"seccomp invalid", func(p *Policy) { p.SeccompProfileDigest = "sha256:00" }, "policy.seccomp_profile_digest"},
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

	changes := map[string]func(*Policy){
		"capabilities": func(p *Policy) { p.Capabilities = []string{"CHOWN"} },
		"seccomp":      func(p *Policy) { p.SeccompProfileDigest = testDigest256 },
		"uid":          func(p *Policy) { p.RunAsUser = 1001 },
		"gid":          func(p *Policy) { p.RunAsGroup = 1001 },
		"cpu":          func(p *Policy) { p.Limits.CPUMillis++ },
		"memory":       func(p *Policy) { p.Limits.MemoryBytes++ },
		"pids":         func(p *Policy) { p.Limits.Pids++ },
		"network":      func(p *Policy) { p.Network = false },
	}
	for name, mutate := range changes {
		t.Run("changes with "+name, func(t *testing.T) {
			p := validPolicy()
			mutate(&p)
			assert.NotEqual(t, d, p.Digest())
		})
	}
}

func TestPolicy_UnknownFieldRefused(t *testing.T) {
	payload, err := json.Marshal(validPolicy())
	require.NoError(t, err)

	var p Policy
	require.NoError(t, json.Unmarshal(payload, &p))
	assert.Equal(t, validPolicy(), p)

	for name, repl := range map[string][2]string{
		"unknown field":        {`"network":true`, `"network":true,"privileged":true`},
		"unknown nested field": {`"pids":64`, `"pids":64,"gpus":1`},
	} {
		t.Run(name, func(t *testing.T) {
			bad := strings.Replace(string(payload), repl[0], repl[1], 1)
			require.NotEqual(t, string(payload), bad)
			var got Policy
			require.ErrorIs(t, json.Unmarshal([]byte(bad), &got), ErrInvalidTemplate)
			assert.Equal(t, Policy{}, got)
		})
	}
}
