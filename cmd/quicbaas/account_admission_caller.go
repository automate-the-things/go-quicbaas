// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package main

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// admissionScope is the permission the turn admission commands need.
const admissionScope = "agent_accounts:delete"

// admissionCallerContext returns ctx with the caller of the turn admission
// commands. Over the network the server reads the caller from the request, so
// ctx is returned as it is. The embedded transport carries no credential: the
// stored session token is verified by the embedded node as it verifies a
// network bearer, and the identity it proves is the caller. Without a stored
// token ctx stays without a caller and the service refuses the call; a token
// that does not verify is an error, and so is one whose scopes do not cover
// the commands, which the network refuses at its gate. The service then
// decides on the user's current roles.
func admissionCallerContext(ctx context.Context) (context.Context, error) {
	if selected, _ := selectTransport(); selected != "embedded" {
		return ctx, nil
	}
	token := loadStoredAuthToken()
	if token == "" {
		return ctx, nil
	}
	node, err := getOrCreateEmbeddedServer()
	if err != nil {
		return nil, err
	}
	identity, err := node.server.VerifyPlatformBearer(ctx, token)
	if err != nil {
		return nil, err
	}
	scopes := &platformtoken.AuthorizedContext{Scopes: identity.ScopePermissions}
	if err := scopes.RequireScope(admissionScope); err != nil {
		return nil, err
	}
	return qrdbsdk.WithIdentity(ctx, identity), nil
}
