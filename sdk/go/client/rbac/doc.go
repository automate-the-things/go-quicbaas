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

// Package rbac provides the RBAC (Role-Based Access Control) client for the QuicBaaS SDK.
//
// The RBAC client creates, deletes and lists roles, and assigns them to and
// revokes them from existing users. It does not manage users themselves: they
// are administered through Client.Identity().IAM().User().
//
// # Basic Usage
//
//	client := rbac.NewClient(transport)
//
//	// List the roles
//	listResp, err := client.ListRoles(ctx, &rbac.ListRolesRequest{})
//
// # Role Management
//
// The RBAC client supports creating and managing roles with permissions:
//
//	// Create a role
//	roleResp, err := client.CreateRole(ctx, &rbac.CreateRoleRequest{
//	    RoleName:    "readonly",
//	    Permissions: []string{"kv:read", "cluster:status"},
//	})
//
//	// Assign a role to a user
//	assignResp, err := client.AssignRole(ctx, &rbac.AssignRoleRequest{
//	    Username: "alice",
//	    RoleName: "readonly",
//	})
//
//	// Revoke a role from a user
//	revokeResp, err := client.RevokeRole(ctx, &rbac.RevokeRoleRequest{
//	    Username: "alice",
//	    RoleName: "readonly",
//	})
//
// # Available Operations
//
// Role management:
//   - CreateRole: Create a new role with permissions
//   - DeleteRole: Remove a role from the system
//   - ListRoles: List roles; the MCP transport refuses a limit or an offset
//
// Role assignment:
//   - AssignRole: Assign a role to a user
//   - RevokeRole: Revoke a role from a user
package rbac
