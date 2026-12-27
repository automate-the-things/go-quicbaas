// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package quic

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// isolationClassHandler stands in for the deploy route: it verifies the
// posted manifest with the runtime's keyring, answers a record that carries
// the manifest as verified, and answers a refused one with status 400 and the
// verifier's error text.
func isolationClassHandler(t *testing.T, rt *serviceplanetest.Runtime) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := func(status int, body map[string]any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			if err := json.NewEncoder(w).Encode(body); err != nil {
				t.Errorf("encode the answer: %v", err)
			}
		}
		var req servicesclient.DeployRequest
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/services" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Manifest == nil {
			t.Errorf("%s %s is not a deploy", r.Method, r.URL.Path)
			answer(http.StatusNotFound, map[string]any{"error": "not a deploy"})
			return
		}
		verified, err := rt.Verifier.Verify(&serviceplane.SignedManifest{Payload: req.Manifest.Payload, KeyID: req.Manifest.KeyID, Signature: req.Manifest.Signature})
		if err != nil {
			answer(http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		answer(http.StatusCreated, map[string]any{
			"tenant": verified.Tenant, "name": verified.Name, "state": "running", "revision": 1,
			"key_id": req.Manifest.KeyID, "manifest": verified,
		})
	})
}

// TestServices_DeployIsolationClass: a manifest without a class deploys as it
// did before the field existed, an alias arrives as it was signed, and an
// unknown class is refused with the typed error of an invalid input.
func TestServices_DeployIsolationClass(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	addr, shutdown := startTestHTTP3Server(t, isolationClassHandler(t, rt))
	t.Cleanup(shutdown)
	tr, err := New(testTransportConfig(t, addr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	client := servicesclient.NewClient(tr)
	deploy := func(t *testing.T, name string, class serviceplane.IsolationClass) (*servicesclient.Record, error) {
		t.Helper()
		sm := rt.SignIsolationClass(t, "acme", name, class)
		return client.Deploy(context.Background(), &servicesclient.SignedManifest{Payload: sm.Payload, KeyID: sm.KeyID, Signature: sm.Signature})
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
		if !sdkerrors.IsInvalidInput(err) {
			t.Errorf("error %v is not an invalid input", err)
		}
	})
}
