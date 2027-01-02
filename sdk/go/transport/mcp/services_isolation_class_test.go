//go:build mcp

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

package mcp_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
)

// TestServices_DeployIsolationClass: a manifest without a class deploys as it
// did before the field existed, an alias is refused as a failed precondition
// by a launcher that does not enforce its class and arrives as it was signed at
// one that does, and an unknown class is refused with the typed error of an
// invalid input.
func TestServices_DeployIsolationClass(t *testing.T) {
	call, rt := servicesOverMCP(t)
	deploy := func(t *testing.T, name string, class serviceplane.IsolationClass) (*servicesclient.Record, error) {
		t.Helper()
		sm := rt.SignIsolationClass(t, "acme", name, class)
		out, err := call("Deploy", &servicesclient.DeployRequest{Manifest: &servicesclient.SignedManifest{Payload: sm.Payload, KeyID: sm.KeyID, Signature: sm.Signature}})
		if err != nil {
			return nil, err
		}
		return out.(*servicesclient.Record), nil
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
	t.Run("alias the launcher does not enforce", func(t *testing.T) {
		rec, err := deploy(t, "unsealed", "kata-qemu-snp")
		if err == nil {
			t.Fatalf("a confidential-vm unit deployed on a launcher that does not enforce the class: %+v", rec)
		}
		if !strings.Contains(err.Error(), "does not enforce class") {
			t.Errorf("error %q does not name the class not enforced", err)
		}
		var qb *qberrors.QBError
		if !errors.As(err, &qb) || qb.Code != qberrors.ErrPreconditionFailed {
			t.Errorf("error %v is not a failed precondition", err)
		}
		if got := rt.Launcher.Launched(); slices.Contains(got, "acme/unsealed") {
			t.Errorf("a refused unit was launched: %v", got)
		}
	})
	t.Run("alias", func(t *testing.T) {
		rt.Launcher.Enforce(serviceplane.IsolationConfidentialVM)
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
		var qb *qberrors.QBError
		if !errors.As(err, &qb) || qb.Code != qberrors.ErrInvalidInput {
			t.Errorf("error %v is not an invalid input", err)
		}
	})
}
