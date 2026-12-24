// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package serviceplane

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"
)

// wantIsolationError checks that err is the refusal of an isolation class: a
// ManifestError on isolationClass that is an ErrInvalidManifest.
func wantIsolationError(t *testing.T, err error) {
	t.Helper()
	var me *ManifestError
	if !errors.As(err, &me) || me.Field != "isolationClass" {
		t.Fatalf("got %v, want a ManifestError on isolationClass", err)
	}
	if !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("%v is not ErrInvalidManifest", err)
	}
}

func TestResolveIsolationClass(t *testing.T) {
	for _, c := range []struct {
		in, want IsolationClass
		refused  bool
	}{
		{in: "", want: IsolationNode},
		{in: "node", want: IsolationNode},
		{in: "confidential-vm", want: IsolationConfidentialVM},
		{in: "kata-qemu-snp", want: IsolationConfidentialVM},
		{in: "kata-qemu-tdx", want: IsolationConfidentialVM},
		{in: "vm", refused: true},
		{in: "Node", refused: true},
		{in: " node", refused: true},
		{in: "kata-qemu", refused: true},
	} {
		t.Run(string(c.in), func(t *testing.T) {
			got, err := ResolveIsolationClass(c.in)
			if got != c.want {
				t.Errorf("ResolveIsolationClass(%q) = %q, want %q", c.in, got, c.want)
			}
			if c.refused {
				wantIsolationError(t, err)
			} else if err != nil {
				t.Errorf("ResolveIsolationClass(%q) refused: %v", c.in, err)
			}
		})
	}
}

// TestManifestValidate_IsolationClass: a manifest names a class or an alias
// and keeps it as written; an unknown class is refused where a manifest is
// checked, signed and verified, and in a job.
func TestManifestValidate_IsolationClass(t *testing.T) {
	t.Run("an accepted class is kept as written", func(t *testing.T) {
		for _, c := range []IsolationClass{"", "node", "confidential-vm", "kata-qemu-snp", "kata-qemu-tdx"} {
			m := validManifest()
			m.IsolationClass = c
			if err := m.Validate(); err != nil {
				t.Errorf("class %q refused: %v", c, err)
			}
			if m.IsolationClass != c {
				t.Errorf("Validate rewrote class %q to %q", c, m.IsolationClass)
			}
		}
	})

	unknown := validManifest()
	unknown.IsolationClass = "vm"
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("Validate refuses an unknown class", func(t *testing.T) {
		wantIsolationError(t, unknown.Validate())
	})
	t.Run("Sign refuses an unknown class", func(t *testing.T) {
		_, err := Sign(unknown, "k1", key)
		wantIsolationError(t, err)
	})
	t.Run("Verify refuses an unknown class", func(t *testing.T) {
		payload, err := json.Marshal(unknown)
		if err != nil {
			t.Fatal(err)
		}
		sig := ed25519.Sign(key, append([]byte(manifestDomain), payload...))
		_, err = Keyring{"k1": pub}.Verify(&SignedManifest{Payload: payload, KeyID: "k1", Signature: sig})
		wantIsolationError(t, err)
	})

	t.Run("the JSON carries the class only when it is set", func(t *testing.T) {
		m := validManifest()
		if got, ok := isolationClassJSON(t, m); ok {
			t.Errorf("a manifest without a class carries isolationClass %s", got)
		}
		m.IsolationClass = "kata-qemu-tdx"
		if got, _ := isolationClassJSON(t, m); got != `"kata-qemu-tdx"` {
			t.Errorf("isolationClass = %s, want \"kata-qemu-tdx\"", got)
		}
	})

	t.Run("a job refuses an unknown class", func(t *testing.T) {
		j := validJob()
		if err := j.Validate(); err != nil {
			t.Fatalf("valid job refused: %v", err)
		}
		j.IsolationClass = "vm"
		wantIsolationError(t, j.Validate())
	})
}

// isolationClassJSON answers the raw isolationClass of m's JSON, and whether
// the JSON has that key.
func isolationClassJSON(t *testing.T, m *Manifest) (string, bool) {
	t.Helper()
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	raw, ok := doc["isolationClass"]
	return string(raw), ok
}
