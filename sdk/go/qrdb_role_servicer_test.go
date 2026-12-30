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

package quicbaas

import (
	"context"
	"errors"
	"testing"

	qrdbrole "github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// countingRoleServicer serves GetRole and counts the calls; every other
// method falls through to the nil embedded interface.
type countingRoleServicer struct {
	qrdbrole.RoleServicer
	gets int
}

func (s *countingRoleServicer) GetRole(_ context.Context, id string) (*qrdbrole.Role, error) {
	s.gets++
	return &qrdbrole.Role{ID: id, Name: "auditor", TenantID: "tenant-a"}, nil
}

func TestQRDBServicerAliases(t *testing.T) {
	var r qrdbrole.RoleServicer = &countingRoleServicer{}
	var a QRDBRoleServicer = r
	var back qrdbrole.RoleServicer = a
	if back != r {
		t.Fatal("QRDBRoleServicer does not round-trip to qrdb role.RoleServicer")
	}
}

func TestQRDBEmbeddedRoleServicerRoundTrip(t *testing.T) {
	stub := &countingRoleServicer{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: newMemKV(), Admin: stubAdminService{}, Role: stub})
	qc, err := c.qrdbClient()
	if err != nil {
		t.Fatalf("qrdbClient: %v", err)
	}
	got, err := qc.Roles().GetRole(context.Background(), "role-1")
	if err != nil {
		t.Fatalf("GetRole: %v", err)
	}
	if got.ID != "role-1" {
		t.Fatalf("GetRole ID = %q, want %q", got.ID, "role-1")
	}
	if stub.gets != 1 {
		t.Fatalf("role servicer GetRole calls = %d, want 1", stub.gets)
	}
}

func TestQRDBEmbeddedRoleServicerUnsetIsNotImplemented(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: newMemKV(), Admin: stubAdminService{}})
	qc, err := c.qrdbClient()
	if err != nil {
		t.Fatalf("qrdbClient: %v", err)
	}
	_, err = qc.Roles().GetRole(context.Background(), "role-1")
	var ni *qrdbtransport.NotImplementedError
	if !errors.As(err, &ni) {
		t.Fatalf("GetRole without a role servicer: err = %v, want *NotImplementedError", err)
	}
}
