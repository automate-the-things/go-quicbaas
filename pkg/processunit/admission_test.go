package processunit

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdmit_RefusesWiderAsk(t *testing.T) {
	other := int64(0)
	tests := []struct {
		name   string
		mutate func(*Template)
		field  string
	}{
		{"capability not granted", func(t *Template) { t.Security.Capabilities = []string{"CHOWN", "SYS_ADMIN"} }, "securityContext.capabilities"},
		{"seccomp differs", func(t *Template) { t.Security.SeccompProfileDigest = testDigest512 }, "securityContext.seccompProfileDigest"},
		{"seccomp digest is another profile's", func(t *Template) {
			other := validPolicy()
			other.SeccompProfile.DefaultAction = specs.ActAllow
			t.Security.SeccompProfileDigest = other.SeccompProfileDigest()
		}, "securityContext.seccompProfileDigest"},
		{"uid differs", func(t *Template) { t.Security.RunAsUser = &other }, "securityContext.runAsUser"},
		{"gid differs", func(t *Template) { t.Security.RunAsGroup = &other }, "securityContext.runAsGroup"},
		{"cpu limit", func(t *Template) { t.Limits.CPUMillis = 501 }, "limits.cpu"},
		{"memory limit", func(t *Template) { t.Limits.MemoryBytes = 64<<20 + 1 }, "limits.memory"},
		{"pids limit", func(t *Template) { t.Limits.Pids = 65 }, "limits.pids"},
		{"cpu request", func(t *Template) { t.Limits = Resources{}; t.Requests.CPUMillis = 501 }, "requests.cpu"},
		{"memory request", func(t *Template) { t.Limits = Resources{}; t.Requests.MemoryBytes = 64<<20 + 1 }, "requests.memory"},
		{"pids request", func(t *Template) { t.Limits = Resources{}; t.Requests.Pids = 65 }, "requests.pids"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tpl := validTemplate()
			tc.mutate(tpl)
			l, err := Admit(tpl, validPolicy())
			require.Error(t, err)
			assert.Nil(t, l)
			assert.True(t, errors.Is(err, ErrPolicyExceeded))
			var pe *PolicyExceededError
			require.True(t, errors.As(err, &pe))
			assert.Equal(t, tc.field, pe.Field)
		})
	}

	t.Run("invalid template", func(t *testing.T) {
		tpl := validTemplate()
		tpl.Image = "registry.example/app:1"
		_, err := Admit(tpl, validPolicy())
		assert.True(t, errors.Is(err, ErrInvalidTemplate))
	})
	t.Run("invalid policy", func(t *testing.T) {
		p := validPolicy()
		p.SeccompProfile = nil
		_, err := Admit(validTemplate(), p)
		assert.True(t, errors.Is(err, ErrInvalidTemplate))
	})
}

func TestAdmit_LaunchCarriesPolicyExactly(t *testing.T) {
	p := validPolicy()
	p.HoldsProcesses = true
	uid, gid := p.RunAsUser, p.RunAsGroup
	tpl := validTemplate()
	tpl.Security = SecurityRequest{
		Capabilities:         []string{"cap_chown"},
		SeccompProfileDigest: p.SeccompProfileDigest(),
		RunAsUser:            &uid,
		RunAsGroup:           &gid,
	}
	tpl.Limits = Resources{CPUMillis: 200}

	l, err := Admit(tpl, p)
	require.NoError(t, err)
	assert.Equal(t, p.Capabilities, l.Capabilities)
	assert.Equal(t, p.SeccompProfile, l.SeccompProfile)
	assert.Equal(t, p.SeccompProfileDigest(), l.SeccompProfileDigest)
	assert.Equal(t, p.Paths, l.Paths)
	assert.True(t, l.HoldsProcesses)
	assert.Equal(t, p.RunAsUser, l.RunAsUser)
	assert.Equal(t, p.RunAsGroup, l.RunAsGroup)
	assert.Equal(t, p.Network, l.Network)
	assert.True(t, l.NoNewPrivileges)
	assert.Equal(t, p.Digest(), l.PolicyDigest)
	assert.Equal(t, Resources{CPUMillis: 200, MemoryBytes: p.Limits.MemoryBytes, Pids: p.Limits.Pids}, l.Limits)
	assert.Equal(t, tpl.Binary, l.Binary)
	assert.Equal(t, tpl.Command, l.Command)
	assert.Equal(t, tpl.Args, l.Args)
	assert.Equal(t, tpl.Env, l.Env)
	assert.Equal(t, tpl.WorkingDir, l.WorkingDir)

	t.Run("empty ask takes the policy", func(t *testing.T) {
		tpl := validTemplate()
		tpl.Limits = Resources{}
		p := validPolicy()
		p.Network = NetworkNone
		p.Paths = nil
		l, err := Admit(tpl, p)
		require.NoError(t, err)
		assert.Equal(t, p.Capabilities, l.Capabilities)
		assert.Equal(t, p.Limits, l.Limits)
		assert.Equal(t, NetworkNone, l.Network)
		assert.Empty(t, l.Paths)
		assert.False(t, l.HoldsProcesses)
	})

	t.Run("the profile is named by a digest of any accepted algorithm", func(t *testing.T) {
		p := validPolicy()
		raw, err := json.Marshal(p.SeccompProfile)
		require.NoError(t, err)
		for _, d := range []string{
			fmt.Sprintf("sha256:%x", sha256.Sum256(raw)),
			fmt.Sprintf("sha384:%x", sha512.Sum384(raw)),
			fmt.Sprintf("sha512:%x", sha512.Sum512(raw)),
		} {
			tpl := validTemplate()
			tpl.Security.SeccompProfileDigest = d
			l, err := Admit(tpl, p)
			require.NoError(t, err)
			assert.Equal(t, p.SeccompProfileDigest(), l.SeccompProfileDigest)
		}
	})

	t.Run("launch does not alias the policy", func(t *testing.T) {
		p := validPolicy()
		errno := uint(1)
		p.SeccompProfile.DefaultErrnoRet = &errno
		l, err := Admit(validTemplate(), p)
		require.NoError(t, err)
		digest := l.SeccompProfileDigest
		errno = 2
		p.SeccompProfile.Syscalls[0].Names[0] = "changed"
		p.SeccompProfile.Syscalls[1].Args[0].Value = 0
		p.Paths[0].Path = "/changed"
		assert.Equal(t, digest, Policy{SeccompProfile: l.SeccompProfile}.SeccompProfileDigest())
		assert.Equal(t, validPolicy().Paths, l.Paths)
	})

	t.Run("launch does not alias the template", func(t *testing.T) {
		tpl := validTemplate()
		l, err := Admit(tpl, validPolicy())
		require.NoError(t, err)
		tpl.Env["MODE"] = "changed"
		tpl.Args[0] = "changed"
		assert.Equal(t, "prod", l.Env["MODE"])
		assert.Equal(t, "--serve", l.Args[0])
	})
}
