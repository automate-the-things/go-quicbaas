package grpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/authzmap"
)

// sharedGrant is the permission pkg/authzmap names for a gRPC method that
// mirrors an in-tenant IAM REST route. It panics when the method has no
// entry, so a parity table naming one fails loudly at init.
func sharedGrant(method string) methodPermission {
	op, ok := authzmap.GRPCOperation(method)
	if !ok {
		panic("authzmap has no entry for " + method)
	}
	p, ok := authzmap.For(op)
	if !ok {
		panic("authzmap operation " + string(op) + " has no permission")
	}
	return methodPermission{resource: p.Resource, action: p.Action}
}

// TestSharedIAMMethodsReadAuthzmap pins every gRPC twin of an in-tenant IAM
// operation to its pkg/authzmap permission, and none to a tenant-level one.
func TestSharedIAMMethodsReadAuthzmap(t *testing.T) {
	shared := authzmap.GRPCMethods()
	require.NotEmpty(t, shared)
	for method, p := range shared {
		got, ok := grpcMethodPermissions[method]
		require.True(t, ok, "%s is in pkg/authzmap but not in grpcMethodPermissions", method)
		assert.Equal(t, methodPermission{resource: p.Resource, action: p.Action}, got, method)
		assert.NotEqual(t, "tenants", got.resource, "%s is an in-tenant operation", method)
	}
}
