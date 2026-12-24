// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

// TestServicesCLI_DeployCarriesIsolationClass: the CLI sends a manifest as it
// was signed, whatever isolation class it names. An unknown class is the
// verifier's to refuse: the CLI has no check of its own.
func TestServicesCLI_DeployCarriesIsolationClass(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	// sent deploys a manifest naming class with the CLI and verifies what
	// the client received.
	sent := func(t *testing.T, class serviceplane.IsolationClass) (*serviceplane.Manifest, error) {
		t.Helper()
		fake := &fakeServicesClient{}
		withFakeServices(t, fake)
		sm := rt.SignIsolationClass(t, "acme", "web", class)
		file, err := json.Marshal(sm)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runServicesCLI(t, "deploy", "--manifest", writeSignedManifest(t, string(file))); err != nil {
			t.Fatal(err)
		}
		if fake.signed == nil || !bytes.Equal(fake.signed.Payload, sm.Payload) {
			t.Fatalf("sent %+v, want the payload as signed, %s", fake.signed, sm.Payload)
		}
		return rt.Verifier.Verify(&serviceplane.SignedManifest{
			Payload: fake.signed.Payload, KeyID: fake.signed.KeyID, Signature: fake.signed.Signature,
		})
	}

	for _, class := range []serviceplane.IsolationClass{"", "confidential-vm", "kata-qemu-tdx"} {
		t.Run("class "+string(class), func(t *testing.T) {
			m, err := sent(t, class)
			if err != nil {
				t.Fatalf("the sent manifest does not verify: %v", err)
			}
			if m.IsolationClass != class {
				t.Fatalf("sent isolation class %q, want %q", m.IsolationClass, class)
			}
		})
	}
	t.Run("an unknown class", func(t *testing.T) {
		_, err := sent(t, "vm")
		var me *serviceplane.ManifestError
		if !errors.As(err, &me) || me.Field != "isolationClass" {
			t.Fatalf("Verify of what was sent = %v, want a ManifestError on isolationClass", err)
		}
	})
}
