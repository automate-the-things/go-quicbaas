package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// servicesServiceName is the gRPC name ServicesService registers under.
const servicesServiceName = "quicbaas.services.v1.ServicesService"

// standaloneResolverServer is a server over a standalone qrdb node, wired as
// startService wires it, so servicePlaneResolver builds the plane on the
// platform shard.
func standaloneResolverServer(t *testing.T) *Server {
	t.Helper()
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)
	srv.config.IAM.SPIFFETrustDomain = "svc.example.test"
	srv.iamReady.Store(true)
	return srv
}

func TestServicePlaneResolver_BuildsThePlaneOnceOnTheStandaloneNode(t *testing.T) {
	srv := standaloneResolverServer(t)
	srv.xkmsCA = xkmsca.New(t, "service plane resolver "+t.Name())
	srv.secretsManager = &secrets.Manager{}
	srv.iamComponents = &iamComponents{identityStore: &iam.IdentityStore{}}
	withServiceACME(srv, &stubACMEService{ca: srv.xkmsCA})
	rt := serviceplanetest.NewRuntime(t)
	resolve := srv.servicePlaneResolver(service.ServicePlaneRuntime{Verifier: rt.Verifier, Launcher: rt.Launcher})
	ctx := context.Background()

	plane, err := resolve(ctx)
	require.NoError(t, err)
	require.NotNil(t, plane)
	again, err := resolve(ctx)
	require.NoError(t, err)
	require.Same(t, plane, again, "the resolver builds the plane once")

	// Recovery over the built plane finds nothing to settle or renew.
	srv.recoverServicePlane(ctx, resolve)

	// The node's own launcher reports readiness to the plane it serves.
	l := testLauncher(t, &fakeServiceContainers{})
	l.probes = &serviceProbes{node: l.node, engineFor: l.engineFor}
	plane, err = srv.servicePlaneResolver(service.ServicePlaneRuntime{Verifier: rt.Verifier, Launcher: l})(ctx)
	require.NoError(t, err)
	require.Same(t, plane, l.probes.attached())
}

func TestServicePlaneRecovery_StartTwiceThenStop(t *testing.T) {
	srv := grantsTestServer(t)
	var calls atomic.Int32
	resolve := func(context.Context) (*serviceplane.Plane, error) {
		calls.Add(1)
		return nil, errServicePlaneStore
	}
	srv.startServicePlaneRecovery(resolve)
	first := srv.servicePlaneRecovery
	require.NotNil(t, first)
	// A second start stops the first loop before it starts its own.
	srv.startServicePlaneRecovery(resolve)
	require.NotSame(t, first, srv.servicePlaneRecovery)
	select {
	case <-first.done:
	default:
		t.Fatal("the first recovery loop still runs after a second start")
	}
	srv.stopServicePlaneRecovery()
	require.Nil(t, srv.servicePlaneRecovery)
	srv.stopServicePlaneRecovery() // a stopped loop stops again as a no-op
}

func TestRegisterServicesService(t *testing.T) {
	srv := grantsTestServer(t)
	gs := ggrpc.NewServer()
	t.Cleanup(gs.Stop)
	srv.registerServicesService(gs)
	require.NotContains(t, gs.GetServiceInfo(), servicesServiceName, "no QuicBaaS service, no registration")

	srv.quicBaaSService = mocks.NewMockQuicBaaS()
	srv.registerServicesService(gs)
	require.Contains(t, gs.GetServiceInfo(), servicesServiceName)
}

func TestServicePlaneResolver_GrantsNotReadyBuildsNoPlane(t *testing.T) {
	srv := standaloneResolverServer(t)
	rt := serviceplanetest.NewRuntime(t)
	resolve := srv.servicePlaneResolver(service.ServicePlaneRuntime{Verifier: rt.Verifier, Launcher: rt.Launcher})

	_, err := resolve(context.Background())
	require.True(t, errors.Is(err, errServicePlaneGrants), "err = %v, want errServicePlaneGrants", err)
	// Recovery logs nothing for a plane that is not ready yet and returns.
	srv.recoverServicePlane(context.Background(), resolve)
}
