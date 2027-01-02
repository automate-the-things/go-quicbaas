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

package apimodule

import (
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// init registers this build's MCP-tool permission contribution
// (module_grants.go's mcpToolContributor) so registerRoleGrants derives from
// the full MCP tool table whenever the mcp tag is compiled in. It reads the
// map the module declares to the unified server (MCPToolPermissions), so the
// grants cannot drift from what is enforced, and leaves out the
// identity-gated sentinel public and caller-owned tools carry: it is no
// permission a role can hold.
func init() {
	mcpToolContributor = func(set map[string]struct{}) {
		for _, perm := range (&Module{}).MCPToolPermissions() {
			if perm != qrdbsdk.PermissionIdentityGated {
				set[string(perm)] = struct{}{}
			}
		}
	}
}
