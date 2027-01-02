package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantByIDCalls runs get, update and delete naming id. expect primes the
// service mock for a call that is allowed through.
var tenantByIDCalls = []struct {
	name   string
	expect func(svc *mockIAMService, id string)
	call   func(srv *IAMServer, ctx context.Context, id string) error
}{
	{"get", func(svc *mockIAMService, id string) {
		svc.On("GetTenant", mock.Anything, id).Return(&iam.Tenant{ID: id, Name: "Tenant"}, nil)
	}, func(srv *IAMServer, ctx context.Context, id string) error {
		_, err := srv.GetTenant(ctx, &iampb.GetTenantRequest{Id: id})
		return err
	}},
	{"update", func(svc *mockIAMService, id string) {
		svc.On("GetTenant", mock.Anything, id).Return(&iam.Tenant{ID: id, Name: "Tenant"}, nil)
		svc.On("UpdateTenant", mock.Anything, mock.AnythingOfType("*iam.Tenant")).
			Return(&iam.Tenant{ID: id, Name: "Renamed"}, nil)
	}, func(srv *IAMServer, ctx context.Context, id string) error {
		_, err := srv.UpdateTenant(ctx, &iampb.UpdateTenantRequest{Id: id, Name: "Renamed"})
		return err
	}},
	{"delete", func(svc *mockIAMService, id string) {
		svc.On("DeleteTenant", mock.Anything, id).Return(nil)
	}, func(srv *IAMServer, ctx context.Context, id string) error {
		_, err := srv.DeleteTenant(ctx, &iampb.DeleteTenantRequest{Id: id})
		return err
	}},
}

func TestIAMServer_CrossTenant_TenantByIDNamesOnlyTheCallersTenant(t *testing.T) {
	for _, c := range tenantByIDCalls {
		t.Run(c.name+"/another tenant is refused", func(t *testing.T) {
			srv, svc := newTestIAMServer(t)

			err := c.call(srv, callerContext("tenant-a"), "tenant-b")

			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "err: %v", err)
			svc.AssertNotCalled(t, "GetTenant", mock.Anything, mock.Anything)
			svc.AssertNotCalled(t, "UpdateTenant", mock.Anything, mock.Anything)
			svc.AssertNotCalled(t, "DeleteTenant", mock.Anything, mock.Anything)
		})

		t.Run(c.name+"/the caller's own tenant passes", func(t *testing.T) {
			srv, svc := newTestIAMServer(t)
			c.expect(svc, "tenant-a")

			require.NoError(t, c.call(srv, callerContext("tenant-a"), "tenant-a"))
			svc.AssertExpectations(t)
		})

		t.Run(c.name+"/a system caller names any tenant", func(t *testing.T) {
			srv, svc := newTestIAMServer(t)
			c.expect(svc, "tenant-b")

			require.NoError(t, c.call(srv, tenantctx.WithSystem(context.Background()), "tenant-b"))
			svc.AssertExpectations(t)
		})
	}
}
