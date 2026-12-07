//go:build mcp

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

package server

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
)

// mcpCallerGrantAuthorizer is the qrdbsdk.Authorizer the MCP server decides
// further caller permissions with (roles:assign for deleting a provider that
// still has links). It delegates to the embedded qrdb node's authorizer, the
// same one REST uses, and is built under the mcp tag alone so an MCP build
// does not need REST.
//
// The authorizer is resolved per call because the node is built later in the
// lifecycle than the MCP server. Until it exists the decision fails closed
// with mcpapi.CallerGrantAuthorizerUnavailableError.
type mcpCallerGrantAuthorizer struct {
	server *Server
}

// Compile-time interface check.
var _ qrdbsdk.Authorizer = (*mcpCallerGrantAuthorizer)(nil)

// Authorize implements qrdbsdk.Authorizer; the identity, resource, action and
// the tenant bound to ctx are passed through verbatim.
func (a *mcpCallerGrantAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	authz := a.server.capturedNodeAuthorizer()
	if authz == nil {
		return &mcpapi.CallerGrantAuthorizerUnavailableError{Reason: "qrdb node authorizer is not yet available"}
	}
	return authz.Authorize(ctx, identity, resource, action)
}
