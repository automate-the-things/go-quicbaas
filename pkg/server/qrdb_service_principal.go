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
// platform role store) and loading the vector indexes, work no end user is
// behind.
// The node authorizes every such call against the grants registered under
// this name, and nothing else.
const quicbaasServicePrincipal = "quicbaas"

// quicbaasServicePrincipalPermissions is the exact authority of the service
// principal: what the node's own tasks need, each listed with its task, and
// nothing a caller's request alone uses. No wildcard and no built-in role.
// TestPrincipalGrantsPinned holds the list.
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
	// Reading a shard's members: a node learns the certificate authority of
	// every other member, so it trusts a client certificate another member
	// signed (cluster_client_cas.go), and the scheduler asks whether this node
	// leads before it dispatches a cluster-wide job (pkg/scheduler).
	qrdbperm.AdminPeers,
	// The service registry asks, once at start, whether the node serves
	// leases, versions and watch (pkg/registry/backend.go).
	qrdbperm.AdminCapabilities,
	// The retention of the fleet telemetry series: every stored series is
	// listed at start, and the policy is set then and at a tenant's first
	// write (fleet_telemetry_series.go).
	qrdbperm.TSListMetrics,
	qrdbperm.TSSetRetention,
	// The vector service loads its indexes at start: it lists the namespaces,
	// reads the settings of each and reads its vectors (pkg/service/vector.go).
	qrdbperm.VectorNamespaceList,
	qrdbperm.VectorNamespaceInfo,
	qrdbperm.VectorList,
	qrdbperm.VectorGet,
	// The RAG index creates its namespace when it is built, and writes and
	// removes chunk vectors in calls that carry no caller
	// (pkg/rag/indexing/vector_qrdb.go).
	qrdbperm.VectorNamespaceCreate,
	qrdbperm.VectorUpsert,
	qrdbperm.VectorDelete,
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

// bindServicePrincipalWhenAnonymous is the context binder of the node's
// embedded client (qrdbnode.WithContextBinder). A call that already carries
// an identity -- an end user's, a delegation's, the service principal's --
// keeps it. A call that carries none is quicbaas's own in-process work
// (the scheduler's sweeps, the OIDC signing-key store, boot-time loads):
// go-qrdb refuses an embedded call with no identity, so it runs as the
// service principal, holding exactly quicbaasServicePrincipalPermissions.
// Before the node is published (no node yet) the context passes unchanged.
func (s *Server) bindServicePrincipalWhenAnonymous(ctx context.Context) (context.Context, error) {
	if qrdbsdk.IdentityFromContext(ctx) != nil {
		return ctx, nil
	}
	node := s.getQRDBNode()
	if node == nil {
		return ctx, nil
	}
	bound, err := node.ServiceContext(ctx)
	if err != nil {
		return nil, err
	}
	return context.WithValue(bound, anonymousCallKey{}, qrdbsdk.IdentityFromContext(bound)), nil
}

// anonymousCallKey is the context key of the identity
// bindServicePrincipalWhenAnonymous put on a call that carried none.
type anonymousCallKey struct{}

// withoutAnonymousPrincipal returns ctx as it was before
// bindServicePrincipalWhenAnonymous ran: without a principal when the one it
// carries was put there because the call had none. The node binds its context
// before it calls back into quicbaas (a login ceremony's verifier), and the
// callback needs to know that nobody is behind the call. A principal the call
// carried itself stays.
func withoutAnonymousPrincipal(ctx context.Context) context.Context {
	id := qrdbsdk.IdentityFromContext(ctx)
	if bound, _ := ctx.Value(anonymousCallKey{}).(*qrdbsdk.Identity); id == nil || bound != id {
		return ctx
	}
	return qrdbsdk.WithIdentity(ctx, nil)
}

// serviceRoleClient is the platform role store's client: it decides which
// identity a role call reaches the node with.
//
// A role create or update that carries a caller runs as that caller, so
// go-qrdb decides it by the caller's own roles:create or roles:update and
// refuses a role that grants more than the caller holds. One that carries no
// caller is the node's own work and runs as the service principal, unless the
// node has an in-process role service (see systemRoleService). DeleteRole
// runs as the service principal: go-qrdb gives roles:delete to the Security
// Officer alone, and a tenant administrator does not hold it.
//
// System role work (see systemRoleWorkIn) does not run as the service
// principal: when the node has an in-process role service, it runs there
// with no principal, which is go-qrdb's path for system work.
//
// Role reads (GetRole, GetRoleByName, ListRoles) also run on the in-process
// role service when the node has one, in the tenant the context binds and
// without a principal (see systemRoleReader).
type serviceRoleClient struct {
	inner  transport.RoleClient
	bind   serviceContextFunc
	system systemRoleServiceFunc
}

// writeContext returns the context a role create or update reaches the node's
// client with: ctx itself when it carries an identity, which is the caller's,
// and ctx bound to the service principal when it carries none.
func (c *serviceRoleClient) writeContext(ctx context.Context) (context.Context, error) {
	if qrdbsdk.IdentityFromContext(ctx) != nil {
		return ctx, nil
	}
	return c.bind(ctx)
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
	ctx, err := c.writeContext(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.CreateRole(ctx, req)
}

func (c *serviceRoleClient) GetRole(ctx context.Context, id string) (*transport.Role, error) {
	if rctx, svc := c.systemRoleReader(ctx); svc != nil {
		rl, err := svc.GetRole(rctx, id)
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
	if rctx, svc := c.systemRoleReader(ctx); svc != nil && req != nil {
		rl, err := svc.GetRoleByName(rctx, req.TenantID, req.Name)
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
	ctx, err := c.writeContext(ctx)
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
	if rctx, svc := c.systemRoleReader(ctx); svc != nil && req != nil {
		resp, err := svc.ListRoles(rctx, &role.ListRolesRequest{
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
