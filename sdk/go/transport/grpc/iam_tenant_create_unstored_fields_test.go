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

package grpc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	grpclib "google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// tenantCreateClient counts the CreateTenant calls it receives.
type tenantCreateClient struct {
	iampb.IAMServiceClient
	calls int
}

func (c *tenantCreateClient) CreateTenant(_ context.Context, in *iampb.CreateTenantRequest, _ ...grpclib.CallOption) (*iampb.Tenant, error) {
	c.calls++
	return &iampb.Tenant{Id: in.GetId(), Name: in.GetName()}, nil
}

// TestIAMHandler_CreateTenantRefusesUnstoredFields proves the gRPC handler,
// which the Unix transport shares, refuses description or metadata on a
// create: the gRPC wire cannot carry them, so it makes no call rather than
// drop them silently. A create without them makes one call (#3524).
func TestIAMHandler_CreateTenantRefusesUnstoredFields(t *testing.T) {
	cases := map[string]*iam.CreateTenantRequest{
		"description": {ID: "acme", Name: "acme", Description: "d"},
		"metadata":    {ID: "acme", Name: "acme", Metadata: map[string]string{"k": "v"}},
	}
	for field, req := range cases {
		t.Run(field, func(t *testing.T) {
			client := &tenantCreateClient{}

			_, err := (&iamHandler{}).handleCreateTenant(context.Background(), client, req)

			var refused *iam.TenantFieldNotStoredError
			require.True(t, errors.As(err, &refused), "err = %v", err)
			assert.Equal(t, []string{field}, refused.Fields)
			assert.True(t, errors.Is(err, iam.ErrTenantFieldNotStored))
			assert.Zero(t, client.calls, "no CreateTenant call may be made")
		})
	}

	t.Run("neither", func(t *testing.T) {
		client := &tenantCreateClient{}

		got, err := (&iamHandler{}).handleCreateTenant(context.Background(), client,
			&iam.CreateTenantRequest{ID: "acme", Name: "acme"})

		require.NoError(t, err)
		assert.Equal(t, 1, client.calls)
		assert.Equal(t, "acme", got.(*iam.Tenant).ID)
	})
}
