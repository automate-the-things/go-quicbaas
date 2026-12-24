// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package grpc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestServices_DeployIsolationClass: a manifest without a class deploys as it
// did before the field existed, an alias arrives as it was signed, and an
// unknown class is refused with the typed error of an invalid input.
func TestServices_DeployIsolationClass(t *testing.T) {
	conn, rt := startServicesServer(t)
	deploy := func(t *testing.T, name string, class serviceplane.IsolationClass) (*servicesclient.Record, error) {
		t.Helper()
		sm := rt.SignIsolationClass(t, "acme", name, class)
		return callServices(t, conn, "Deploy", &servicesclient.DeployRequest{Manifest: &servicesclient.SignedManifest{Payload: sm.Payload, KeyID: sm.KeyID, Signature: sm.Signature}})
	}

	t.Run("default", func(t *testing.T) {
		rec, err := deploy(t, "plain", "")
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(rec.Manifest, &doc); err != nil {
			t.Fatalf("manifest %s: %v", rec.Manifest, err)
		}
		if string(doc["name"]) != `"plain"` {
			t.Fatalf("manifest %s is not the one deployed", rec.Manifest)
		}
		if class, ok := doc["isolationClass"]; ok {
			t.Fatalf("a manifest without a class came back with isolationClass %s", class)
		}
	})
	t.Run("alias", func(t *testing.T) {
		rec, err := deploy(t, "sealed", "kata-qemu-snp")
		if err != nil {
			t.Fatal(err)
		}
		var m serviceplane.Manifest
		if err := json.Unmarshal(rec.Manifest, &m); err != nil {
			t.Fatalf("manifest %s: %v", rec.Manifest, err)
		}
		if m.IsolationClass != "kata-qemu-snp" {
			t.Fatalf("isolation class = %q, want kata-qemu-snp as signed", m.IsolationClass)
		}
		if class, err := serviceplane.ResolveIsolationClass(m.IsolationClass); err != nil || class != serviceplane.IsolationConfidentialVM {
			t.Fatalf("resolved class = %q, %v, want %q", class, err, serviceplane.IsolationConfidentialVM)
		}
	})
	t.Run("unknown", func(t *testing.T) {
		rec, err := deploy(t, "odd", "vm")
		if err == nil {
			t.Fatalf("an unknown isolation class deployed: %+v", rec)
		}
		if !strings.Contains(err.Error(), "isolationClass") {
			t.Errorf("error %q does not name isolationClass", err)
		}
		if !sdkerrors.IsInvalidInput(typedError(err)) {
			t.Errorf("error %v is not an invalid input", err)
		}
	})
}
