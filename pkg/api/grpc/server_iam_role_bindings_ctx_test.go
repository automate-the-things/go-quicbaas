package grpc

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// rbCallerContext is an authenticated caller of tenantID, as the unified
// module hands it to the handler: the role-binding writes recheck the
// caller's stored grant, so the caller must carry an identity.
func rbCallerContext(tenantID string) context.Context {
	ctx := qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), tenantID),
		&qrdbsdk.Identity{Subject: "alice", TenantID: tenantID, ScopePermissions: []string{"users:*", "roles:*"}})
	return auth.ContextWithIdentitySubject(ctx)
}
