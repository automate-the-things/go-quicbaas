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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	qrdbembedded "github.com/jeremyhahn/go-qrdb/sdk/go/transport/embedded"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
)

// nodeRoleService returns the embedded node's own Role service, the one first
// boot seeds the system tenant's roles through, or nil when the node is not
// up or carries no data plane yet.
func (s *Server) nodeRoleService() qrdbsdk.RoleServicer {
	if svcs := s.firstBootNodeServices(); svcs != nil {
		return svcs.Role
	}
	return nil
}

// webauthnCeremonyClient returns a client on the embedded node's own
// stores for the WebAuthn ceremonies of tenantID no caller is behind
// (iam.WebAuthnFactoryParams.ServiceQRDB): every data call is pinned to the
// tenant's default database through the registry the qrdb.v1 data RPCs use
// (QRDBDataClient), so the credentials land where the tenant's other
// surfaces read them, and the node's User and user auth-factor services
// place each call by the context's tenant, which the ceremony binds. It is
// nil while the node has no data plane.
func (s *Server) webauthnCeremonyClient(tenantID string) *qrdbsdk.Client {
	if tenantID == "" {
		return nil
	}
	node := s.getQRDBNode()
	if node == nil {
		return nil
	}
	svcs := node.Services()
	factors := node.UserAuthFactorService()
	if svcs == nil || svcs.User == nil || factors == nil {
		return nil
	}
	client, err := s.qrdbOwnClient(tenantID,
		qrdbembedded.WithUserService(svcs.User),
		qrdbembedded.WithUserAuthFactorService(factors),
	)
	if err != nil {
		s.logger.WithError(err).Warn("iam.webauthn: node ceremony client unavailable")
		return nil
	}
	return client
}

// loginFactorClient is the factor client the login session issuer reads the
// verified factor's owner and attestation through. A login has no caller
// until its session is issued, so the read runs on the node's own user
// auth-factor service in the login's tenant (webauthnCeremonyClient), as the
// login ceremony itself does; every other call, and every call while the
// node has no data plane, is the embedded client's.
type loginFactorClient struct {
	qrdbtransport.UserAuthFactorClient
	ceremony func(tenantID string) *qrdbsdk.Client
}

// GetAuthFactor reads the factor in the context's tenant on the node's own
// service, or through the embedded client when there is none.
func (c *loginFactorClient) GetAuthFactor(ctx context.Context, req *qrdbtransport.AuthFactorGetRequest) (*qrdbtransport.AuthFactorGetResponse, error) {
	if tenantID, ok := qrdbsdk.TenantFromContext(ctx); ok && tenantID != "" && c.ceremony != nil {
		if client := c.ceremony(tenantID); client != nil {
			if factors := client.UserAuthFactors(); factors != nil {
				return factors.GetAuthFactor(ctx, req)
			}
		}
	}
	return c.UserAuthFactorClient.GetAuthFactor(ctx, req)
}

// nodeRoleCheckStorage is the role storage of the identity store tenant
// provisioning creates a new tenant's admin through. CreateUser checks that
// every role the admin is to hold exists before it writes; that read is made
// on the node's own Role service, where provisioning seeded the roles, because
// no caller can read the roles of the tenant being created through the
// embedded client (see nodeTenantRoleSeeder). Every other role operation is
// the server's role storage, unchanged. Without a node Role service GetRole is
// the server's role storage too.
type nodeRoleCheckStorage struct {
	iam.RoleStorage
	roles func() qrdbsdk.RoleServicer
}

// GetRole reads roleID from the node's Role service and answers it only when
// the role belongs to tenantID; a role of another tenant is not found.
func (n *nodeRoleCheckStorage) GetRole(ctx context.Context, tenantID, roleID string) (*iam.Role, error) {
	roles := n.roles()
	if roles == nil {
		return n.RoleStorage.GetRole(ctx, tenantID, roleID)
	}
	core, err := roles.GetRole(ctx, roleID)
	if err != nil {
		var notFound *qrdbsdk.RoleNotFoundError
		if errors.As(err, &notFound) {
			return nil, iam.ErrRoleNotFound
		}
		return nil, err
	}
	if core == nil || core.TenantID != tenantID {
		return nil, iam.ErrRoleNotFound
	}
	return qrdbadapter.ToIAMRole(*core), nil
}

// nodeTenantRoleSeeder seeds a new tenant's built-in roles through the node's
// own Role service, as first boot seeds the system tenant's.
//
// The roles of a tenant being created cannot be written through the embedded
// client by any caller: go-qrdb gives an operator in the system tenant no lift
// into another tenant, the new tenant holds no role for an identity of its own
// to act with, and the grantor rule (a role's creator must hold every
// permission it grants) leaves no narrowly granted principal able to register
// the built-in set. go-qrdb's tenant package names the way: a platform flow
// that provisions another tenant's records acts on a store already scoped to
// that tenant, never through an elevated identity. The node's Role service is
// that store. Nothing a request carries changes what it writes: the role set
// is qrdb's own BuiltInRoles for the tenant being created, and the request
// that creates the tenant is authorized for that creation before it gets here.
//
// With no node Role service (a sealed node, or none at all) every call goes to
// fallback, the IAM role adapter the server used before.
type nodeTenantRoleSeeder struct {
	roles    func() qrdbsdk.RoleServicer
	fallback iam.TenantRoleSeeder
}

var _ iam.TenantRoleSeeder = (*nodeTenantRoleSeeder)(nil)

// SeedBuiltInRoles writes qrdb's built-in roles into tenantID. A role that is
// already present is accepted only when it is the canonical one (same
// identifier and permission set); any other role of that name refuses the
// seed. The roles this run wrote are removed again when a later one fails.
// The system tenant is first boot's to seed, so it is skipped, as the IAM
// role adapter skips it.
func (n *nodeTenantRoleSeeder) SeedBuiltInRoles(ctx context.Context, tenantID string) error {
	roles := n.roles()
	if roles == nil {
		return n.fallback.SeedBuiltInRoles(ctx, tenantID)
	}
	if tenantID == "" || tenantID == qrdbsdk.SystemTenantID {
		return nil
	}
	var created []string
	for _, r := range qrdbsdk.BuiltInRoles(tenantID) {
		_, err := roles.CreateRole(ctx, &qrdbsdk.CreateRoleRequest{
			ID:          r.ID,
			Name:        r.Name,
			TenantID:    r.TenantID,
			Permissions: r.Permissions,
		})
		if err == nil {
			created = append(created, r.ID)
			continue
		}
		var nameExists *qrdbsdk.RoleNameExistsError
		var idExists *qrdbsdk.RoleIDExistsError
		if errors.As(err, &nameExists) || errors.As(err, &idExists) {
			if verifyErr := verifyCanonicalNodeRole(ctx, roles, tenantID, r); verifyErr != nil {
				deleteNodeRoles(ctx, roles, created)
				return verifyErr
			}
			continue
		}
		deleteNodeRoles(ctx, roles, created)
		return &qrdbadapter.RoleSeedError{Role: r.Name, TenantID: tenantID, Cause: err}
	}
	return nil
}

// DeleteBuiltInRoles removes the built-in roles from tenantID, the undo of a
// seed that succeeded inside a creation that then failed. A role already
// absent is skipped; every role is attempted and the failures are joined.
func (n *nodeTenantRoleSeeder) DeleteBuiltInRoles(ctx context.Context, tenantID string) error {
	roles := n.roles()
	if roles == nil {
		return n.fallback.DeleteBuiltInRoles(ctx, tenantID)
	}
	if tenantID == "" || tenantID == qrdbsdk.SystemTenantID {
		return nil
	}
	var errs []error
	for _, r := range qrdbsdk.BuiltInRoles(tenantID) {
		if _, err := roles.GetRole(ctx, r.ID); err != nil {
			var notFound *qrdbsdk.RoleNotFoundError
			if !errors.As(err, &notFound) {
				errs = append(errs, &qrdbadapter.RoleSeedError{Role: r.Name, TenantID: tenantID, Cause: err})
			}
			continue
		}
		if err := roles.DeleteRole(ctx, r.ID); err != nil {
			errs = append(errs, &qrdbadapter.RoleSeedError{Role: r.Name, TenantID: tenantID, Cause: err})
		}
	}
	return errors.Join(errs...)
}

// verifyCanonicalNodeRole reports whether the role named want.Name in
// tenantID is want: the same identifier and the same permission set.
func verifyCanonicalNodeRole(ctx context.Context, roles qrdbsdk.RoleServicer, tenantID string, want *qrdbsdk.Role) error {
	found, err := roles.GetRoleByName(ctx, tenantID, want.Name)
	if err != nil {
		var notFound *qrdbsdk.RoleNotFoundError
		if errors.As(err, &notFound) {
			return &qrdbadapter.RoleConflictError{Role: want.Name, TenantID: tenantID, Reason: "reported as existing but not resolvable by name"}
		}
		return &qrdbadapter.RoleSeedError{Role: want.Name, TenantID: tenantID, Cause: err}
	}
	if found == nil {
		return &qrdbadapter.RoleConflictError{Role: want.Name, TenantID: tenantID, Reason: "reported as existing but not resolvable by name"}
	}
	if found.ID != want.ID {
		return &qrdbadapter.RoleConflictError{
			Role:     want.Name,
			TenantID: tenantID,
			Reason:   "existing role has id " + found.ID + ", not the canonical " + want.ID,
		}
	}
	if !samePermissionSet(found.Permissions, want.Permissions) {
		return &qrdbadapter.RoleConflictError{
			Role:     want.Name,
			TenantID: tenantID,
			Reason:   "existing role's permissions differ from the canonical set",
		}
	}
	return nil
}

// deleteNodeRoles removes the roles a failed seed wrote, best effort: the
// caller is already failing, and a cleanup error must not hide its reason.
func deleteNodeRoles(ctx context.Context, roles qrdbsdk.RoleServicer, ids []string) {
	for _, id := range ids {
		_ = roles.DeleteRole(ctx, id)
	}
}

// samePermissionSet reports whether a and b hold the same permissions,
// ignoring order and repeats.
func samePermissionSet(a, b []qrdbsdk.Permission) bool {
	setOf := func(in []qrdbsdk.Permission) map[qrdbsdk.Permission]struct{} {
		out := make(map[qrdbsdk.Permission]struct{}, len(in))
		for _, p := range in {
			out[p] = struct{}{}
		}
		return out
	}
	sa, sb := setOf(a), setOf(b)
	if len(sa) != len(sb) {
		return false
	}
	for p := range sa {
		if _, ok := sb[p]; !ok {
			return false
		}
	}
	return true
}
