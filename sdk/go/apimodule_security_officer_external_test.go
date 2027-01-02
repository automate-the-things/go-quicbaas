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

package quicbaas_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// officerRoleID is the identifier the host's role store keeps the system
// Security Officer role under.
const officerRoleID = "stored-security-officer"

// officerRoleStore is a host's role store holding the system Security
// Officer role, written against the SDK's re-exported types alone.
type officerRoleStore struct{}

func (officerRoleStore) GetRoleByName(_ context.Context, tenantID, name string) (*quicbaas.ServiceModuleRole, error) {
	if tenantID == quicbaas.SystemTenantID && name == qrdbsdk.RoleNameSO {
		return &quicbaas.ServiceModuleRole{ID: officerRoleID, TenantID: tenantID, Name: name}, nil
	}
	return nil, &qrdbsdk.RoleNotFoundError{}
}

// recordingRegistrar keeps the services a module registers.
type recordingRegistrar struct{ descs []*grpc.ServiceDesc }

func (r *recordingRegistrar) RegisterService(desc *grpc.ServiceDesc, _ any) {
	r.descs = append(r.descs, desc)
}

// clearCache invokes the ClearCache method the module registered, as the
// host's gRPC server dispatches it after its own authorizer admitted the call.
func (r *recordingRegistrar) clearCache(t *testing.T, ctx context.Context) error {
	t.Helper()
	for _, desc := range r.descs {
		if desc.ServiceName != pb.QuicBaaS_ServiceDesc.ServiceName {
			continue
		}
		for _, md := range desc.Methods {
			if md.MethodName == "ClearCache" {
				_, err := md.Handler(nil, ctx, func(v any) error { return nil }, nil)
				return err
			}
		}
	}
	t.Fatal("the module does not register ClearCache")
	return nil
}

// A downstream host that mounts the module through the SDK wires its role
// store with WithServiceModuleSecurityOfficerRoles: the system Security
// Officer flushes, and without the option the flush cannot be decided.
func TestNewServiceModule_SecurityOfficerRolesOption(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	flushes := 0
	facade := &mocks.MockQuicBaaS{
		ClearCacheFunc: func(context.Context, *service.ClearCacheRequest) (*service.ClearCacheResponse, error) {
			flushes++
			return &service.ClearCacheResponse{}, nil
		},
	}
	resolver := func() service.QuicBaaS { return facade }
	officer := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject: "officer", TenantID: quicbaas.SystemTenantID, Roles: []string{officerRoleID},
	})

	unwired, err := quicbaas.NewServiceModule(resolver, log)
	require.NoError(t, err)
	reg := &recordingRegistrar{}
	unwired.RegisterGRPC(reg)
	assert.Equal(t, codes.Unavailable, status.Code(reg.clearCache(t, officer)))
	assert.Zero(t, flushes)

	var roles quicbaas.ServiceModuleSecurityOfficerRoles = func() quicbaas.ServiceModuleRoleNameResolver {
		return officerRoleStore{}
	}
	wired, err := quicbaas.NewServiceModule(resolver, log, quicbaas.WithServiceModuleSecurityOfficerRoles(roles))
	require.NoError(t, err)
	reg = &recordingRegistrar{}
	wired.RegisterGRPC(reg)
	require.NoError(t, reg.clearCache(t, officer))
	assert.Equal(t, 1, flushes)
}

// officerAccountStore is officerRoleStore plus the account lookup, written
// against the SDK's re-exported contract.
type officerAccountStore struct {
	officerRoleStore
	officer uint64
}

// Compile-time interface check.
var _ quicbaas.ServiceModuleAccountRoles = officerAccountStore{}

func (s officerAccountStore) StoredRoleIDs(_ context.Context, tenantID string, userID uint64) ([]string, error) {
	if tenantID == quicbaas.SystemTenantID && userID == s.officer {
		return []string{officerRoleID}, nil
	}
	return nil, nil
}

// A caller whose bearer token names an account is decided by the roles the
// account holds, read through ServiceModuleAccountRoles: a store that
// implements it serves the Security Officer's bearer, and one that does not
// answers Unavailable.
func TestNewServiceModule_OfficerBearerNeedsTheAccountLookup(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	flushes := 0
	facade := &mocks.MockQuicBaaS{
		ClearCacheFunc: func(context.Context, *service.ClearCacheRequest) (*service.ClearCacheResponse, error) {
			flushes++
			return &service.ClearCacheResponse{}, nil
		},
	}
	resolver := func() service.QuicBaaS { return facade }
	const officer = uint64(42)
	bearer := qrdbsdk.WithIdentity(context.Background(), auth.MarkTokenSubject(&qrdbsdk.Identity{
		Subject: "officer", TenantID: quicbaas.SystemTenantID,
	}, officer))

	for name, tc := range map[string]struct {
		store quicbaas.ServiceModuleRoleNameResolver
		code  codes.Code
		want  int
	}{
		"with the account lookup":    {store: officerAccountStore{officer: officer}, code: codes.OK, want: 1},
		"without the account lookup": {store: officerRoleStore{}, code: codes.Unavailable, want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			flushes = 0
			store := tc.store
			m, err := quicbaas.NewServiceModule(resolver, log, quicbaas.WithServiceModuleSecurityOfficerRoles(
				func() quicbaas.ServiceModuleRoleNameResolver { return store }))
			require.NoError(t, err)
			reg := &recordingRegistrar{}
			m.RegisterGRPC(reg)
			assert.Equal(t, tc.code, status.Code(reg.clearCache(t, bearer)))
			assert.Equal(t, tc.want, flushes)
		})
	}
}
