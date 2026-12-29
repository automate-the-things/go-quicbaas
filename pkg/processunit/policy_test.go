package processunit

import (
	"context"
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

type fakeVerifier struct {
	err   error
	calls int
}

func (f *fakeVerifier) VerifyPolicySignature(_ context.Context, _ *SignedPolicy) error {
	f.calls++
	return f.err
}

func signed(t *testing.T, payload []byte) *SignedPolicy {
	t.Helper()
	return &SignedPolicy{
		Payload:            payload,
		Signature:          []byte("sig"),
		SignerChainPEM:     [][]byte{[]byte("leaf")},
		SignatureAlgorithm: "ECDSA-SHA256",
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

func TestVerifyPolicy(t *testing.T) {
	ctx := context.Background()
	payload, err := json.Marshal(validPolicy())
	require.NoError(t, err)
	assert.Contains(t, string(payload), `"seccomp_profile_digest"`)
	assert.Contains(t, string(payload), `"memory_bytes"`)

	t.Run("verified policy returned", func(t *testing.T) {
		v := &fakeVerifier{}
		p, err := VerifyPolicy(ctx, v, signed(t, payload))
		require.NoError(t, err)
		assert.Equal(t, 1, v.calls)
		assert.Equal(t, validPolicy(), p)
	})

	t.Run("verifier refusal", func(t *testing.T) {
		cause := errors.New("untrusted signer")
		v := &fakeVerifier{err: cause}
		got, err := VerifyPolicy(ctx, v, signed(t, payload))
		require.ErrorIs(t, err, ErrPolicyUnverified)
		assert.ErrorIs(t, err, cause, "the verifier's error stays in the chain")
		assert.Equal(t, Policy{}, got)
	})

	t.Run("nil verifier", func(t *testing.T) {
		_, err := VerifyPolicy(ctx, nil, signed(t, payload))
		assert.True(t, errors.Is(err, ErrPolicyUnverified))
	})

	t.Run("nil signed policy", func(t *testing.T) {
		_, err := VerifyPolicy(ctx, &fakeVerifier{}, nil)
		assert.True(t, errors.Is(err, ErrPolicyUnverified))
	})

	t.Run("empty signature", func(t *testing.T) {
		v := &fakeVerifier{}
		sp := signed(t, payload)
		sp.Signature = nil
		_, err := VerifyPolicy(ctx, v, sp)
		assert.True(t, errors.Is(err, ErrPolicyUnverified))
		assert.Equal(t, 0, v.calls)
	})

	t.Run("empty chain", func(t *testing.T) {
		v := &fakeVerifier{}
		sp := signed(t, payload)
		sp.SignerChainPEM = nil
		_, err := VerifyPolicy(ctx, v, sp)
		assert.True(t, errors.Is(err, ErrPolicyUnverified))
		assert.Equal(t, 0, v.calls)
	})

	t.Run("unknown field", func(t *testing.T) {
		bad := strings.Replace(string(payload), `"network":true`, `"network":true,"privileged":true`, 1)
		require.NotEqual(t, string(payload), bad)
		_, err := VerifyPolicy(ctx, &fakeVerifier{}, signed(t, []byte(bad)))
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrInvalidTemplate))
	})

	t.Run("unknown nested field", func(t *testing.T) {
		bad := strings.Replace(string(payload), `"pids":64`, `"pids":64,"gpus":1`, 1)
		require.NotEqual(t, string(payload), bad)
		_, err := VerifyPolicy(ctx, &fakeVerifier{}, signed(t, []byte(bad)))
		require.Error(t, err)
	})

	t.Run("invalid policy", func(t *testing.T) {
		p := validPolicy()
		p.Capabilities = []string{"ALL"}
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		_, err = VerifyPolicy(ctx, &fakeVerifier{}, signed(t, raw))
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrInvalidTemplate))
	})
}
