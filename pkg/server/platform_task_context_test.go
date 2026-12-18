package server

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// platformTaskBinders holds, per test, the service-context binder of the
// embedded node the test built (rememberPlatformTask). A test whose calls are
// platform work -- the store's own task under test -- takes its context from
// platformTaskContext, so the calls carry the service principal's identity
// exactly as the platform task binds it, and never run anonymously.
var platformTaskBinders sync.Map // *testing.T -> serviceContextFunc

// rememberPlatformTask records srv's node binder for t.
func rememberPlatformTask(t *testing.T, srv *Server) {
	t.Helper()
	bind := nodeServiceContext(srv.getQRDBNode())
	require.NotNil(t, bind, "the embedded node must name a service principal")
	platformTaskBinders.Store(t, bind)
	t.Cleanup(func() { platformTaskBinders.Delete(t) })
}

// platformTaskBinder returns the binder of the node t built, for a platform
// task the test constructs itself (the vector service's boot load).
func platformTaskBinder(t *testing.T) func(context.Context) (context.Context, error) {
	t.Helper()
	v, ok := platformTaskBinders.Load(t)
	require.True(t, ok, "the test built no embedded node to bind the service principal of")
	return v.(serviceContextFunc)
}

// platformTaskContext returns a system-tenant context carrying the service
// principal of the node t built: the identity of the platform task under
// test.
func platformTaskContext(t *testing.T) context.Context {
	t.Helper()
	v, ok := platformTaskBinders.Load(t)
	require.True(t, ok, "the test built no embedded node to bind the service principal of")
	ctx, err := v.(serviceContextFunc)(tenantctx.WithSystem(context.Background()))
	require.NoError(t, err)
	return ctx
}
