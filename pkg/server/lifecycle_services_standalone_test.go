package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/registry"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// TestServicePlaneGrants_StandaloneNodeBuildsTheFiveGrants proves the
// default single-node deployment builds the deploy grants over its own
// standalone qrdb node, which has no raft lease plane.
func TestServicePlaneGrants_StandaloneNodeBuildsTheFiveGrants(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { _ = node.Close() })
	srv := grantsTestServer(t)
	srv.xkmsCA = xkmsca.New(t, "service plane grants "+t.Name())
	srv.secretsManager = &secrets.Manager{}
	srv.iamComponents = &iamComponents{identityStore: &iam.IdentityStore{}}
	withServiceACME(srv, &stubACMEService{ca: srv.xkmsCA})

	got, err := srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, node.Client())
	require.NoError(t, err)
	require.Len(t, got, len(serviceplane.GrantKinds))
}

// TestServicePlaneGrants_StandaloneRegistryRegistersNames drives the registry
// the grants use on a standalone node: a name registers, resolves, renews and
// deregisters, and another tenant never sees it.
func TestServicePlaneGrants_StandaloneRegistryRegistersNames(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { _ = node.Close() })
	ctx := context.Background()
	reg, err := servicePlaneRegistry(ctx, node.Client())
	require.NoError(t, err)

	acme := tenantctx.WithTenant(ctx, "acme")
	lease, err := reg.Register(acme, registry.ServiceInstance{ID: "a", Service: "web", Address: "10.0.0.1:8443"}, time.Minute)
	require.NoError(t, err)
	require.Positive(t, lease)

	got, _, err := reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "10.0.0.1:8443", got[0].Address)

	other, _, err := reg.Resolve(tenantctx.WithTenant(ctx, "globex"), "web")
	require.NoError(t, err)
	require.Empty(t, other, "another tenant resolves none of acme's names")

	_, err = reg.Renew(acme, lease)
	require.NoError(t, err)
	_, err = reg.Renew(tenantctx.WithTenant(ctx, "globex"), lease)
	require.Error(t, err, "another tenant cannot renew acme's lease")

	require.NoError(t, reg.Deregister(acme, lease))
	got, _, err = reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Empty(t, got)

	_, err = newStandaloneLeaseBackend(node.Client().KV()).WatchPrefix(acme, "web", 0)
	var raftErr *registry.RegistryRequiresRaftError
	require.True(t, errors.As(err, &raftErr), "watch has no standalone plane: %v", err)
}

// TestServicePlaneGrants_StandaloneLeaseExpires proves an unrenewed name
// stops resolving at its deadline and a renewal before it keeps the name.
func TestServicePlaneGrants_StandaloneLeaseExpires(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { _ = node.Close() })
	now := time.Unix(1_000_000, 0)
	b := newStandaloneLeaseBackend(node.Client().KV())
	b.now = func() time.Time { return now }
	reg := registry.New(b)
	acme := tenantctx.WithTenant(context.Background(), "acme")

	lease, err := reg.Register(acme, registry.ServiceInstance{ID: "a", Service: "web", Address: "10.0.0.1:8443"}, time.Minute)
	require.NoError(t, err)

	now = now.Add(50 * time.Second)
	_, err = reg.Renew(acme, lease)
	require.NoError(t, err)
	now = now.Add(50 * time.Second)
	got, _, err := reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, got, 1, "a renewed name outlives its first deadline")

	now = now.Add(61 * time.Second)
	got, _, err = reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Empty(t, got, "an expired name does not resolve")
	_, err = b.KeepAlive(acme, lease)
	var gone *StandaloneLeaseNotFoundError
	require.True(t, errors.As(err, &gone), "an expired lease cannot be kept alive: %v", err)
}
