package server

import (
	"context"
	"sync"

	qrdbperm "github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// quicbaasServicePrincipal is the name of the node-sanctioned service
// principal quicbaas's own in-process calls run as against its embedded
// go-qrdb node: loading and writing the stores quicbaas itself owns (the
// platform role store, the vector namespaces), work no end user is behind.
// The node authorizes every such call against the grants registered under
// this name, and nothing else.
const quicbaasServicePrincipal = "quicbaas"

// quicbaasServicePrincipalPermissions is the exact authority of the service
// principal: the role operations of the platform role store and the vector
// operations of the node vector storage. No wildcard and no built-in role.
var quicbaasServicePrincipalPermissions = []qrdbperm.Permission{
	qrdbperm.RolesCreate,
	qrdbperm.RolesRead,
	qrdbperm.RolesUpdate,
	qrdbperm.RolesDelete,
	qrdbperm.RolesList,
	// The IAM server resolves a user's effective (unioned) permissions when
	// it issues the user a bearer: platform work no end user is behind.
	qrdbperm.PermissionsResolve,
	// Certificate login (PIV, operator mTLS) runs before any caller is
	// authenticated: the login resolves the presenter's verified certificate
	// to its user, in the tenant the certificate names.
	qrdbperm.UsersGetByCertThumbprint,
	// The readiness probe reads the node-host topology (every Raft shard has
	// a leader) on an unauthenticated health request.
	qrdbperm.AdminTopology,
	qrdbperm.VectorNamespaceCreate,
	qrdbperm.VectorNamespaceUpdate,
	qrdbperm.VectorNamespaceDelete,
	qrdbperm.VectorNamespaceList,
	qrdbperm.VectorNamespaceInfo,
	qrdbperm.VectorUpsert,
	qrdbperm.VectorGet,
	qrdbperm.VectorDelete,
	qrdbperm.VectorBatchUpsert,
	qrdbperm.VectorBatchDelete,
	qrdbperm.VectorList,
	qrdbperm.VectorGetIndexStats,
	qrdbperm.VectorCompact,
	qrdbperm.VectorGetCompactProg,
	// The platform's own stores on the node's key-value space: the scheduler's
	// job store, the OIDC signing-key store, the IAM and catalog records.
	qrdbperm.KVPut,
	qrdbperm.KVGet,
	qrdbperm.KVDelete,
	qrdbperm.KVList,
	qrdbperm.KVExists,
	qrdbperm.KVRange,
	qrdbperm.BatchExecute,
	qrdbperm.TransactionExecute,
	qrdbperm.WatchWatch,
	qrdbperm.WatchWatchPrefix,
	qrdbperm.LeaseGrant,
	qrdbperm.LeaseRevoke,
	qrdbperm.LeaseKeepAlive,
	qrdbperm.LeaseTTL,
	qrdbperm.LeaseList,
	qrdbperm.LocksAcquire,
	qrdbperm.LocksRelease,
	qrdbperm.LocksExtend,
	qrdbperm.LocksStatus,
	qrdbperm.LocksList,
}

var registerServicePrincipalGrantOnce sync.Once

// registerQuicbaasServicePrincipalGrant declares the service principal's
// grants once per process, before the first node is built.
func registerQuicbaasServicePrincipalGrant() {
	registerServicePrincipalGrantOnce.Do(func() {
		qrdbsdk.RegisterPermissionRoleGrant(quicbaasServicePrincipal, quicbaasServicePrincipalPermissions...)
	})
}

// serviceContextFunc binds the service principal to a context.
type serviceContextFunc func(ctx context.Context) (context.Context, error)

// nodeServiceContext returns the service-context binder of node, or nil
// when there is no embedded node (a remote go-qrdb client carries its own
// credential).
func nodeServiceContext(node *qrdbnode.Node) serviceContextFunc {
	if node == nil {
		return nil
	}
	return node.ServiceContext
}

// AnonymousTenantCallError reports an embedded go-qrdb call that carries no
// identity but binds a tenant other than the system tenant. Such a call is
// refused rather than run as the service principal.
type AnonymousTenantCallError struct {
	// TenantID is the tenant the call bound.
	TenantID string
}

// Error implements the error interface.
func (e *AnonymousTenantCallError) Error() string {
	return "server: an anonymous call bound to tenant " + e.TenantID + " carries no caller identity"
}

// bindServicePrincipalWhenAnonymous is the context binder of the node's
// embedded client (qrdbnode.WithContextBinder). A call that already carries
// an identity -- an end user's, a delegation's, the service principal's --
// keeps it. A call that carries none is quicbaas's own in-process work
// (the scheduler's sweeps, the OIDC signing-key store, boot-time loads):
// go-qrdb refuses an embedded call with no identity, so it runs as the
// service principal, holding exactly quicbaasServicePrincipalPermissions.
// Before the node is published (no node yet) the context passes unchanged.
//
// An anonymous call that binds a tenant other than the system tenant is
// refused with an AnonymousTenantCallError: the service principal lives in
// the system tenant, and tenant work runs as its caller or under a tenant
// delegation, never as the platform.
func (s *Server) bindServicePrincipalWhenAnonymous(ctx context.Context) (context.Context, error) {
	if qrdbsdk.IdentityFromContext(ctx) != nil {
		return ctx, nil
	}
	if tenantID, bound := qrdbsdk.TenantFromContext(ctx); bound && tenantID != qrdbsdk.SystemTenantID {
		return nil, &AnonymousTenantCallError{TenantID: tenantID}
	}
	node := s.getQRDBNode()
	if node == nil {
		return ctx, nil
	}
	return node.ServiceContext(ctx)
}

// serviceRoleClient runs every call of the wrapped RoleClient as the
// service principal.
//
// System role work (see systemRoleWorkIn) does not run as the service
// principal: when the node has an in-process role service, it runs there
// with no principal, which is go-qrdb's path for system work.
type serviceRoleClient struct {
	inner  transport.RoleClient
	bind   serviceContextFunc
	system systemRoleServiceFunc
}

func (c *serviceRoleClient) CreateRole(ctx context.Context, req *transport.CreateRoleRequest) (*transport.Role, error) {
	if svc := c.systemRoleService(ctx); svc != nil && req != nil {
		rl, err := svc.CreateRole(ctx, &role.CreateRoleRequest{
			ID:          req.ID,
			Name:        req.Name,
			TenantID:    req.TenantID,
			Permissions: servicePermissions(req.Permissions),
		})
		if err != nil {
			return nil, err
		}
		return roleFromService(rl), nil
	}
	ctx, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.CreateRole(ctx, req)
}

func (c *serviceRoleClient) GetRole(ctx context.Context, id string) (*transport.Role, error) {
	if svc := c.systemRoleService(ctx); svc != nil {
		rl, err := svc.GetRole(ctx, id)
		if err != nil {
			return nil, err
		}
		return roleFromService(rl), nil
	}
	ctx, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.GetRole(ctx, id)
}

func (c *serviceRoleClient) GetRoleByName(ctx context.Context, req *transport.GetRoleByNameRequest) (*transport.Role, error) {
	if svc := c.systemRoleService(ctx); svc != nil && req != nil {
		rl, err := svc.GetRoleByName(ctx, req.TenantID, req.Name)
		if err != nil {
			return nil, err
		}
		return roleFromService(rl), nil
	}
	ctx, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.GetRoleByName(ctx, req)
}

func (c *serviceRoleClient) UpdateRole(ctx context.Context, req *transport.UpdateRoleRequest) (*transport.Role, error) {
	if svc := c.systemRoleService(ctx); svc != nil && req != nil {
		rl, err := svc.UpdateRole(ctx, &role.UpdateRoleRequest{
			ID:          req.ID,
			Name:        req.Name,
			Permissions: servicePermissions(req.Permissions),
		})
		if err != nil {
			return nil, err
		}
		return roleFromService(rl), nil
	}
	ctx, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.UpdateRole(ctx, req)
}

func (c *serviceRoleClient) DeleteRole(ctx context.Context, id string) error {
	if svc := c.systemRoleService(ctx); svc != nil {
		return svc.DeleteRole(ctx, id)
	}
	ctx, err := c.bind(ctx)
	if err != nil {
		return err
	}
	return c.inner.DeleteRole(ctx, id)
}

func (c *serviceRoleClient) ListRoles(ctx context.Context, req *transport.ListRolesRequest) (*transport.ListRolesResponse, error) {
	if svc := c.systemRoleService(ctx); svc != nil && req != nil {
		resp, err := svc.ListRoles(ctx, &role.ListRolesRequest{
			TenantID: req.TenantID,
			Page:     req.Page,
			PageSize: req.PageSize,
		})
		if err != nil {
			return nil, err
		}
		roles := make([]*transport.Role, len(resp.Roles))
		for i, rl := range resp.Roles {
			roles[i] = roleFromService(rl)
		}
		return &transport.ListRolesResponse{Roles: roles, Total: resp.Total, HasMore: resp.HasMore}, nil
	}
	ctx, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.ListRoles(ctx, req)
}

// AssignRole, UnassignRole, ListPermissions, ResolvePermissions and the
// built-in reconcilers keep the caller's identity: the service principal
// holds no grant for them. System role work reconciling one tenant's
// built-in roles runs on the in-process role service, in the tenant its
// context binds.
func (c *serviceRoleClient) AssignRole(ctx context.Context, userID uint64, roleID string) error {
	return c.inner.AssignRole(ctx, userID, roleID)
}

func (c *serviceRoleClient) UnassignRole(ctx context.Context, userID uint64, roleID string) error {
	return c.inner.UnassignRole(ctx, userID, roleID)
}

func (c *serviceRoleClient) ListPermissions(ctx context.Context) (*transport.ListPermissionsResponse, error) {
	return c.inner.ListPermissions(ctx)
}

func (c *serviceRoleClient) ResolvePermissions(ctx context.Context, req *transport.ResolvePermissionsRequest) (*transport.ResolvePermissionsResponse, error) {
	return c.inner.ResolvePermissions(ctx, req)
}

func (c *serviceRoleClient) ReconcileBuiltInRoles(ctx context.Context, req *transport.ReconcileRolesRequest) (*transport.ReconcileRolesResponse, error) {
	if svc := c.systemRoleService(ctx); svc != nil && req != nil {
		report, err := svc.ReconcileBuiltInRoles(ctx, req.TenantID)
		if err != nil {
			return nil, err
		}
		return reconcileFromService(report), nil
	}
	return c.inner.ReconcileBuiltInRoles(ctx, req)
}

// reconcileFromService converts a reconcile report of the in-process role
// service to the transport form the role client returns.
func reconcileFromService(report *role.ReconcileReport) *transport.ReconcileRolesResponse {
	if report == nil {
		return nil
	}
	resp := &transport.ReconcileRolesResponse{TenantID: report.TenantID}
	for _, r := range report.Roles {
		resp.Roles = append(resp.Roles, transport.RoleReconcileResult{
			RoleID:  r.RoleID,
			Name:    r.Name,
			Created: r.Created,
			Added:   permissionStrings(r.Added),
			Removed: permissionStrings(r.Removed),
		})
	}
	return resp
}

func (c *serviceRoleClient) ReconcileBuiltInRolesAllTenants(ctx context.Context) (*transport.ReconcileAllTenantsRolesResponse, error) {
	return c.inner.ReconcileBuiltInRolesAllTenants(ctx)
}
