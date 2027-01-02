// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package server

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
)

// overwriteNodeAuthorizer answers each decision with err and counts them.
type overwriteNodeAuthorizer struct {
	calls int
	err   error
}

func (a *overwriteNodeAuthorizer) Authorize(context.Context, *qrdbsdk.Identity, string, string) error {
	a.calls++
	return a.err
}

func TestObjectOverwriteAuthorizer(t *testing.T) {
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")
	serverWith := func(node qrdbsdk.Authorizer) *Server {
		s := &Server{}
		s.nodeAuthorizer.Store(&node)
		return s
	}
	token := func(scopes ...string) *qrdbsdk.Identity {
		return auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "app", TenantID: "acme",
			Roles: []string{"operator"}, ScopePermissions: scopes}, 0)
	}

	t.Run("fails closed before the node is up", func(t *testing.T) {
		err := (&objectOverwriteAuthorizer{server: &Server{}}).Authorize(ctx, token("objstore:delete"), "objstore", "delete")
		var unavailable *QRDBNodeClientUnavailableError
		require.ErrorAs(t, err, &unavailable)
	})
	t.Run("a token is held to its scope", func(t *testing.T) {
		for _, identity := range []*qrdbsdk.Identity{token("objstore:put"), token()} {
			node := &overwriteNodeAuthorizer{}
			err := (&objectOverwriteAuthorizer{server: serverWith(node)}).Authorize(ctx, identity, "objstore", "delete")
			assert.True(t, isQRDBDenial(err), "the refusal is go-qrdb's typed denial: %v", err)
			assert.Zero(t, node.calls)
		}
	})
	t.Run("the node decides what the scope allows", func(t *testing.T) {
		node := &overwriteNodeAuthorizer{}
		authz := &objectOverwriteAuthorizer{server: serverWith(node)}
		require.NoError(t, authz.Authorize(ctx, token("objstore:delete"), "objstore", "delete"))
		node.err = &qrdbsdk.PermissionDeniedError{}
		assert.True(t, isQRDBDenial(authz.Authorize(ctx, token("objstore:delete"), "objstore", "delete")))
		assert.Equal(t, 2, node.calls)
	})
	t.Run("a certificate identity has no scope list", func(t *testing.T) {
		node := &overwriteNodeAuthorizer{}
		identity := &qrdbsdk.Identity{Subject: "node-1", TenantID: "acme", Roles: []string{"operator"}}
		require.NoError(t, (&objectOverwriteAuthorizer{server: serverWith(node)}).Authorize(ctx, identity, "objstore", "delete"))
		assert.Equal(t, 1, node.calls)
	})
}
