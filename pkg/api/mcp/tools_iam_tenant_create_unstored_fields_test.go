//go:build mcp

package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// newTenantCreateCountingService counts the tenant creates that reach the
// service.
func newTenantCreateCountingService() (*mockIAMService, *int) {
	creates := 0
	return &mockIAMService{
		createTenantFunc: func(_ context.Context, req *service.CreateTenantRequest) (*service.CreateTenantResponse, error) {
			creates++
			return &service.CreateTenantResponse{Tenant: &iam.Tenant{ID: req.ID, Name: req.Name}}, nil
		},
	}, &creates
}

// TestExecuteIAMTenantCreate_RefusesUnstoredFields proves the tenant create
// tool refuses description, metadata or status as invalid input naming the
// field, and never calls the service (#3524).
func TestExecuteIAMTenantCreate_RefusesUnstoredFields(t *testing.T) {
	cases := map[string]interface{}{
		"description": "d",
		"metadata":    map[string]interface{}{"k": "v"},
		"status":      "suspended",
	}
	for field, value := range cases {
		t.Run(field, func(t *testing.T) {
			svc, creates := newTenantCreateCountingService()

			_, err := newIAMTestRegistry(svc).executeIAMTenantCreate(context.Background(), map[string]interface{}{
				"id":   "acme",
				"name": "Acme",
				field:  value,
			})

			require.True(t, errors.Is(err, iam.ErrTenantFieldNotStored), "err = %v", err)
			assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err))
			assert.Contains(t, err.Error(), field)
			assert.Zero(t, *creates)
		})
	}
}

// TestExecuteIAMTenantCreate_EmptyMetadataIsNotRefused proves an empty
// metadata object is absent, so the create still reaches the service.
func TestExecuteIAMTenantCreate_EmptyMetadataIsNotRefused(t *testing.T) {
	svc, creates := newTenantCreateCountingService()

	_, err := newIAMTestRegistry(svc).executeIAMTenantCreate(context.Background(), map[string]interface{}{
		"id":       "acme",
		"name":     "Acme",
		"metadata": map[string]interface{}{},
	})

	require.NoError(t, err)
	assert.Equal(t, 1, *creates)
}
