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

package apimodule

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// linkingFederationServer is the host FederationService; it counts the calls
// that reach it.
type linkingFederationServer struct {
	iampb.UnimplementedFederationServiceServer
	calls atomic.Int32
}

func (s *linkingFederationServer) CreateProvider(context.Context, *iampb.CreateProviderRequest) (*iampb.ExternalProvider, error) {
	s.calls.Add(1)
	return &iampb.ExternalProvider{Id: "p1"}, nil
}

func (s *linkingFederationServer) UpdateProvider(context.Context, *iampb.UpdateProviderRequest) (*iampb.ExternalProvider, error) {
	s.calls.Add(1)
	return &iampb.ExternalProvider{Id: "p1"}, nil
}

func (s *linkingFederationServer) UnlinkAccount(context.Context, *iampb.UnlinkAccountRequest) (*iampb.UnlinkAccountResponse, error) {
	s.calls.Add(1)
	return &iampb.UnlinkAccountResponse{Success: true}, nil
}

// fieldAuthorizer grants only the permissions in allow and records each one
// it is asked for.
type fieldAuthorizer struct {
	mu    sync.Mutex
	allow map[string]bool
	asked []string
}

func (a *fieldAuthorizer) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	perm := resource + ":" + action
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, perm)
	if a.allow[perm] {
		return nil
	}
	return errors.New("denied")
}

func linkingModule(t *testing.T, authz qrdbsdk.Authorizer, withOption bool) (iampb.FederationServiceClient, *linkingFederationServer) {
	t.Helper()
	srv := &linkingFederationServer{}
	opts := []Option{
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{Federation: srv}, nil
		}),
	}
	if withOption {
		opts = append(opts, WithRequestFieldAuthorizer(func() qrdbsdk.Authorizer { return authz }))
	}
	m, err := NewModule(func() service.QuicBaaS { return &mocks.MockQuicBaaS{} }, testLogger(t), opts...)
	require.NoError(t, err)
	conn := startAuthenticatedModule(t, m, "tenant-a")
	return iampb.NewFederationServiceClient(conn), srv
}

func TestUnifiedFederation_AllowLinkingRequiresFederationLinkingManage(t *testing.T) {
	create := func(linking bool) func(context.Context, iampb.FederationServiceClient) error {
		return func(ctx context.Context, c iampb.FederationServiceClient) error {
			_, err := c.CreateProvider(ctx, &iampb.CreateProviderRequest{
				TenantId: "tenant-a", Name: "p", ClientId: "c", AllowLinking: linking,
			})
			return err
		}
	}
	update := func(linking bool) func(context.Context, iampb.FederationServiceClient) error {
		return func(ctx context.Context, c iampb.FederationServiceClient) error {
			_, err := c.UpdateProvider(ctx, &iampb.UpdateProviderRequest{
				TenantId: "tenant-a", ProviderId: "p1", Name: "p", ClientId: "c", AllowLinking: linking,
			})
			return err
		}
	}
	tests := []struct {
		name      string
		call      func(context.Context, iampb.FederationServiceClient) error
		allow     map[string]bool
		wantCode  codes.Code
		wantCalls int32
		wantAsked []string
	}{
		{"create linking denied", create(true), nil, codes.PermissionDenied, 0, []string{"federation_linking:manage"}},
		{"update linking denied", update(true), nil, codes.PermissionDenied, 0, []string{"federation_linking:manage"}},
		{"create linking without roles:assign denied", create(true), map[string]bool{"federation_linking:manage": true}, codes.PermissionDenied, 0, []string{"federation_linking:manage", "roles:assign"}},
		{"create linking allowed", create(true), map[string]bool{"federation_linking:manage": true, "roles:assign": true}, codes.OK, 1, []string{"federation_linking:manage", "roles:assign"}},
		{"update linking without roles:assign denied", update(true), map[string]bool{"federation_linking:manage": true}, codes.PermissionDenied, 0, []string{"federation_linking:manage", "roles:assign"}},
		{"update linking allowed", update(true), map[string]bool{"federation_linking:manage": true, "roles:assign": true}, codes.OK, 1, []string{"federation_linking:manage", "roles:assign"}},
		{"create without linking", create(false), nil, codes.OK, 1, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			authz := &fieldAuthorizer{allow: tt.allow}
			client, srv := linkingModule(t, authz, true)
			err := tt.call(context.Background(), client)
			assert.Equal(t, tt.wantCode, status.Code(err), "err: %v", err)
			assert.Equal(t, tt.wantCalls, srv.calls.Load())
			authz.mu.Lock()
			defer authz.mu.Unlock()
			assert.Equal(t, tt.wantAsked, authz.asked)
		})
	}
}

// TestUnifiedFederation_UnlinkAlwaysAsksTenantsDelete pins the second check of
// UnlinkAccount on the unified server: past the method's users:update, every
// call is asked tenants:delete, and a refused one never reaches the handler.
func TestUnifiedFederation_UnlinkAlwaysAsksTenantsDelete(t *testing.T) {
	for _, tt := range []struct {
		name      string
		allow     map[string]bool
		wantCode  codes.Code
		wantCalls int32
	}{
		{"without tenants:delete", map[string]bool{"users:update": true}, codes.PermissionDenied, 0},
		{"with tenants:delete", map[string]bool{"tenants:delete": true}, codes.OK, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			authz := &fieldAuthorizer{allow: tt.allow}
			client, srv := linkingModule(t, authz, true)
			_, err := client.UnlinkAccount(context.Background(), &iampb.UnlinkAccountRequest{
				TenantId: "tenant-a", UserId: "42", ProviderId: "p1",
			})
			assert.Equal(t, tt.wantCode, status.Code(err), "err: %v", err)
			assert.Equal(t, tt.wantCalls, srv.calls.Load())
			authz.mu.Lock()
			defer authz.mu.Unlock()
			assert.Equal(t, []string{"tenants:delete"}, authz.asked)
		})
	}
}

func TestUnifiedFederation_AllowLinkingWithoutAuthorizerFailsClosed(t *testing.T) {
	client, srv := linkingModule(t, nil, false)

	_, err := client.CreateProvider(context.Background(), &iampb.CreateProviderRequest{
		TenantId: "tenant-a", Name: "p", ClientId: "c", AllowLinking: true,
	})
	assert.Equal(t, codes.Unavailable, status.Code(err), "err: %v", err)
	assert.Equal(t, int32(0), srv.calls.Load())

	_, err = client.CreateProvider(context.Background(), &iampb.CreateProviderRequest{
		TenantId: "tenant-a", Name: "p", ClientId: "c",
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), srv.calls.Load())
}
