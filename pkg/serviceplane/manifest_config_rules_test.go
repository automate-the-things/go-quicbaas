package serviceplane

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestManifestValidate_ConfigRules(t *testing.T) {
	type row struct {
		name   string
		mutate func(*Manifest)
		field  string
	}
	var rows []row
	for _, name := range []string{"#A", "A B", "A\tB", "A\nB", "A\x7f"} {
		rows = append(rows, row{"name " + name, func(m *Manifest) { m.Env[0].Name = name }, "env[0].name"})
	}
	for _, value := range []string{"a\nb", "a\rb", "a\x00b"} {
		rows = append(rows, row{"value " + value, func(m *Manifest) { m.Env[0].Value = strPtr(value) }, "env[0].value"})
	}
	rows = append(rows, row{"name of a reference", func(m *Manifest) { m.Env[2].Name = "A B" }, "env[2].name"})
	for _, p := range []string{"web/conf", "/web/conf/", "/web//conf", "/web/./conf", "/web/../conf", "/"} {
		rows = append(rows,
			row{"env parameter path " + p, func(m *Manifest) { m.Env[2].ValueFrom.ParameterRef.Path = p }, "env[2].valueFrom.parameterRef.path"},
			row{"volume parameter path " + p, func(m *Manifest) { m.Volumes[2].Parameters.Path = p }, "volumes[2].parameters.path"},
		)
	}
	for _, p := range []string{"/", "/etc/web/", "/etc//web", "/etc/../web", "/etc/a,b", "/etc/a\"b", "/etc/a\nb", "/etc/a\rb"} {
		rows = append(rows, row{"mount path " + p, func(m *Manifest) { m.Volumes[2].MountPath = p }, "volumes[2].mount_path"})
	}
	rows = append(rows, row{"shared mount path", func(m *Manifest) {
		m.Volumes = append(m.Volumes, Volume{Name: "more", MountPath: "/etc/web", Parameters: &ParameterRef{Path: "/web/more"}})
	}, "volumes[3].mount_path"})

	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			m := configManifest()
			tc.mutate(m)
			err := m.Validate()
			var ce *ConfigRefError
			if !errors.As(err, &ce) {
				t.Fatalf("Validate = %v, want a ConfigRefError", err)
			}
			if ce.Field != tc.field || ce.Reason == "" {
				t.Fatalf("ConfigRefError = %+v, want field %q and a reason", ce, tc.field)
			}
			if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("Validate = %v, want errors.Is ErrInvalidManifest", err)
			}
		})
	}
}

func TestManifestValidate_ConfigRulesAccept(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Manifest)
	}{
		{"unchanged", func(*Manifest) {}},
		{"name with # inside", func(m *Manifest) { m.Env[0].Name = "A#B" }},
		{"value with spaces, =, # and a tab", func(m *Manifest) { m.Env[0].Value = strPtr(" # a = b\tc ") }},
		{"parameter path with dots in a segment", func(m *Manifest) { m.Env[2].ValueFrom.ParameterRef.Path = "/web/..conf/v1.2" }},
		{"second parameters volume at its own path", func(m *Manifest) {
			m.Volumes = append(m.Volumes, Volume{Name: "more", MountPath: "/etc/web/more", Parameters: &ParameterRef{Path: "/web/more"}})
		}},
		{"sized volume at a path that is not clean", func(m *Manifest) { m.Volumes[0].MountPath = "/data/" }},
		{"secret path without a leading slash", func(m *Manifest) { m.Volumes[1].Secret.Path = "web/tls" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := configManifest()
			tc.mutate(m)
			if err := m.Validate(); err != nil {
				t.Fatalf("Validate = %v, want the manifest accepted", err)
			}
		})
	}
}

func TestManifestValidate_ConfigRuleHidesValue(t *testing.T) {
	m := configManifest()
	m.Env[0].Value = strPtr("s3cret\nline")
	err := m.Validate()
	var ce *ConfigRefError
	if !errors.As(err, &ce) || ce.Field != "env[0].value" {
		t.Fatalf("Validate = %v, want env[0].value refused", err)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("the error text holds the refused value: %q", err.Error())
	}
}

// A signer that does not validate, unlike Sign, gets no further: the
// verifier applies the same rules to a manifest with a good signature.
func TestKeyringVerify_ConfigRules(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring := Keyring{"k": pub}
	sign := func(t *testing.T, m *Manifest) *SignedManifest {
		t.Helper()
		payload, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := signingPayload(m)
		if err != nil {
			t.Fatal(err)
		}
		return &SignedManifest{Payload: payload, KeyID: "k", Signature: ed25519.Sign(key, msg)}
	}
	if _, err := ring.Verify(sign(t, configManifest())); err != nil {
		t.Fatalf("Verify of a valid manifest signed by hand: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Manifest)
		field  string
	}{
		{"name", func(m *Manifest) { m.Env[0].Name = "#A" }, "env[0].name"},
		{"parameter path", func(m *Manifest) { m.Env[2].ValueFrom.ParameterRef.Path = "/web/../conf" }, "env[2].valueFrom.parameterRef.path"},
		{"mount path", func(m *Manifest) { m.Volumes[2].MountPath = "/etc/web/" }, "volumes[2].mount_path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := configManifest()
			tc.mutate(m)
			_, err := ring.Verify(sign(t, m))
			var ce *ConfigRefError
			if !errors.As(err, &ce) || ce.Field != tc.field {
				t.Fatalf("Verify = %v, want a ConfigRefError at %s", err, tc.field)
			}
		})
	}
}
