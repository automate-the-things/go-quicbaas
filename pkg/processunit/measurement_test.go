package processunit

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func admittedLaunch(t *testing.T) *Launch {
	t.Helper()
	l, err := Admit(validTemplate(), validPolicy())
	require.NoError(t, err)
	return l
}

func TestConfigDigest_Deterministic(t *testing.T) {
	l := admittedLaunch(t)
	env := map[string]string{}
	for i := 0; i < 32; i++ {
		env[fmt.Sprintf("VAR_%02d", i)] = fmt.Sprintf("v%d", i)
	}
	l.Env = env
	first := ConfigDigest(l)
	require.NoError(t, ValidateDigest(first))
	for i := 0; i < 20; i++ {
		copyEnv := make(map[string]string, len(env))
		for k, v := range env {
			copyEnv[k] = v
		}
		l.Env = copyEnv
		assert.Equal(t, first, ConfigDigest(l))
	}

	t.Run("policy fields not in config", func(t *testing.T) {
		l2 := *l
		l2.Capabilities = []string{"SYS_ADMIN"}
		l2.RunAsUser = 0
		l2.Network = NetworkNone
		l2.PolicyDigest = testDigest256
		assert.Equal(t, first, ConfigDigest(&l2))
	})

	t.Run("field boundaries are bound", func(t *testing.T) {
		a := *l
		a.Command, a.Args = []string{"x", "y"}, nil
		b := *l
		b.Command, b.Args = []string{"x"}, []string{"y"}
		assert.NotEqual(t, ConfigDigest(&a), ConfigDigest(&b))
	})
}

func TestLaunchMeasurement_BindsEachDigest(t *testing.T) {
	l := admittedLaunch(t)
	rec := LaunchMeasurement(l)
	want := []byte("quicbaas-process-launch/v1\x00" + l.Binary.Digest + "\x00" + ConfigDigest(l) + "\x00" + l.PolicyDigest)
	assert.Equal(t, want, rec)
	assert.False(t, bytes.HasPrefix(rec, []byte("quicbaas-container-launch/")))

	changes := map[string]func(*Launch){
		"binary digest": func(l *Launch) { l.Binary.Digest = testDigest512 },
		"binary path":   func(l *Launch) { l.Binary.Path = "/usr/libexec/unit/other" },
		"command":       func(l *Launch) { l.Command = []string{"/usr/libexec/unit/other"} },
		"args":          func(l *Launch) { l.Args = []string{"--other"} },
		"env value":     func(l *Launch) { l.Env = map[string]string{"MODE": "dev"} },
		"env name":      func(l *Launch) { l.Env = map[string]string{"MODE2": "prod"} },
		"working dir":   func(l *Launch) { l.WorkingDir = "/var/lib/other" },
		"cpu":           func(l *Launch) { l.Limits.CPUMillis++ },
		"memory":        func(l *Launch) { l.Limits.MemoryBytes++ },
		"pids":          func(l *Launch) { l.Limits.Pids++ },
		"policy digest": func(l *Launch) { l.PolicyDigest = testDigest256 },
	}
	for name, mutate := range changes {
		t.Run(name, func(t *testing.T) {
			l2 := admittedLaunch(t)
			mutate(l2)
			assert.NotEqual(t, rec, LaunchMeasurement(l2))
		})
	}
}
