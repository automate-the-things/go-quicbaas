//go:build mcp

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

package mcp

// publicTools lists tools that do not require authentication: the health
// probes (a probe must not need a token during exactly the states it
// reports). It is the set docs/mcp-server/user.md documents, and every entry
// must name a registered tool (TestMCPPermissions_PublicToolsExist). On the
// unified server these are the tools the module (pkg/apimodule
// MCPToolPermissions) declares with the identity-gated sentinel rather than
// a qrdb-canonical resource:action permission.
//
// Each addition publishes an unauthenticated capability: it is an
// access-control decision, not a convenience.
var publicTools = map[string]bool{
	// The login ceremony is not here. Siblings treat login as
	// pre-authentication (gRPC lists BeginLogin/FinishLogin among its public
	// methods, REST declares the login routes in authz_public_routes.go), but
	// on MCP both login tools stay refused: see the two login groups in
	// authz_qrdb_unmapped.go.
	//
	// qrdb-mirror health tool (Health.Check is exposed as qrdb_health — see
	// pkg/api/mcp/CLAUDE.md). Liveness/readiness stay quicbaas_*.
	"qrdb_health":        true,
	"quicbaas_liveness":  true,
	"quicbaas_readiness": true,
}

// IsPublicTool returns true if the tool does not require authentication.
func IsPublicTool(toolName string) bool {
	return publicTools[toolName]
}

// callerOwnedTools lists the tools that act on the caller's own sessions and
// on nothing else. A call needs an authenticated caller and no permission: the
// module (pkg/apimodule MCPToolPermissions) declares them with the
// identity-gated sentinel, so a call without an identity is refused. The tool
// is the authorization: it takes account and tenant from the validated caller
// and refuses every other account's session, and quicbaas_logout ends only the
// login of the token it is given. A tool that can reach another account does
// not belong here.
//
// The gRPC twin is callerOwnedMethods (pkg/api/grpc/authz_mapping.go); the
// REST routes are RouteAuthSession. A tool is in exactly one of publicTools,
// callerOwnedTools, the permission tables (authz_qrdb.go) and
// unmappedToolGroups (authz_qrdb_unmapped.go).
var callerOwnedTools = map[string]bool{
	"quicbaas_iam_session_get":           true,
	"quicbaas_iam_session_list":          true,
	"quicbaas_iam_session_revoke":        true,
	"quicbaas_iam_session_revoke_all":    true,
	"quicbaas_iam_session_revoke_others": true,
	"quicbaas_logout":                    true,
}

// IsCallerOwnedTool returns true if the tool acts only on the caller's own
// sessions: it requires authentication and no permission. It is not public.
func IsCallerOwnedTool(toolName string) bool {
	return callerOwnedTools[toolName]
}
