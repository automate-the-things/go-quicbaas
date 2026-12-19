//go:build !integration

package server

import (
	"context"
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/registry"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// noRaftTransport is a qrdb transport whose node reports go-qrdb's standalone
// capabilities: no lease, MVCC or watch plane. Every other call panics, so a
// test proves the plane refuses before it reaches any of them.
type noRaftTransport struct {
	qrdbtransport.Transport
	qrdbtransport.AdminClient
}

func (noRaftTransport) Capabilities(context.Context) (*qrdbtransport.CapabilitiesResponse, error) {
	return &qrdbtransport.CapabilitiesResponse{Mode: "standalone", KV: true}, nil
}

func noRaftClient(t *testing.T) *qrdbsdk.Client {
	t.Helper()
	c, err := qrdbsdk.NewClient(noRaftTransport{})
	require.NoError(t, err)
	return c
}

func grantsReadyServer(t *testing.T) *Server {
	t.Helper()
	srv := grantsTestServer(t)
	srv.xkmsCA = xkmsca.New(t, "service plane grants "+t.Name())
	srv.secretsManager = &secrets.Manager{}
	srv.iamComponents = &iamComponents{identityStore: &iam.IdentityStore{}}
	withServiceACME(srv, &stubACMEService{ca: srv.xkmsCA})
	return srv
}

// TestServicePlaneGrants_StandaloneNodeBuildsTheFiveGrants proves the
// default single-node deployment builds the deploy grants over its own
// qrdb node, whose lease, MVCC and watch planes go-qrdb serves.
func TestServicePlaneGrants_StandaloneNodeBuildsTheFiveGrants(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { _ = node.Close() })
	srv := grantsReadyServer(t)

	got, err := srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, node.Client())
	require.NoError(t, err)
	require.Len(t, got, len(serviceplane.GrantKinds))
}

// TestServicePlaneGrants_StandaloneRegistryRegistersNames drives the registry
// the grants use on a single node: a name registers, resolves, renews and
// deregisters on go-qrdb's leases, and another tenant never sees it.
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
}

// TestServicePlaneGrants_NoRaftNodeRefusesTheRegistry proves a node without
// go-qrdb's lease plane gets no registry: the plane fails closed with a typed
// error that says it needs raft and keeps go-qrdb's refusal as its cause.
func TestServicePlaneGrants_NoRaftNodeRefusesTheRegistry(t *testing.T) {
	reg, err := servicePlaneRegistry(context.Background(), noRaftClient(t))
	require.Nil(t, reg)
	var needsRaft *ServicePlaneRequiresRaftError
	require.True(t, errors.As(err, &needsRaft), "the registry refuses: %v", err)
	require.Contains(t, err.Error(), "raft")
	var raftErr *registry.RegistryRequiresRaftError
	require.True(t, errors.As(err, &raftErr), "go-qrdb's refusal is the cause: %v", err)
}

// TestServicePlaneGrants_NoRaftNodeRefusesTheGrants proves the deploy grants
// refuse on such a node rather than fall back to a lease copy.
func TestServicePlaneGrants_NoRaftNodeRefusesTheGrants(t *testing.T) {
	srv := grantsReadyServer(t)

	got, err := srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, noRaftClient(t))
	require.Nil(t, got)
	var needsRaft *ServicePlaneRequiresRaftError
	require.True(t, errors.As(err, &needsRaft), "the grants refuse: %v", err)
}
