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

package service

import (
	"errors"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	pkgerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// The attention inbox reads the barrier in go-qrdb's own shape, so the
// facade's status client is handed to it with no adapter.
var _ sdlc.AttentionBarrierReader = (*TenantBarrierStatusClient)(nil)

// TestTenantBarrierStatusClient_CarriesTheFacadeAnswer: qrdb's Initialized
// flag reaches the reader unchanged, which is what lets the inbox tell a
// tenant with no barrier of its own from one whose barrier is sealed.
func TestTenantBarrierStatusClient_CarriesTheFacadeAnswer(t *testing.T) {
	cases := []struct {
		name                string
		initialized, sealed bool
	}{
		{"no barrier of its own", false, true},
		{"initialized and sealed", true, true},
		{"initialized and unsealed", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockTenantClient{statusResp: &qrdbtransport.TenantBarrierStatusResponse{
				TenantID: "acme", Initialized: tc.initialized, Sealed: tc.sealed,
			}}
			client := NewTenantBarrierStatusClient(NewTenantBarrierService(mock))

			got, err := client.TenantBarrierStatus(tenantCtx("acme"), &qrdbtransport.TenantBarrierStatusRequest{TenantID: "acme"})
			if err != nil {
				t.Fatalf("TenantBarrierStatus: %v", err)
			}
			if mock.statusReq == nil || mock.statusReq.TenantID != "acme" {
				t.Fatalf("the facade was asked %+v, want tenant acme", mock.statusReq)
			}
			if got == nil || got.TenantID != "acme" || got.Initialized != tc.initialized || got.Sealed != tc.sealed {
				t.Fatalf("status = %+v, want acme initialized=%v sealed=%v", got, tc.initialized, tc.sealed)
			}
		})
	}
}

// TestTenantBarrierStatusClient_RefusesAnotherTenant: the facade's tenant
// read binding holds beneath the client, so a tenant caller naming another
// tenant is refused before qrdb is asked.
func TestTenantBarrierStatusClient_RefusesAnotherTenant(t *testing.T) {
	mock := &mockTenantClient{statusResp: &qrdbtransport.TenantBarrierStatusResponse{TenantID: "beta", Initialized: true, Sealed: true}}
	client := NewTenantBarrierStatusClient(NewTenantBarrierService(mock))

	_, err := client.TenantBarrierStatus(tenantCtx("acme"), &qrdbtransport.TenantBarrierStatusRequest{TenantID: "beta"})
	if !isForbidden(err) {
		t.Fatalf("cross-tenant read: want ErrForbidden, got %v", err)
	}
	if mock.statusReq != nil {
		t.Fatal("qrdb was asked despite the cross-tenant refusal")
	}
}

// TestTenantBarrierStatusClient_RefusesARequestNamingNoTenant: a nil
// request or an empty tenant id never reaches the facade.
func TestTenantBarrierStatusClient_RefusesARequestNamingNoTenant(t *testing.T) {
	for name, req := range map[string]*qrdbtransport.TenantBarrierStatusRequest{
		"nil request":     nil,
		"empty tenant id": {},
	} {
		t.Run(name, func(t *testing.T) {
			mock := &mockTenantClient{}
			client := NewTenantBarrierStatusClient(NewTenantBarrierService(mock))
			if _, err := client.TenantBarrierStatus(tenantCtx("acme"), req); !isInvalidInput(err) {
				t.Fatalf("want ErrInvalidInput, got %v", err)
			}
			if mock.statusReq != nil {
				t.Fatal("qrdb was asked for a request naming no tenant")
			}
		})
	}
}

// TestTenantBarrierStatusClient_NoFacadeIsUnavailable: an unwired client
// answers unavailable, never a guessed state.
func TestTenantBarrierStatusClient_NoFacadeIsUnavailable(t *testing.T) {
	_, err := NewTenantBarrierStatusClient(nil).TenantBarrierStatus(tenantCtx("acme"), &qrdbtransport.TenantBarrierStatusRequest{TenantID: "acme"})
	var qe *pkgerrors.QBError
	if !errors.As(err, &qe) || qe.Code != pkgerrors.ErrUnavailable {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
}

// TestTenantBarrierStatusClient_SurfacesTheReadError: a status the node
// cannot give is an error, never a guessed state.
func TestTenantBarrierStatusClient_SurfacesTheReadError(t *testing.T) {
	want := errors.New("tenant service unavailable")
	client := NewTenantBarrierStatusClient(NewTenantBarrierService(&mockTenantClient{statusErr: want}))
	if _, err := client.TenantBarrierStatus(tenantCtx("acme"), &qrdbtransport.TenantBarrierStatusRequest{TenantID: "acme"}); !errors.Is(err, want) {
		t.Fatalf("want the read error, got %v", err)
	}
}
