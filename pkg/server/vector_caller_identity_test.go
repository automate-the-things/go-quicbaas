//go:build !integration && vector

package server

import (
	"context"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// identityRecorder wraps the node's context binder -- the hook go-qrdb's
// embedded client runs on every call before it acts -- and records the
// identity each call arrives with, so a test can see which identity a call
// reached go-qrdb's client with. What it binds is the wrapped binder's.
type identityRecorder struct {
	mu       sync.Mutex
	subjects []string
	tenants  []string
}

func (r *identityRecorder) binder(inner serviceContextFunc) qrdbnode.NodeOption {
	return qrdbnode.WithContextBinder(func(ctx context.Context) (context.Context, error) {
		subject, tenant := "", ""
		if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil {
			subject, tenant = identity.Subject, identity.TenantID
		}
		r.mu.Lock()
		r.subjects = append(r.subjects, subject)
		r.tenants = append(r.tenants, tenant)
		r.mu.Unlock()
		return inner(ctx)
	})
}

// reset forgets every call recorded so far.
func (r *identityRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subjects, r.tenants = nil, nil
}

func (r *identityRecorder) seen() (subjects, tenants []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.subjects...), append([]string(nil), r.tenants...)
}

// TestStartVector_TenantUsersCallKeepsTheUsersIdentity drives a vector call
// (namespace info) through the client startVector installs, as a tenant
// user bound to that tenant, and asserts go-qrdb's client receives the user's
// identity rather than the platform's service principal.
func TestStartVector_TenantUsersCallKeepsTheUsersIdentity(t *testing.T) {
	srv := withTempServer(t)
	rec := &identityRecorder{}
	node := buildMemoryStandaloneNode(t,
		qrdbnode.WithServicePrincipal(quicbaasServicePrincipal),
		rec.binder(srv.bindServicePrincipalWhenAnonymous),
	)
	t.Cleanup(func() { require.NoError(t, node.Close()) })
	srv.setQRDBNode(node)
	srv.config.Vector.Enabled = true

	require.NoError(t, srv.startVector())
	require.NotNil(t, srv.vectorService)
	// startVector's own boot-time loads are anonymous platform work; only
	// the user's call below is under test.
	rec.reset()

	const tenantID = "tenant-a"
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject:  "alice",
		TenantID: tenantID,
	})
	ctx = tenantctx.WithTenant(ctx, tenantID)

	// The outcome of the call is go-qrdb's to decide; the identity it
	// decides for is what this test pins.
	_, _ = srv.vectorService.GetNamespaceInfo(ctx, &service.GetNamespaceInfoRequest{Namespace: "docs"})

	subjects, tenants := rec.seen()
	require.NotEmpty(t, subjects, "the vector call never reached go-qrdb's client")
	for i, subject := range subjects {
		require.Equal(t, "alice", subject,
			"a tenant user's vector call reached go-qrdb's client as another identity")
		require.Equal(t, tenantID, tenants[i])
	}
}
