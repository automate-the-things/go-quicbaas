package processunit

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	testDigest256 = "sha256:" + strings.Repeat("a", 64)
	testDigest384 = "sha384:" + strings.Repeat("b", 96)
	testDigest512 = "sha512:" + strings.Repeat("c", 128)
)

func validTemplate() *Template {
	return &Template{
		Class:          ClassProcess,
		IsolationClass: IsolationNode,
		Binary:         Binary{Path: "/usr/libexec/unit/agent", Digest: testDigest256},
		Command:        []string{"/usr/libexec/unit/agent"},
		Args:           []string{"--serve"},
		Env:            map[string]string{"MODE": "prod"},
		WorkingDir:     "/var/lib/unit",
		Requests:       Resources{CPUMillis: 100, MemoryBytes: 1 << 20, Pids: 8},
		Limits:         Resources{CPUMillis: 200, MemoryBytes: 2 << 20, Pids: 16},
	}
}

func TestParseClass(t *testing.T) {
	tests := []struct {
		in      string
		want    Class
		wantErr bool
	}{
		{"", ClassContainer, false},
		{"container", ClassContainer, false},
		{"process", ClassProcess, false},
		{"Process", "", true},
		{"vm", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, err := ParseClass(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				assert.True(t, errors.Is(err, ErrInvalidTemplate))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestTemplate_Validate(t *testing.T) {
	neg := int64(-1)
	tests := []struct {
		name   string
		mutate func(*Template)
		field  string
	}{
		{"valid", func(*Template) {}, ""},
		{"empty isolation allowed", func(t *Template) { t.IsolationClass = "" }, ""},
		{"no working dir allowed", func(t *Template) { t.WorkingDir = "" }, ""},
		{"unset limits allowed", func(t *Template) { t.Limits = Resources{} }, ""},
		{"class container", func(t *Template) { t.Class = ClassContainer }, "class"},
		{"class empty", func(t *Template) { t.Class = "" }, "class"},
		{"isolation sandbox", func(t *Template) { t.IsolationClass = "sandbox" }, "isolationClass"},
		{"image set", func(t *Template) { t.Image = "registry.example/app:1" }, "image"},
		{"binary path missing", func(t *Template) { t.Binary.Path = "" }, "binary.path"},
		{"binary path relative", func(t *Template) { t.Binary.Path = "bin/agent" }, "binary.path"},
		{"binary path unclean", func(t *Template) { t.Binary.Path = "/usr/../bin/agent" }, "binary.path"},
		{"binary path trailing slash", func(t *Template) { t.Binary.Path = "/usr/bin/" }, "binary.path"},
		{"binary digest missing", func(t *Template) { t.Binary.Digest = "" }, "binary.digest"},
		{"binary digest bad", func(t *Template) { t.Binary.Digest = "md5:abc" }, "binary.digest"},
		{"volume mounts", func(t *Template) { t.VolumeMounts = []string{"data"} }, "volumeMounts"},
		{"probes", func(t *Template) { t.HasProbes = true }, "probes"},
		{"working dir relative", func(t *Template) { t.WorkingDir = "work" }, "workingDir"},
		{"env empty name", func(t *Template) { t.Env[""] = "x" }, "env"},
		{"env malformed name", func(t *Template) { t.Env["A=B"] = "x" }, "env"},
		{"negative request", func(t *Template) { t.Requests.CPUMillis = -1 }, "requests.cpu"},
		{"negative limit", func(t *Template) { t.Limits.Pids = -1 }, "limits.pids"},
		{"limit below request", func(t *Template) { t.Limits.MemoryBytes = 1 }, "limits.memory"},
		{"bad capability", func(t *Template) { t.Security.Capabilities = []string{"ALL"} }, "securityContext.capabilities"},
		{"bad seccomp digest", func(t *Template) { t.Security.SeccompProfileDigest = "sha256:XYZ" }, "securityContext.seccompProfileDigest"},
		{"negative uid", func(t *Template) { t.Security.RunAsUser = &neg }, "securityContext.runAsUser"},
		{"negative gid", func(t *Template) { t.Security.RunAsGroup = &neg }, "securityContext.runAsGroup"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tpl := validTemplate()
			tc.mutate(tpl)
			err := tpl.Validate()
			if tc.field == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrInvalidTemplate))
			var fe *FieldError
			require.True(t, errors.As(err, &fe))
			assert.Equal(t, tc.field, fe.Field)
		})
	}
	t.Run("nil", func(t *testing.T) {
		var tpl *Template
		assert.True(t, errors.Is(tpl.Validate(), ErrInvalidTemplate))
	})
}

func TestValidateDigest(t *testing.T) {
	tests := []struct {
		in string
		ok bool
	}{
		{testDigest256, true},
		{testDigest384, true},
		{testDigest512, true},
		{"", false},
		{strings.Repeat("a", 64), false},
		{"SHA256:" + strings.Repeat("a", 64), false},
		{"sha256:" + strings.Repeat("A", 64), false},
		{"sha256:" + strings.Repeat("a", 63), false},
		{"sha256:" + strings.Repeat("a", 96), false},
		{"sha384:" + strings.Repeat("a", 64), false},
		{"sha512:" + strings.Repeat("g", 128), false},
		{"md5:" + strings.Repeat("a", 32), false},
	}
	for _, tc := range tests {
		err := ValidateDigest(tc.in)
		if tc.ok {
			assert.NoError(t, err, tc.in)
		} else {
			assert.Error(t, err, tc.in)
		}
	}
}
