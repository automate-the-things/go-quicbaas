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

package server

import (
	"context"
	stderrors "errors"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

type fleetNodeJoinFacade struct{ svc service.FleetNodeJoinService }

func (f fleetNodeJoinFacade) FleetNodeJoin() service.FleetNodeJoinService { return f.svc }

// Binding makes the facade's join service answer a declared node's join with
// an identity from the server's CA, read when the join is answered; with no
// CA the join is refused and the credential is left unused.
func TestBindFleetNodeJoin(t *testing.T) {
	t.Parallel()
	if err := bindFleetNodeJoin(struct{}{}, nil, nil, ""); err != nil {
		t.Fatalf("bind on a facade without fleet node join = %v, want nil", err)
	}

	var ca xkmssdk.TrustedCA
	svc := service.NewFleetNodeJoinService()
	if err := bindFleetNodeJoin(fleetNodeJoinFacade{svc}, orchestration.NewMemoryTaskKV(), func() xkmssdk.TrustedCA { return ca }, "example.org"); err != nil {
		t.Fatalf("bindFleetNodeJoin: %v", err)
	}
	declared, err := svc.DeclareFleetNode(tenantctx.WithTenant(context.Background(), "acme"), "", &service.DeclareFleetNodeRequest{Name: "edge-1"})
	if err != nil {
		t.Fatalf("DeclareFleetNode: %v", err)
	}

	if _, err := svc.JoinFleetNode(context.Background(), declared.JoinToken); !stderrors.Is(err, service.ErrFleetNodeCertIssuerNilCA) {
		t.Fatalf("join with no CA = %v, want the CA's absence", err)
	}

	ca = xkmsca.New(t, "QuicBaaS #3550 Bind Root CA")
	result, err := svc.JoinFleetNode(context.Background(), declared.JoinToken)
	if err != nil {
		t.Fatalf("join once the CA is up: %v", err)
	}
	if result.TenantID != "acme" || result.CertificatePEM == "" || result.PrivateKeyPEM == "" || result.CAPEM == "" {
		t.Fatalf("join result = %+v, want an acme identity", result)
	}
}

// A store that cannot guard its writes is refused at bind.
func TestBindFleetNodeJoin_RefusesUnguardedStore(t *testing.T) {
	t.Parallel()
	err := bindFleetNodeJoin(fleetNodeJoinFacade{service.NewFleetNodeJoinService()}, nil, func() xkmssdk.TrustedCA { return nil }, "")
	if !stderrors.Is(err, service.ErrFleetNodeJoinStoreUnguarded) {
		t.Fatalf("bind with no store = %v, want ErrFleetNodeJoinStoreUnguarded", err)
	}
}
