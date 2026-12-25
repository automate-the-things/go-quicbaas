//go:build rest

package rest

import "github.com/jeremyhahn/go-quicbaas/pkg/authzmap"

// withSharedIAMPermissions adds every in-tenant IAM route of pkg/authzmap to
// the frozen route table, with the permission the shared table gives its
// operation. The same table drives the gRPC twins, so a route and its RPC
// cannot require different grants. A route present in both the literal and
// the shared table is a contradiction and panics at package initialisation.
func withSharedIAMPermissions(routes map[string]frozenPermission) map[string]frozenPermission {
	for key, p := range authzmap.RESTRoutes() {
		if _, dup := routes[key]; dup {
			panic("rest: route " + key + " is in both the frozen table and pkg/authzmap")
		}
		routes[key] = frozenPermission{auth: RouteAuthPermission, resource: p.Resource, action: p.Action}
	}
	return routes
}
