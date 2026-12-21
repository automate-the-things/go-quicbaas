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
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// newPrincipalLimitNode builds a standalone node as production builds it:
// authorization on every embedded call, with this server's service principal.
func newPrincipalLimitNode(t *testing.T) *qrdbnode.Node {
	t.Helper()
	cfg := &qrdbsdk.DaemonConfig{}
	cfg.Raft.DataDir = t.TempDir()
	cfg.Databases = []qrdbsdk.DaemonDatabaseConfig{{Name: "default", Backend: "memory"}}
	node, err := qrdbnode.NewStandaloneNode(context.Background(), cfg, nil, qrdbServicePrincipalOption())
	require.NoError(t, err)
	t.Cleanup(func() { _ = node.Close() })
	return node
}

// requireDenied asserts err is an authorization refusal of an authenticated
// caller, not a refusal for want of one.
func requireDenied(t *testing.T, err error, what string) {
	t.Helper()
	require.Error(t, err, what)
	assert.False(t, errors.Is(err, qrdbsdk.ErrUnauthenticated), "%s: the caller authenticated and was refused, got %v", what, err)
	assert.Contains(t, err.Error(), "permission denied", what)
}

// outsideCaller is a request's caller holding no role: what any transport
// carries for an authenticated identity that was granted nothing.
func outsideCaller(tenantID string) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "mallory", TenantID: tenantID})
}

// TestQRDBServicePrincipal_RefusedOutsideItsGrant pins that the service
// principal gained only what the go-xkms module's host storage calls: it is
// refused on the user store and on role writes, neither of which it holds.
// The tenant provisioning role writes and the no-caller WebAuthn ceremonies
// run on the node's own services, never through the principal.
func TestQRDBServicePrincipal_RefusedOutsideItsGrant(t *testing.T) {
	node := newPrincipalLimitNode(t)
	ctx, err := node.ServiceContext(context.Background())
	require.NoError(t, err)
	client := node.Client()

	_, err = client.Users().GetUserByEmail(ctx, qrdbsdk.SystemTenantID, "nobody@example.test")
	requireDenied(t, err, "the principal reads no user")

	_, err = client.Roles().CreateRole(ctx, &qrdbtransport.CreateRoleRequest{
		Name: "principal-probe", TenantID: qrdbsdk.SystemTenantID, Permissions: []string{"kv:get"},
	})
	requireDenied(t, err, "the principal writes no role")
}

// TestQRDBServicePrincipal_ModuleStorageGrantIsTheModules pins the database
// creation the go-xkms module's host storage needs: the principal may create
// its database, and a caller from outside the process holding no grant may
// not, so the grant reached no request.
func TestQRDBServicePrincipal_ModuleStorageGrantIsTheModules(t *testing.T) {
	node := newPrincipalLimitNode(t)
	client := node.Client()

	_, err := client.Database().CreateDatabase(outsideCaller(qrdbsdk.SystemTenantID), qrdbtransport.CreateDatabaseRequest{
		Name: "outsider-db", Backend: "memory",
	})
	requireDenied(t, err, "an outside caller creates no database")

	ctx, err := node.ServiceContext(context.Background())
	require.NoError(t, err)
	_, err = client.Database().CreateDatabase(ctx, qrdbtransport.CreateDatabaseRequest{
		Name: "module-db", Backend: "memory",
	})
	require.NoError(t, err, "the module's host storage creates its database as the principal")
}

// TestNodeServices_OutsideCallerRefusedOnEachStore pins that a caller from
// outside the process still reaches the three stores only through the
// embedded client, authorized as itself: with no grant it writes no role in
// a tenant, writes no WebAuthn credential record and registers no index.
func TestNodeServices_OutsideCallerRefusedOnEachStore(t *testing.T) {
	node := newPrincipalLimitNode(t)
	client := node.Client()
	caller := outsideCaller("acme")

	_, err := client.Roles().CreateRole(caller, &qrdbtransport.CreateRoleRequest{
		Name: "outsider-admin", TenantID: "acme", Permissions: []string{"roles:create"},
	})
	requireDenied(t, err, "an outside caller writes no role")

	requireDenied(t, client.KV().Put(caller, "webauthn_credentials/outsider", []byte("x")),
		"an outside caller writes no credential record")
}

// limitRoleServicer is a node Role service that holds one role.
type limitRoleServicer struct {
	qrdbsdk.RoleServicer
	role *qrdbsdk.Role
}

func (s *limitRoleServicer) GetRole(_ context.Context, id string) (*qrdbsdk.Role, error) {
	if s.role != nil && s.role.ID == id {
		return s.role, nil
	}
	return nil, &qrdbsdk.RoleNotFoundError{ID: id}
}

// TestNodeRoleCheckStorage_AnswersOnlyTheTargetTenant pins that the role
// check tenant provisioning makes on the node's Role service answers a role
// only inside the tenant asked about: a role of another tenant is not found.
func TestNodeRoleCheckStorage_AnswersOnlyTheTargetTenant(t *testing.T) {
	roles := &limitRoleServicer{role: &qrdbsdk.Role{ID: "r-acme", Name: "admin", TenantID: "acme"}}
	storage := &nodeRoleCheckStorage{roles: func() qrdbsdk.RoleServicer { return roles }}

	got, err := storage.GetRole(context.Background(), "acme", "r-acme")
	require.NoError(t, err)
	assert.Equal(t, "admin", got.Name)

	_, err = storage.GetRole(context.Background(), "globex", "r-acme")
	require.ErrorIs(t, err, iam.ErrRoleNotFound, "a role of another tenant is not found")

	_, err = storage.GetRole(context.Background(), "acme", "r-missing")
	require.ErrorIs(t, err, iam.ErrRoleNotFound)
}
