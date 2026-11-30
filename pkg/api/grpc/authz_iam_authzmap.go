package grpc

import "github.com/jeremyhahn/go-quicbaas/pkg/authzmap"

// withSharedIAMPermissions adds every gRPC twin of an in-tenant IAM
// operation from pkg/authzmap to the static method table, with the
// permission the shared table gives its operation. The REST route table
// reads the same entries, so an RPC and its route cannot require different
// grants. A method present in both the literal and the shared table is a
// contradiction and panics at package initialisation.
func withSharedIAMPermissions(methods map[string]methodPermission) map[string]methodPermission {
	for method, p := range authzmap.GRPCMethods() {
		if _, dup := methods[method]; dup {
			panic("grpc: method " + method + " is in both the static table and pkg/authzmap")
		}
		methods[method] = methodPermission{resource: p.Resource, action: p.Action}
	}
	return methods
}
