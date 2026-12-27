//go:build !integration && raft && local && timeseries

package server

import (
	"context"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/registry"
)

// TestServiceRegistry_TenantUserObtainsTheRegistry drives the service registry
// on a node that decides every call. A tenant user is no holder of
// admin:capabilities, so the user cannot ask the node for its capabilities;
// the registry asks as the node and the user obtains it. What the registry
// does next is decided for the user: the tenant's operator runs every verb,
// and a user who holds only the registry's own permissions is refused by
// go-qrdb at the first call of each.
func TestServiceRegistry_TenantUserObtainsTheRegistry(t *testing.T) {
	srv := newEnforcingNode(t)
	client := srv.GetQRDBNodeClient()
	_, operatorRole := builtInRoles(t, productionRoleStore(srv), aliceTenant)
	registrarRole := defineRole(t, srv, aliceTenant,
		string(permission.ServiceRegistryRegister), string(permission.ServiceRegistryRead))
	operator := callerIn(aliceTenant, operatorRole)
	registrar := callerIn(aliceTenant, registrarRole)

	obtain := func(t *testing.T, ctx context.Context) *registry.Registry {
		t.Helper()
		var denied *qrdbsdk.PermissionDeniedError
		_, err := client.Admin().Capabilities(ctx)
		require.ErrorAs(t, err, &denied, "the user may not ask the node for its capabilities")
		reg, err := servicePlaneRegistry(ctx, client)
		require.NoError(t, err, "the user obtains the registry")
		return reg
	}
	instance := registry.ServiceInstance{ID: "a", Service: "web", Address: "10.0.0.1:8443"}

	reg := obtain(t, operator)
	lease, err := reg.Register(operator, instance, time.Minute)
	require.NoError(t, err)
	got, _, err := reg.Resolve(operator, "web")
	require.NoError(t, err)
	require.Len(t, got, 1)
	watched, stop := context.WithCancel(operator)
	defer stop()
	_, err = reg.Watch(watched, "web", 0)
	require.NoError(t, err)
	_, err = reg.Renew(operator, lease)
	require.NoError(t, err)

	reg = obtain(t, registrar)
	for _, tc := range []struct {
		verb    string
		call    func() error
		refusal string
	}{
		{"register", func() error { _, err := reg.Register(registrar, instance, time.Minute); return err }, "cannot grant on lease"},
		{"resolve", func() error { _, _, err := reg.Resolve(registrar, "web"); return err }, "cannot range on mvcc"},
		{"watch", func() error { _, err := reg.Watch(registrar, "web", 0); return err }, "cannot watch on watch"},
		{"renew", func() error { _, err := reg.Renew(registrar, lease); return err }, "cannot exists on kv"},
		{"deregister", func() error { return reg.Deregister(registrar, lease) }, "cannot exists on kv"},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			err := tc.call()
			var denied *qrdbsdk.PermissionDeniedError
			require.ErrorAs(t, err, &denied, "the call is the user's own")
			require.ErrorContains(t, err, tc.refusal)
		})
	}

	require.NoError(t, reg.Deregister(operator, lease))
}
