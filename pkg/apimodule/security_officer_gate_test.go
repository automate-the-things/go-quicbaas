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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// systemRoleIdentity is a certificate identity in tenantID that carries the
// system role roleName.
func systemRoleIdentity(tenantID, roleName string) *qrdbsdk.Identity {
	return &qrdbsdk.Identity{
		Subject:  roleName + "-caller",
		TenantID: tenantID,
		Roles:    []string{qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, roleName)},
	}
}

// fixedAuthorizer answers every request with err and records the last one.
type fixedAuthorizer struct {
	err  error
	last string
}

func (a *fixedAuthorizer) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	a.last = resource + ":" + action
	return a.err
}

// TestSecurityOfficerGate_DefaultAdmitsOnlyTheSystemSecurityOfficer covers the
// module's own check, the one a standalone host runs with.
func TestSecurityOfficerGate_DefaultAdmitsOnlyTheSystemSecurityOfficer(t *testing.T) {
	m, err := NewModule(func() service.QuicBaaS { return nil }, testLogger(t))
	require.NoError(t, err)

	cases := []struct {
		name     string
		identity *qrdbsdk.Identity
		admitted bool
	}{
		{"system Security Officer", systemRoleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO), true},
		{"system Owner", systemRoleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameOwner), false},
		{"system Admin", systemRoleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameAdmin), false},
		{"role presented from another tenant", systemRoleIdentity("tenant-a", qrdbsdk.RoleNameSO), false},
		{"role presented without a tenant", systemRoleIdentity("", qrdbsdk.RoleNameSO), false},
		{"token with an account", auth.MarkTokenSubject(systemRoleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO), 7), false},
		{"token without an account", auth.MarkTokenSubject(systemRoleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO), 0), false},
		{"no identity", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.identity != nil {
				ctx = qrdbsdk.WithIdentity(ctx, tc.identity)
			}
			err := m.requireSecurityOfficer(ctx, permission.SharedStateManage)
			if tc.admitted {
				require.NoError(t, err)
				return
			}
			var refused *SecurityOfficerRequiredError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, permission.SharedStateManage, refused.Permission)
		})
	}

	// A permission that is not reserved is left to the node's authorizer.
	require.NoError(t, m.requireSecurityOfficer(context.Background(), "cache:read"))
}

// TestSecurityOfficerGate_HostAuthorizerDecides proves the option replaces the
// module's check, and that a host that cannot decide refuses the call.
func TestSecurityOfficerGate_HostAuthorizerDecides(t *testing.T) {
	cause := errors.New("role store is down")
	denial := &qrdbsdk.PermissionDeniedError{Resource: "shared_state", Action: "manage"}
	cases := []struct {
		name  string
		authz *fixedAuthorizer
		want  codes.Code
	}{
		{"allow", &fixedAuthorizer{}, codes.OK},
		{"deny", &fixedAuthorizer{err: denial}, codes.PermissionDenied},
		{"failure", &fixedAuthorizer{err: cause}, codes.Unavailable},
		{"none yet", nil, codes.Unavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := NewModule(func() service.QuicBaaS { return nil }, testLogger(t),
				WithSecurityOfficerAuthorizer(func() qrdbsdk.Authorizer {
					if tc.authz == nil {
						return nil
					}
					return tc.authz
				}))
			require.NoError(t, err)

			// A token holder: only the host can decide it.
			ctx := qrdbsdk.WithIdentity(context.Background(),
				auth.MarkTokenSubject(systemRoleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO), 7))
			err = m.authorizeRequest(ctx, pb.QuicBaaS_ClearCache_FullMethodName, &pb.ClearCacheRequest{})
			assert.Equal(t, tc.want, status.Code(err), "error: %v", err)
			if tc.authz != nil {
				assert.Equal(t, string(permission.SharedStateManage), tc.authz.last)
			}
			if tc.name == "failure" {
				assert.NotContains(t, err.Error(), cause.Error(), "the store's error reached the caller")
				require.ErrorIs(t, m.requireSecurityOfficer(ctx, permission.SharedStateManage), cause)
			}
		})
	}
}

// TestSecurityOfficerGate_CoversEveryReservedMethod drives every registered
// method whose declared permission is reserved. A streaming method does not
// pass the unary gate, so none may be reserved.
func TestSecurityOfficerGate_CoversEveryReservedMethod(t *testing.T) {
	m, err := NewModule(func() service.QuicBaaS { return nil }, testLogger(t))
	require.NoError(t, err)
	owner := qrdbsdk.WithIdentity(context.Background(), systemRoleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameOwner))

	var reserved []string
	for _, entry := range grpcRegistrations {
		for _, md := range entry.desc.Methods {
			full := "/" + entry.desc.ServiceName + "/" + md.MethodName
			if !permission.SecurityOfficerOnly(declaredPermission(full)) {
				continue
			}
			reserved = append(reserved, full)
			assert.Equal(t, codes.PermissionDenied, status.Code(m.authorizeRequest(owner, full, nil)), full)
		}
		for _, sd := range entry.desc.Streams {
			full := "/" + entry.desc.ServiceName + "/" + sd.StreamName
			assert.False(t, permission.SecurityOfficerOnly(declaredPermission(full)),
				"%s is a stream and reserved: the gate does not cover it", full)
		}
	}
	assert.ElementsMatch(t, []string{
		pb.QuicBaaS_ClearCache_FullMethodName,
		pb.QuicBaaS_UpdateCacheConfig_FullMethodName,
		pb.EmbeddingService_EmbeddingClearCache_FullMethodName,
		pb.EmbeddingService_EmbeddingSetDefaultProvider_FullMethodName,
	}, reserved)
}

// serviceCapture records the service descriptors a module registers.
type serviceCapture map[string]*grpc.ServiceDesc

func (c serviceCapture) RegisterService(desc *grpc.ServiceDesc, _ any) { c[desc.ServiceName] = desc }

// TestSecurityOfficerGate_RegisteredHandlersRefuseTheOwner calls the handlers
// RegisterGRPC and RegisterQUIC attach, behind a node that admits everyone.
func TestSecurityOfficerGate_RegisteredHandlersRefuseTheOwner(t *testing.T) {
	cleared := 0
	composed := &mocks.MockQuicBaaS{
		ClearCacheFunc: func(context.Context, *service.ClearCacheRequest) (*service.ClearCacheResponse, error) {
			cleared++
			return &service.ClearCacheResponse{}, nil
		},
	}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t))
	require.NoError(t, err)

	for name, register := range map[string]func(grpc.ServiceRegistrar){"gRPC": m.RegisterGRPC, "QUIC": m.RegisterQUIC} {
		t.Run(name, func(t *testing.T) {
			cleared = 0
			services := serviceCapture{}
			register(services)
			call := func(identity *qrdbsdk.Identity) error {
				for _, md := range services[pb.QuicBaaS_ServiceDesc.ServiceName].Methods {
					if md.MethodName == "ClearCache" {
						_, err := md.Handler(nil, qrdbsdk.WithIdentity(context.Background(), identity),
							func(any) error { return nil }, nil)
						return err
					}
				}
				return errors.New("ClearCache is not registered")
			}

			err := call(systemRoleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameOwner))
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "error: %v", err)
			assert.Zero(t, cleared, "the Owner's call reached the cache")

			require.NoError(t, call(systemRoleIdentity(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO)))
			assert.Equal(t, 1, cleared)
		})
	}
}
