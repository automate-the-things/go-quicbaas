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

package embedded

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// TestHandleIAMTenantCreate_RefusesUnstoredFields proves the embedded handler
// refuses a create that sets description or metadata and stores no tenant,
// while a create without them stores it (#3524).
func TestHandleIAMTenantCreate_RefusesUnstoredFields(t *testing.T) {
	cases := map[string]*iamsdk.CreateTenantRequest{
		"description": {ID: "acme", Name: "acme", Description: "d"},
		"metadata":    {ID: "acme", Name: "acme", Metadata: map[string]string{"k": "v"}},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := tenantctx.WithSystem(context.Background())
			mgr := iam.NewDefaultTenantManager(iam.NewMemoryStorage())
			svc := &mockQuicBaaSForTenants{tenants: mgr}

			_, err := handleIAMTenantCreate(ctx, svc, req)

			var refused *iam.TenantFieldNotStoredError
			if !errors.As(err, &refused) || len(refused.Fields) != 1 || refused.Fields[0] != name {
				t.Fatalf("err = %v, want TenantFieldNotStoredError{%s}", err, name)
			}
			if _, err := mgr.GetTenant(ctx, "acme"); !iam.IsTenantNotFound(err) {
				t.Fatalf("GetTenant after a refused create: err = %v, want tenant not found", err)
			}

			if _, err := handleIAMTenantCreate(ctx, svc, &iamsdk.CreateTenantRequest{ID: "acme", Name: "acme"}); err != nil {
				t.Fatalf("handleIAMTenantCreate: %v", err)
			}
			if _, err := mgr.GetTenant(ctx, "acme"); err != nil {
				t.Fatalf("GetTenant after a create: %v", err)
			}
		})
	}
}
