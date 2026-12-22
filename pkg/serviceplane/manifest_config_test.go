package serviceplane

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }

// configManifest is validManifest with every kind of config reference.
func configManifest() *Manifest {
	m := validManifest()
	m.Env = []EnvVar{
		{Name: "LOG_LEVEL", Value: strPtr("info")},
		{Name: "EMPTY", Value: strPtr("")},
		{Name: "DB_URL", ValueFrom: &ValueSource{ParameterRef: &ParameterRef{Path: "/web/db-url", RollOnChange: true}}},
		{Name: "DB_PASSWORD", ValueFrom: &ValueSource{SecretRef: &SecretRef{Path: "/web/db-password", Version: 3}}},
	}
	m.Volumes = append(m.Volumes,
		Volume{Name: "tls", MountPath: "/etc/tls", Secret: &SecretRef{Path: "/web/tls", RollOnChange: true}},
		Volume{Name: "conf", MountPath: "/etc/web", Parameters: &ParameterRef{Path: "/web/conf"}},
	)
	return m
}

func TestManifestValidate_ConfigRefs(t *testing.T) {
	if err := configManifest().Validate(); err != nil {
		t.Fatalf("a manifest with every kind of reference: %v", err)
	}
	param := func(p string) *ValueSource { return &ValueSource{ParameterRef: &ParameterRef{Path: p}} }
	cases := []struct {
		name   string
		mutate func(*Manifest)
		field  string
	}{
		{"value and valueFrom", func(m *Manifest) { m.Env[0].ValueFrom = param("/x") }, "env[0]"},
		{"neither value nor valueFrom", func(m *Manifest) { m.Env[0].Value = nil }, "env[0]"},
		{"parameterRef and secretRef", func(m *Manifest) { m.Env[2].ValueFrom.SecretRef = &SecretRef{Path: "/s"} }, "env[2].valueFrom"},
		{"neither parameterRef nor secretRef", func(m *Manifest) { m.Env[2].ValueFrom = &ValueSource{} }, "env[2].valueFrom"},
		{"repeated name", func(m *Manifest) { m.Env[3].Name = "DB_URL" }, "env[3].name"},
		{"empty name", func(m *Manifest) { m.Env[1].Name = "" }, "env[1].name"},
		{"name with =", func(m *Manifest) { m.Env[1].Name = "A=B" }, "env[1].name"},
		{"name with NUL", func(m *Manifest) { m.Env[1].Name = "A\x00" }, "env[1].name"},
		{"empty parameter path", func(m *Manifest) { m.Env[2].ValueFrom.ParameterRef.Path = "" }, "env[2].valueFrom.parameterRef.path"},
		{"blank secret path", func(m *Manifest) { m.Env[3].ValueFrom.SecretRef.Path = "  " }, "env[3].valueFrom.secretRef.path"},
		{"padded path", func(m *Manifest) { m.Env[3].ValueFrom.SecretRef.Path = " /web/db-password" }, "env[3].valueFrom.secretRef.path"},
		{"control character in path", func(m *Manifest) { m.Env[3].ValueFrom.SecretRef.Path = "/web/\ndb" }, "env[3].valueFrom.secretRef.path"},
		{"negative secret version", func(m *Manifest) { m.Env[3].ValueFrom.SecretRef.Version = -1 }, "env[3].valueFrom.secretRef.version"},
		{"secret and parameters volume", func(m *Manifest) { m.Volumes[1].Parameters = &ParameterRef{Path: "/p"} }, "volumes[1]"},
		{"secret volume with a size", func(m *Manifest) { m.Volumes[1].SizeBytes = 1 << 20 }, "volumes[1].size_bytes"},
		{"parameters volume with a size", func(m *Manifest) { m.Volumes[2].SizeBytes = 1 << 20 }, "volumes[2].size_bytes"},
		{"empty secret volume path", func(m *Manifest) { m.Volumes[1].Secret.Path = "" }, "volumes[1].secret.path"},
		{"empty parameters volume path", func(m *Manifest) { m.Volumes[2].Parameters.Path = "" }, "volumes[2].parameters.path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := configManifest()
			tc.mutate(m)
			err := m.Validate()
			var ce *ConfigRefError
			if !errors.As(err, &ce) {
				t.Fatalf("Validate = %v, want a ConfigRefError", err)
			}
			if ce.Field != tc.field {
				t.Fatalf("ConfigRefError field = %q (%v), want %q", ce.Field, err, tc.field)
			}
			if want := "config reference " + tc.field + ": " + ce.Reason; ce.Reason == "" || !strings.Contains(err.Error(), want) {
				t.Fatalf("error text = %q, want it to name %q", err.Error(), want)
			}
			if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("Validate = %v, want errors.Is ErrInvalidManifest", err)
			}
		})
	}

	// The manifest rules beside the references still refuse first: a volume
	// with no source, a reference volume whose name is not a DNS label, and
	// a tenant with a slash in a manifest that carries references.
	for _, tc := range []struct {
		name   string
		mutate func(*Manifest)
		field  string
	}{
		{"sourceless volume", func(m *Manifest) { m.Volumes[0].SizeBytes = 0 }, "volumes.size_bytes"},
		{"reference volume name", func(m *Manifest) { m.Volumes[1].Name = "TLS_Files" }, "volumes.name"},
		{"tenant with a slash", func(m *Manifest) { m.Tenant = "acme/other" }, "tenant"},
	} {
		m := configManifest()
		tc.mutate(m)
		var me *ManifestError
		if err := m.Validate(); !errors.As(err, &me) || me.Field != tc.field {
			t.Fatalf("%s: Validate = %v, want %s refused", tc.name, err, tc.field)
		}
	}
}

func TestManifest_ConfigRefsSignedRoundTrip(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring := Keyring{"k": pub}

	t.Run("references survive sign and verify", func(t *testing.T) {
		want := configManifest()
		sm, err := Sign(want, "k", key)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		got, err := ring.Verify(sm)
		if err != nil {
			t.Fatalf("Verify: %v", err)
		}
		if !reflect.DeepEqual(got.Env, want.Env) || !reflect.DeepEqual(got.Volumes, want.Volumes) {
			t.Fatalf("verified env %+v volumes %+v, want %+v %+v", got.Env, got.Volumes, want.Env, want.Volumes)
		}
		for _, name := range []string{`"valueFrom"`, `"parameterRef"`, `"secretRef"`, `"rollOnChange"`, `"secret"`, `"parameters"`} {
			if !bytes.Contains(sm.Payload, []byte(name)) {
				t.Fatalf("signed payload lacks %s: %s", name, sm.Payload)
			}
		}
	})

	t.Run("a reference is covered by the signature", func(t *testing.T) {
		sm, err := Sign(configManifest(), "k", key)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		tampered := bytes.Replace(sm.Payload, []byte(`"/web/db-password"`), []byte(`"/other/db-password"`), 1)
		if bytes.Equal(tampered, sm.Payload) {
			t.Fatal("the secret path is not in the payload")
		}
		sm.Payload = tampered
		if _, err := ring.Verify(sm); !errors.Is(err, ErrSignature) {
			t.Fatalf("Verify of a re-pointed secret = %v, want ErrSignature", err)
		}
	})

	t.Run("absent references leave the payload unchanged", func(t *testing.T) {
		sm, err := Sign(validManifest(), "k", key)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		var doc struct {
			Env     json.RawMessage              `json:"env"`
			Volumes []map[string]json.RawMessage `json:"volumes"`
		}
		if err := json.Unmarshal(sm.Payload, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Env != nil {
			t.Fatalf("payload carries env %s", doc.Env)
		}
		var keys []string
		for k := range doc.Volumes[0] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if !reflect.DeepEqual(keys, []string{"mount_path", "name", "size_bytes"}) {
			t.Fatalf("volume keys = %v, want the pre-unit-config keys", keys)
		}
	})

	t.Run("a signed payload with an invalid reference is refused", func(t *testing.T) {
		m := configManifest()
		m.Env[2].ValueFrom.SecretRef = &SecretRef{Path: "/web/other"}
		payload, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		sig := ed25519.Sign(key, append([]byte(manifestDomain), payload...))
		_, err = ring.Verify(&SignedManifest{Payload: payload, KeyID: "k", Signature: sig})
		var ce *ConfigRefError
		if !errors.As(err, &ce) || ce.Field != "env[2].valueFrom" {
			t.Fatalf("Verify = %v, want a ConfigRefError on env[2].valueFrom", err)
		}
	})

	t.Run("Sign refuses an invalid reference", func(t *testing.T) {
		m := configManifest()
		m.Volumes[1].Secret.Path = ""
		var ce *ConfigRefError
		if _, err := Sign(m, "k", key); !errors.As(err, &ce) || ce.Field != "volumes[1].secret.path" {
			t.Fatalf("Sign = %v, want a ConfigRefError on volumes[1].secret.path", err)
		}
	})
}
