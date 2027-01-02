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

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"sort"
	"strconv"
	"strings"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// iamServiceAccessor is the interface for accessing the IAM service from QuicBaaS.
// The IAM() method is only available when built with the "iam" build tag.
type iamServiceAccessor interface {
	IAM() service.IAMService
}

// getIAMService retrieves the IAM service from the QuicBaaS service.
// It returns an error if the service doesn't support IAM or if IAM is not configured.
func (r *ToolRegistry) getIAMService() (service.IAMService, error) {
	accessor, ok := r.service.(iamServiceAccessor)
	if !ok {
		return nil, api.NewServiceUnavailableError("IAM")
	}
	iamSvc := accessor.IAM()
	if iamSvc == nil {
		return nil, api.NewServiceNotConfiguredError("IAM")
	}
	return iamSvc, nil
}

func (r *ToolRegistry) registerIAMTools() {
	// Register all IAM subsystem tools
	r.registerTenantTools()
	r.registerUserTools()
	r.registerUserRoleBindingTools()
	r.registerRoleTools()
	r.registerPolicyTools()
	r.registerAppTools()
	r.registerMFATools()
	r.registerIAMWebAuthnTools()
	r.registerPEPTools()
	// Register delegated administration and GDPR tools
	r.registerAdminTools()
	r.registerGDPRTools()
	// Register federation and identity tools
	r.registerFederationTools()
	r.registerIdentityTools()
	// Register session management tools
	r.registerSessionTools()
	// Register audit tools
	r.registerAuditTools()
}

// =============================================================================
// Tenant Tools
// =============================================================================

func (r *ToolRegistry) registerTenantTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_tenant_create",
		Description: "Create a new IAM tenant with optional settings and quotas",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID (optional, auto-generated if not provided)",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Human-readable tenant name",
				},
				"settings": map[string]interface{}{
					"type":        "object",
					"description": "Tenant-specific configuration settings",
				},
				"quotas": map[string]interface{}{
					"type":        "object",
					"description": "Resource limits for this tenant",
				},
				"isolation_type": map[string]interface{}{
					"type":        "string",
					"description": "Engine isolation strategy: prefix (default), barrier, volume, or raft. Only settable at creation.",
				},
				"engine_quotas": map[string]interface{}{
					"type":        "object",
					"description": "Engine-level resource limits (max_databases, max_keys, max_storage_bytes, ...) applied at creation",
				},
				"engine_entitlements": map[string]interface{}{
					"type":        "object",
					"description": "Engine-level feature entitlements (isolation tiers, dedicated storage, WAL features) applied at creation",
				},
			},
			"required": []string{"name"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_tenant_get",
		Description: "Retrieve a tenant by ID",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant identifier",
				},
			},
			"required": []string{"id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_tenant_update",
		Description: "Update an existing tenant",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant identifier",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Updated tenant name",
				},
				"display_name": map[string]interface{}{
					"type":        "string",
					"description": "Updated human-readable tenant label (stored in settings.display_name)",
				},
				"settings": map[string]interface{}{
					"type":        "object",
					"description": "Updated tenant settings",
				},
				"quotas": map[string]interface{}{
					"type":        "object",
					"description": "Updated resource limits",
				},
			},
			"required": []string{"id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_tenant_delete",
		Description: "Delete a tenant and all its resources",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant identifier",
				},
			},
			"required": []string{"id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_tenant_provision",
		Description: "Provision a tenant and its first admin (sysadmin onboarding when public registration is off)",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant identifier",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Tenant display name",
				},
				"isolation_type": map[string]interface{}{
					"type":        "string",
					"description": "Tenant isolation type (defaults to barrier)",
				},
				"admin_username": map[string]interface{}{
					"type":        "string",
					"description": "Username of the first tenant admin",
				},
				"admin_enrollment": map[string]interface{}{
					"type":        "string",
					"description": "How the first admin enrolls: cert or invite",
				},
				"admin_csr_pem": map[string]interface{}{
					"type":        "string",
					"description": "PEM-encoded admin CSR, required for cert enrollment",
				},
				"invite_expiry_hours": map[string]interface{}{
					"type":        "integer",
					"description": "Lifetime of the admin invite token in hours",
				},
			},
			"required": []string{"tenant_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_tenant_list",
		Description: "List all tenants with pagination and filtering",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum number of results",
					"default":     100,
				},
				"offset": map[string]interface{}{
					"type":        "integer",
					"description": "Number of results to skip",
					"default":     0,
				},
				"filter": map[string]interface{}{
					"type":        "object",
					"description": "Filter by tenant fields",
				},
			},
		},
	})
}

// =============================================================================
// User Tools
// =============================================================================

func (r *ToolRegistry) registerUserTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_create",
		Description: "Create a new user in a tenant",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"email": map[string]interface{}{
					"type":        "string",
					"description": "User email address (unique within tenant)",
				},
				"username": map[string]interface{}{
					"type":        "string",
					"description": "Tenant-unique handle: 3-64 characters of letters, digits, dash or underscore. Distinct from the display name; derived from the email when omitted.",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "User display name",
				},
				"roles": map[string]interface{}{
					"type":        "array",
					"description": "Role IDs to assign; at least one. An account with no role is permitted nothing, so a create that names none is refused.",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"attributes": map[string]interface{}{
					"type":                 "object",
					"description":          "Custom user attributes. Values must be strings.",
					"additionalProperties": map[string]interface{}{"type": "string"},
				},
				"auth_methods": map[string]interface{}{
					"type":        "array",
					"description": "Credential kinds the account may present. Defaults to [\"webauthn\"].",
					"items":       map[string]interface{}{"type": "string", "enum": []string{"webauthn", "piv"}},
				},
				"lifecycle": map[string]interface{}{
					"type":        "string",
					"description": "State to create in. Suspended and locked describe something that HAPPENS to an account and cannot be asserted at creation.",
					"enum":        []string{"pending", "active", "disabled"},
				},
				"invite_expiry_hours": map[string]interface{}{
					"type":        "integer",
					"description": "Lifetime of a pending user's activation invite in hours. Defaults to 24; capped at 168.",
				},
			},
			"required": []string{"tenant_id", "email", "name", "roles"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_get",
		Description: "Retrieve a user by ID",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_update",
		Description: "Update an existing user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
				"email": map[string]interface{}{
					"type":        "string",
					"description": "Updated email address",
				},
				"username": map[string]interface{}{
					"type":        "string",
					"description": "Updated tenant-unique handle. Applied independently of the display name.",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Updated display name",
				},
				"roles": map[string]interface{}{
					"type":  "array",
					"items": map[string]interface{}{"type": "string"},
				},
				"attributes": map[string]interface{}{
					"type":                 "object",
					"description":          "Custom user attributes. Values must be strings.",
					"additionalProperties": map[string]interface{}{"type": "string"},
				},
				"lifecycle": map[string]interface{}{
					"type":        "string",
					"description": "Account state: pending, active, suspended, locked or disabled. `deleting` is claimed by the deletion workflow and is refused here — delete the user instead.",
					"enum":        []string{"pending", "active", "suspended", "locked", "disabled"},
				},
				"auth_methods": map[string]interface{}{
					"type":        "array",
					"description": "Credential kinds the account may present.",
					"items":       map[string]interface{}{"type": "string", "enum": []string{"webauthn", "piv"}},
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_delete",
		Description: "Delete a user from a tenant",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_list",
		Description: "List all users in a tenant with pagination",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"limit": map[string]interface{}{
					"type":    "integer",
					"default": 100,
				},
				"offset": map[string]interface{}{
					"type":    "integer",
					"default": 0,
				},
				"filter": map[string]interface{}{
					"type": "object",
				},
			},
			"required": []string{"tenant_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_assign_role",
		Description: "Assign a role to a user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
				"role_id": map[string]interface{}{
					"type":        "string",
					"description": "Role identifier",
				},
			},
			"required": []string{"tenant_id", "user_id", "role_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_revoke_role",
		Description: "Revoke a role from a user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
				"role_id": map[string]interface{}{
					"type":        "string",
					"description": "Role identifier",
				},
			},
			"required": []string{"tenant_id", "user_id", "role_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_approve",
		Description: "Approve a pending self-registered user, moving it to the active lifecycle state",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_reject",
		Description: "Reject a pending self-registered user, moving it to the disabled lifecycle state",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
				"reason": map[string]interface{}{
					"type":        "string",
					"description": "Optional reason for the rejection; it is not stored",
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})
}

// =============================================================================
// Role Tools
// =============================================================================

func (r *ToolRegistry) registerRoleTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_role_create",
		Description: "Create a new role in a tenant",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Role display name",
				},
				"description": map[string]interface{}{
					"type":        "string",
					"description": "Role purpose description",
				},
				"permissions": map[string]interface{}{
					"type":        "array",
					"description": "List of permission strings",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
			},
			"required": []string{"tenant_id", "name"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_role_get",
		Description: "Retrieve a role by ID",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"role_id": map[string]interface{}{
					"type":        "string",
					"description": "Role identifier",
				},
			},
			"required": []string{"tenant_id", "role_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_role_update",
		Description: "Update an existing role",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"role_id": map[string]interface{}{
					"type":        "string",
					"description": "Role identifier",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Updated role name",
				},
				"description": map[string]interface{}{
					"type":        "string",
					"description": "Updated description",
				},
				"permissions": map[string]interface{}{
					"type":  "array",
					"items": map[string]interface{}{"type": "string"},
				},
			},
			"required": []string{"tenant_id", "role_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_role_delete",
		Description: "Delete a role from a tenant",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"role_id": map[string]interface{}{
					"type":        "string",
					"description": "Role identifier",
				},
			},
			"required": []string{"tenant_id", "role_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name: "quicbaas_iam_role_reconcile",
		Description: "Converge a tenant's built-in roles onto the running build's definitions: " +
			"adds the verbs the build now grants, removes the ones it no longer grants, and " +
			"leaves custom roles alone. Idempotent — a converged tenant reports no changed " +
			"roles. This is the only path that can re-permission a built-in role, because " +
			"qrdb refuses an ordinary update on a system role.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant whose built-in roles are reconciled",
				},
			},
			"required": []string{"tenant_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_role_list",
		Description: "List all roles in a tenant with pagination",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"limit": map[string]interface{}{
					"type":    "integer",
					"default": 100,
				},
				"offset": map[string]interface{}{
					"type":    "integer",
					"default": 0,
				},
				"filter": map[string]interface{}{
					"type": "object",
				},
			},
			"required": []string{"tenant_id"},
		},
	})
}

// =============================================================================
// Policy Tools
// =============================================================================

func (r *ToolRegistry) registerPolicyTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_policy_create",
		Description: "Create a new policy in a tenant",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"policy": map[string]interface{}{
					"type":        "object",
					"description": "Policy document {apiVersion, kind, metadata, spec}, or {name, description, labels, priority} with either spec_yaml or rules. Each rule has name, effect (allow or deny), priority, actions, resources, and the conditions when and unless, lists of {expression}",
				},
			},
			"required": []string{"tenant_id", "policy"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_policy_get",
		Description: "Retrieve a policy by name",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Policy name",
				},
			},
			"required": []string{"tenant_id", "name"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_policy_update",
		Description: "Update an existing policy",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Policy name",
				},
				"policy": map[string]interface{}{
					"type":        "object",
					"description": "Updated policy document",
				},
			},
			"required": []string{"tenant_id", "name", "policy"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_policy_delete",
		Description: "Delete a policy from a tenant",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Policy name",
				},
			},
			"required": []string{"tenant_id", "name"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_policy_list",
		Description: "List all policies in a tenant with pagination",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"limit": map[string]interface{}{
					"type":    "integer",
					"default": 100,
				},
				"offset": map[string]interface{}{
					"type":    "integer",
					"default": 0,
				},
				"filter": map[string]interface{}{
					"type": "object",
				},
			},
			"required": []string{"tenant_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_policy_test",
		Description: "Test a policy against an authorization check",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"policy": map[string]interface{}{
					"type":        "object",
					"description": "Policy document to test",
				},
				"check": map[string]interface{}{
					"type":        "object",
					"description": "Authorization check request",
					"properties": map[string]interface{}{
						"principal": map[string]interface{}{"type": "string"},
						"action":    map[string]interface{}{"type": "string"},
						"resource":  map[string]interface{}{"type": "string"},
						"context":   map[string]interface{}{"type": "object"},
					},
					"required": []string{"principal", "action", "resource"},
				},
			},
			"required": []string{"policy", "check"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_policy_validate",
		Description: "Validate a policy document without storing it",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Name the policy will be stored under; when set, the document's name must match it",
				},
				"policy": map[string]interface{}{
					"type":        "object",
					"description": "Policy document to validate",
				},
			},
			"required": []string{"policy"},
		},
	})
}

// =============================================================================
// Application Tools
// =============================================================================

func (r *ToolRegistry) registerAppTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_app_register",
		Description: "Register a new OAuth2 application",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Application display name",
				},
				"redirect_uris": map[string]interface{}{
					"type":        "array",
					"description": "Allowed OAuth redirect URIs",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"grant_types": map[string]interface{}{
					"type":        "array",
					"description": "Allowed OAuth grant types",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"response_types": map[string]interface{}{
					"type":        "array",
					"description": "Allowed OAuth response types",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"resource_prefix": map[string]interface{}{
					"type":        "string",
					"description": "Resource namespace for this application",
				},
				"token_endpoint_auth_method": map[string]interface{}{
					"type":        "string",
					"description": "RFC 7591 client authentication method; omitted registers client_secret_basic",
				},
				"jwks_uri": map[string]interface{}{
					"type":        "string",
					"description": "https address of the JWK Set with the certificates of a self_signed_tls_client_auth client; never together with jwks",
				},
				"jwks": map[string]interface{}{
					"type":        "string",
					"description": "JWK Set (JSON) with the certificates of a self_signed_tls_client_auth client, each key with its certificate in x5c",
				},
			},
			"required": []string{"tenant_id", "name", "redirect_uris", "grant_types", "response_types"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_app_get",
		Description: "Retrieve an application by client ID",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"client_id": map[string]interface{}{
					"type":        "string",
					"description": "OAuth client identifier",
				},
			},
			"required": []string{"client_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_app_update",
		Description: "Update an existing application",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"client_id": map[string]interface{}{
					"type":        "string",
					"description": "OAuth client identifier",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Updated application name",
				},
				"redirect_uris": map[string]interface{}{
					"type":  "array",
					"items": map[string]interface{}{"type": "string"},
				},
				"grant_types": map[string]interface{}{
					"type":  "array",
					"items": map[string]interface{}{"type": "string"},
				},
				"response_types": map[string]interface{}{
					"type":  "array",
					"items": map[string]interface{}{"type": "string"},
				},
				"resource_prefix": map[string]interface{}{
					"type": "string",
				},
				"default_audience": map[string]interface{}{"type": "string"},
				"scopes": map[string]interface{}{
					"type":        "array",
					"items":       map[string]interface{}{"type": "string"},
					"description": "Permission set granted to the application",
				},
				"token_endpoint_auth_method": map[string]interface{}{"type": "string"},
				"mtls_cert_thumbprint": map[string]interface{}{
					"type":        "string",
					"description": "base64url SHA-256 thumbprint that re-binds the pinned RFC 8705 certificate; refused when a jwks or jwks_uri is registered",
				},
				"jwks_uri": map[string]interface{}{
					"type":        "string",
					"description": "https address that replaces the registered client certificates",
				},
				"jwks": map[string]interface{}{
					"type":        "string",
					"description": "JWK Set (JSON) that replaces the registered client certificates",
				},
				// The application does not store the properties below; an update
				// that sets any of them is refused as invalid input.
				"pkce_required": map[string]interface{}{"type": "boolean"},
				"description":   map[string]interface{}{"type": "string"},
				"post_logout_redirect_uris": map[string]interface{}{
					"type":  "array",
					"items": map[string]interface{}{"type": "string"},
				},
				"contacts": map[string]interface{}{
					"type":  "array",
					"items": map[string]interface{}{"type": "string"},
				},
				"logo_uri":          map[string]interface{}{"type": "string"},
				"policy_uri":        map[string]interface{}{"type": "string"},
				"tos_uri":           map[string]interface{}{"type": "string"},
				"access_token_ttl":  map[string]interface{}{"type": "integer", "description": "Nanoseconds"},
				"refresh_token_ttl": map[string]interface{}{"type": "integer", "description": "Nanoseconds"},
				"id_token_ttl":      map[string]interface{}{"type": "integer", "description": "Nanoseconds"},
				"metadata": map[string]interface{}{
					"type":                 "object",
					"additionalProperties": map[string]interface{}{"type": "string"},
				},
				"enabled": map[string]interface{}{"type": "boolean"},
			},
			"required": []string{"client_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_app_delete",
		Description: "Delete an application",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"client_id": map[string]interface{}{
					"type":        "string",
					"description": "OAuth client identifier",
				},
			},
			"required": []string{"client_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_app_list",
		Description: "List all applications in a tenant with pagination",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"limit": map[string]interface{}{
					"type":    "integer",
					"default": 100,
				},
				"offset": map[string]interface{}{
					"type":    "integer",
					"default": 0,
				},
				"filter": map[string]interface{}{
					"type": "object",
				},
			},
			"required": []string{"tenant_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_app_rotate_secret",
		Description: "Rotate an application's client secret",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"client_id": map[string]interface{}{
					"type":        "string",
					"description": "OAuth client identifier",
				},
			},
			"required": []string{"client_id"},
		},
	})
}

// =============================================================================
// MFA Tools
// =============================================================================

func (r *ToolRegistry) registerMFATools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_enroll_begin",
		Description: "Begin MFA enrollment for a user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
				"method": map[string]interface{}{
					"type":        "string",
					"description": "MFA method to enroll",
					"enum":        []string{"totp", "webauthn"},
				},
			},
			"required": []string{"tenant_id", "user_id", "method"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_enroll_complete",
		Description: "Complete MFA enrollment by verifying the initial code",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"enrollment_id": map[string]interface{}{
					"type":        "string",
					"description": "Enrollment identifier from begin step",
				},
				"code": map[string]interface{}{
					"type":        "string",
					"description": "OTP code from authenticator app",
				},
			},
			"required": []string{"enrollment_id", "code"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_enroll_cancel",
		Description: "Cancel an in-progress MFA enrollment",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"enrollment_id": map[string]interface{}{
					"type":        "string",
					"description": "Enrollment identifier",
				},
			},
			"required": []string{"enrollment_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_status",
		Description: "Get MFA enrollment status for a user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_disable",
		Description: "Disable MFA for a user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_challenge_begin",
		Description: "Begin MFA challenge during authentication",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
				"session_token": map[string]interface{}{
					"type":        "string",
					"description": "Partial authentication token",
				},
			},
			"required": []string{"tenant_id", "user_id", "session_token"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_challenge_verify",
		Description: "Verify MFA challenge with OTP code",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"challenge_id": map[string]interface{}{
					"type":        "string",
					"description": "Challenge identifier from begin step",
				},
				"code": map[string]interface{}{
					"type":        "string",
					"description": "OTP code from authenticator app",
				},
				"use_backup_code": map[string]interface{}{
					"type":        "boolean",
					"description": "Use backup code instead of OTP",
					"default":     false,
				},
			},
			"required": []string{"challenge_id", "code"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_backup_codes_generate",
		Description: "Generate backup codes for a user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
				"count": map[string]interface{}{
					"type":        "integer",
					"description": "Number of backup codes to generate",
					"default":     10,
					"minimum":     1,
					"maximum":     20,
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_backup_codes_verify",
		Description: "Verify a backup code",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
				"code": map[string]interface{}{
					"type":        "string",
					"description": "Backup code to verify",
				},
			},
			"required": []string{"tenant_id", "user_id", "code"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_mfa_backup_codes_status",
		Description: "Get backup code status for a user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User identifier",
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})
}

// =============================================================================
// PEP (Policy Enforcement Point) Tools
// =============================================================================

func (r *ToolRegistry) registerPEPTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_pep_check",
		Description: "Check if an action is authorized",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Owning tenant ID",
				},
				"principal": map[string]interface{}{
					"type":        "string",
					"description": "Principal identifier (user, service, etc.)",
				},
				"action": map[string]interface{}{
					"type":        "string",
					"description": "Action to perform (read, write, delete, etc.)",
				},
				"resource": map[string]interface{}{
					"type":        "string",
					"description": "Resource identifier",
				},
				"context": map[string]interface{}{
					"type":        "object",
					"description": "Additional context for policy evaluation",
				},
			},
			"required": []string{"tenant_id", "principal", "action", "resource"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_pep_check_batch",
		Description: "Check multiple authorization requests in batch",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"checks": map[string]interface{}{
					"type":        "array",
					"description": "List of authorization checks",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"tenant_id": map[string]interface{}{"type": "string"},
							"principal": map[string]interface{}{"type": "string"},
							"action":    map[string]interface{}{"type": "string"},
							"resource":  map[string]interface{}{"type": "string"},
							"context":   map[string]interface{}{"type": "object"},
						},
						"required": []string{"tenant_id", "principal", "action", "resource"},
					},
				},
				"stop_on_deny": map[string]interface{}{
					"type":        "boolean",
					"description": "Stop after the first denied check; results end with that denial",
				},
			},
			"required": []string{"checks"},
		},
	})
}

// =============================================================================
// Execution Handlers - Tenants
// =============================================================================

func (r *ToolRegistry) executeIAMTenantCreate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	if err := refuseUnstoredTenantFields(args); err != nil {
		return nil, err
	}

	id, err := getStrictString(args, "id")
	if err != nil {
		return nil, err
	}
	name, err := getStrictString(args, "name")
	if err != nil {
		return nil, err
	}
	req := &service.CreateTenantRequest{ID: id, Name: name}

	// settings.max_users is recorded with the settings; creating a user does
	// not check it. The limit the engine enforces is engine_quotas.max_users.
	settings := &iam.TenantSettings{}
	present, err := decodeTenantObject(args, tenantCreateOp, "settings", settings)
	if err != nil {
		return nil, err
	}
	if present {
		req.Settings = settings
	}
	quotas := &iam.TenantQuotas{}
	present, err = decodeTenantObject(args, tenantCreateOp, "quotas", quotas)
	if err != nil {
		return nil, err
	}
	if present {
		req.Quotas = quotas
	}
	// Engine provisioning knobs. Isolation is bound by the engine at creation
	// and the quotas/entitlements are applied in the same call, so this tool
	// is the only MCP surface that can set them.
	if raw, present := args["isolation_type"]; present && raw != nil {
		isolation, ok := raw.(string)
		if !ok {
			return nil, &TenantEngineObjectError{Field: "isolation_type", Reason: "expected a string"}
		}
		req.IsolationType = qrdbsdk.TenantIsolationType(isolation)
	}
	// Decoded into the SDK's limits-only view, so the engine-owned current_*
	// counters are rejected as unknown fields — the gRPC create request models
	// limits only, and accepting them here would give the same request a
	// different meaning per transport.
	engineQuotas := &iamsdk.EngineQuotas{}
	present, err = decodeTenantEngineObject(args, "engine_quotas", engineQuotas)
	if err != nil {
		return nil, err
	}
	if present {
		req.EngineQuotas = engineQuotas.Quotas()
	}
	entitlements := &qrdbsdk.Entitlements{}
	present, err = decodeTenantEngineObject(args, "engine_entitlements", entitlements)
	if err != nil {
		return nil, err
	}
	if present {
		req.EngineEntitlements = entitlements
	}

	resp, err := iamSvc.CreateTenant(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMTenantGet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.GetTenantRequest{
		ID: getString(args, "id"),
	}

	resp, err := iamSvc.GetTenant(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMTenantUpdate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	tenants, err := r.getTenantManager(ctx)
	if err != nil {
		return nil, err
	}

	if err := refuseUnstoredTenantFields(args); err != nil {
		return nil, err
	}

	opts := iam.UpdateTenantOptions{}
	id, err := getStrictString(args, "id")
	if err != nil {
		return nil, err
	}
	name, err := getStrictString(args, "name")
	if err != nil {
		return nil, err
	}
	if name != "" {
		opts.Name = &name
	}

	// A setting the arguments do not name keeps its stored value: the tenant
	// manager applies the named ones to the record it stores.
	settings := &iam.TenantSettingsUpdate{}
	present, err := decodeTenantObject(args, tenantUpdateOp, "settings", settings)
	if err != nil {
		return nil, err
	}
	if present {
		opts.SettingsUpdate = settings
	}
	if raw := args["display_name"]; raw != nil {
		displayName, nameErr := getStrictString(args, "display_name")
		if nameErr != nil {
			return nil, nameErr
		}
		settings.DisplayName = &displayName
		opts.SettingsUpdate = settings
	}
	quotas := &iam.TenantQuotas{}
	present, err = decodeTenantObject(args, tenantUpdateOp, "quotas", quotas)
	if err != nil {
		return nil, err
	}
	if present {
		opts.Quotas = quotas
	}

	tenant, err := tenants.UpdateTenant(ctx, id, opts)
	if err != nil {
		return nil, err
	}
	return marshalResult(&service.UpdateTenantResponse{Tenant: tenant, Timestamp: time.Now()})
}

// refuseUnstoredTenantFields refuses a tenant create or update whose arguments set
// description, metadata or status, which no tenant stores yet (#1518).
func refuseUnstoredTenantFields(args map[string]interface{}) error {
	metadata, _ := args["metadata"].(map[string]interface{})
	status, hasStatus := args["status"]
	return iam.CheckTenantFieldsStored(
		getString(args, "description") != "",
		len(metadata) > 0,
		hasStatus && status != nil,
	)
}

// The operations a tenantArgsError names.
const (
	tenantCreateOp = "iam.tenant.create"
	tenantUpdateOp = "iam.tenant.update"
)

// tenantTextSettings are the tenant settings whose value is a string, so a
// value that reads as a number or a boolean stays the string the caller sent.
var tenantTextSettings = []string{"display_name", "sandbox_policy", "authz_mode"}

// tenantArgsError reports a tenant create or update argument that does not
// decode. It classifies as invalid input.
type tenantArgsError struct {
	op    string
	field string
	cause error
}

// Error implements the error interface.
func (e *tenantArgsError) Error() string {
	msg := e.op + ": invalid " + e.field
	if e.cause == nil {
		return msg + ": expected a JSON object"
	}
	return msg + ": " + e.cause.Error()
}

// Unwrap returns the decode error.
func (e *tenantArgsError) Unwrap() error {
	return e.cause
}

// ErrorCode classifies the error as invalid input for the MCP tool result.
func (e *tenantArgsError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrInvalidInput
}

// decodeTenantObject decodes the object argument field into dst and reports
// whether the caller sent it. Numbers and booleans sent as strings are
// converted first, because the SDK sends settings as strings. A key that names
// no field is refused, so a caller is never told a dropped value was stored.
func decodeTenantObject(args map[string]interface{}, op, field string, dst interface{}) (bool, error) {
	raw := args[field]
	if raw == nil {
		return false, nil
	}
	obj, ok := raw.(map[string]interface{})
	if !ok {
		return false, &tenantArgsError{op: op, field: field}
	}
	converted := convertStringNumerics(obj)
	for _, key := range tenantTextSettings {
		if text, isText := obj[key].(string); isText {
			converted[key] = text
		}
	}
	data, err := json.Marshal(converted)
	if err != nil {
		return false, &tenantArgsError{op: op, field: field, cause: err}
	}
	if _, isUpdate := dst.(*iam.TenantSettingsUpdate); isUpdate {
		// The update decodes itself, which a strict decoder does not reach
		// into: check the keys against the settings they name.
		if err := decodeKnownFields(data, &iam.TenantSettings{}); err != nil {
			return false, &tenantArgsError{op: op, field: field, cause: err}
		}
	}
	if err := decodeKnownFields(data, dst); err != nil {
		return false, &tenantArgsError{op: op, field: field, cause: err}
	}
	return true, nil
}

// decodeKnownFields decodes data into dst and refuses a key dst has no field
// for.
func decodeKnownFields(data []byte, dst interface{}) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(dst)
}

// tenantManagerAccessor is the part of the QuicBaaS service that gives access
// to the tenant manager.
type tenantManagerAccessor interface {
	GetTenantManager(ctx context.Context) (iam.TenantManager, error)
}

// getTenantManager retrieves the tenant manager from the QuicBaaS service.
func (r *ToolRegistry) getTenantManager(ctx context.Context) (iam.TenantManager, error) {
	accessor, ok := r.service.(tenantManagerAccessor)
	if !ok {
		return nil, api.NewServiceUnavailableError("IAM")
	}
	tenants, err := accessor.GetTenantManager(ctx)
	if err != nil {
		return nil, err
	}
	if tenants == nil {
		return nil, api.NewServiceNotConfiguredError("IAM")
	}
	return tenants, nil
}

func (r *ToolRegistry) executeIAMTenantDelete(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.DeleteTenantRequest{
		ID: getString(args, "id"),
	}

	resp, err := iamSvc.DeleteTenant(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMTenantProvision(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.IAMProvisionTenantRequest{
		TenantID:          getString(args, "tenant_id"),
		Name:              getString(args, "name"),
		IsolationType:     qrdbsdk.TenantIsolationType(getString(args, "isolation_type")),
		AdminUsername:     getString(args, "admin_username"),
		AdminEnrollment:   service.IAMTenantAdminEnrollment(getString(args, "admin_enrollment")),
		AdminCSRPEM:       getString(args, "admin_csr_pem"),
		InviteExpiryHours: getInt(args, "invite_expiry_hours"),
	}

	resp, err := iamSvc.ProvisionTenant(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMTenantList(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	ints := newIntArgReader(args)
	limit := ints.IntOr("limit", 100)
	offset := ints.Int("offset")
	if err := ints.Err(); err != nil {
		return nil, err
	}

	req := &service.ListTenantsRequest{
		Limit:  limit,
		Offset: offset,
	}

	if filterRaw, ok := args["filter"].(map[string]interface{}); ok {
		req.Filter = filterRaw
	}

	resp, err := iamSvc.ListTenants(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// =============================================================================
// Execution Handlers - Users
// =============================================================================

func (r *ToolRegistry) executeIAMUserCreate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.IAMCreateUserRequest{
		TenantID:          getString(args, "tenant_id"),
		Email:             getString(args, "email"),
		Username:          getString(args, "username"),
		Name:              getString(args, "name"),
		Lifecycle:         iam.Lifecycle(getString(args, "lifecycle")),
		InviteExpiryHours: getInt(args, "invite_expiry_hours"),
	}

	if raw, ok := args["auth_methods"].([]interface{}); ok {
		req.AuthMethods = stringSlice(raw)
	}

	if rolesRaw, ok := args["roles"].([]interface{}); ok {
		req.Roles = make([]string, len(rolesRaw))
		for i, role := range rolesRaw {
			if str, ok := role.(string); ok {
				req.Roles[i] = str
			}
		}
	}

	// Attributes are string-valued in the store. A value that is not a string is
	// REFUSED, not dropped: accepting the request and persisting less than it
	// asked for is silent data loss at an API boundary, and these are
	// authorization attributes — a policy evaluated over the subset that
	// survived is not the policy the caller wrote.
	if attrRaw, ok := args["attributes"].(map[string]interface{}); ok {
		attrs, err := stringAttributes(attrRaw)
		if err != nil {
			return nil, err
		}
		req.Attributes = attrs
	}

	// Roles and authorization attributes both feed the PDP's decision about
	// this user, so either one is a role assignment (roles:assign).
	if len(req.Roles) > 0 || len(req.Attributes) > 0 {
		if err := r.authorizeRoleAssignment(ctx, req.TenantID); err != nil {
			return nil, err
		}
	}

	if err := iam.RequireNamedRole(req.Roles); err != nil {
		return nil, err
	}

	resp, err := iamSvc.CreateUser(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMUserGet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	req := &service.IAMGetUserRequest{
		TenantID: getString(args, "tenant_id"),
		UserID:   userID,
	}

	resp, err := iamSvc.GetUser(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMUserUpdate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	req := &service.IAMUpdateUserRequest{
		TenantID: getString(args, "tenant_id"),
		UserID:   userID,
	}

	if email := getString(args, "email"); email != "" {
		req.Email = &email
	}
	if username := getString(args, "username"); username != "" {
		req.Username = &username
	}
	if name := getString(args, "name"); name != "" {
		req.Name = &name
	}
	if rolesRaw, ok := args["roles"].([]interface{}); ok {
		roles := make([]string, len(rolesRaw))
		for i, role := range rolesRaw {
			if str, ok := role.(string); ok {
				roles[i] = str
			}
		}
		req.Roles = &roles
	}
	// The CONVERTED map is what travels on, not the raw one. Validating the
	// argument and then forwarding the untyped original left the service layer
	// holding a shape the store cannot write, and it was dropped there — the
	// update reported success and the old attributes stayed. Sending the
	// converted value means the check and the payload cannot disagree.
	if attrRaw, ok := args["attributes"].(map[string]interface{}); ok {
		attrs, err := stringAttributes(attrRaw)
		if err != nil {
			return nil, err
		}
		req.Attributes = &attrs
	}
	if lifecycle, ok := args["lifecycle"].(string); ok && lifecycle != "" {
		state := iam.Lifecycle(lifecycle)
		req.Lifecycle = &state
	}
	// Presence, not length: an explicitly empty list clears the restriction.
	if raw, ok := args["auth_methods"].([]interface{}); ok {
		methods := stringSlice(raw)
		req.AuthMethods = &methods
	}

	if err := r.authorizeUserUpdateArguments(ctx, req); err != nil {
		return nil, err
	}

	resp, err := iamSvc.UpdateUser(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// executeIAMUserApprove moves a pending self-registered user to the active
// lifecycle state, as quicbaasd's REST approve route does.
func (r *ToolRegistry) executeIAMUserApprove(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	return r.setIAMUserDecision(ctx, args, iam.LifecycleActive)
}

// executeIAMUserReject moves a pending self-registered user to the disabled
// lifecycle state, as quicbaasd's REST reject route does. The optional reason
// is accepted and, as on REST, not stored.
func (r *ToolRegistry) executeIAMUserReject(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	return r.setIAMUserDecision(ctx, args, iam.LifecycleDisabled)
}

// setIAMUserDecision sets the lifecycle state an approve or reject decision
// leaves the user in.
func (r *ToolRegistry) setIAMUserDecision(ctx context.Context, args map[string]interface{}, state iam.Lifecycle) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}
	tenantID := getString(args, "tenant_id")
	if tenantID == "" {
		return nil, &UserIDArgError{Arg: "tenant_id", Value: tenantID}
	}
	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	lifecycle := state
	if _, err := iamSvc.UpdateUser(ctx, &service.IAMUpdateUserRequest{
		TenantID:  tenantID,
		UserID:    userID,
		Lifecycle: &lifecycle,
	}); err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"user_id":   userID,
		"lifecycle": string(state),
	}, nil
}

// authorizeUserUpdateArguments asks the grants a user update's arguments
// need beyond the tool's own users:update, as REST UpdateUser and gRPC
// requireUserUpdateArguments do:
//   - an explicit roles list, even an empty one or one equal to the roles the
//     user holds now, REPLACES the user's roles, so it both assigns and
//     unassigns (roles:assign and roles:unassign). An equality exemption
//     decided on an earlier read would let a concurrent revocation be undone
//     by this write;
//   - authorization attributes are a role assignment (roles:assign);
//   - a lifecycle change to active enables the user (users:enable), and any
//     other lifecycle state disables it (users:disable);
//   - an email, username or auth_methods change, even an empty auth_methods
//     list, rebinds how the user signs in (the username is the
//     password-login handle and a caller-resolution key), a credential
//     change that asks the tenant-admin grant (tenants:create). MCP has no
//     verified-self exemption, as gRPC has none: the tool names the user by
//     a caller-supplied ID.
func (r *ToolRegistry) authorizeUserUpdateArguments(ctx context.Context, req *service.IAMUpdateUserRequest) error {
	if req.Email != nil || req.Username != nil || req.AuthMethods != nil {
		if err := r.authorizeUserWrite(ctx, req.TenantID, "tenants", "create"); err != nil {
			return err
		}
	}
	if req.Roles != nil {
		if err := r.authorizeUserWrite(ctx, req.TenantID, roleAssignmentResource, roleAssignmentAction); err != nil {
			return err
		}
		if err := r.authorizeUserWrite(ctx, req.TenantID, roleAssignmentResource, "unassign"); err != nil {
			return err
		}
	} else if req.Attributes != nil {
		if err := r.authorizeRoleAssignment(ctx, req.TenantID); err != nil {
			return err
		}
	}
	if req.Lifecycle != nil {
		action := "disable"
		if *req.Lifecycle == iam.LifecycleActive {
			action = "enable"
		}
		if err := r.authorizeUserWrite(ctx, req.TenantID, "users", action); err != nil {
			return err
		}
	}
	return nil
}

// Role assignment is the "roles:assign" permission, the one the role-assign
// tool and the REST AssignRole route declare.
const (
	roleAssignmentResource = "roles"
	roleAssignmentAction   = "assign"
)

// The causes authorizeUserWrite reports when it cannot reach a decision.
var (
	errUserWriteNoIdentity   = stderrors.New("authentication required")
	errUserWriteNoAuthorizer = stderrors.New("no authorizer is configured")
)

// RoleAssignmentDeniedError is returned when a user create or update carries
// roles, attributes or a lifecycle change and the caller may not make it.
// Permission names the grant that was asked ("roles:assign" when empty).
// Cause is the authorizer's own error, so the tool layer classifies a PDP
// denial as permission denied, a missing identity as authentication
// required, and an authorizer that could not decide as unavailable.
type RoleAssignmentDeniedError struct {
	Permission string
	Reason     string
	Cause      error
}

func (e *RoleAssignmentDeniedError) Error() string {
	perm := e.Permission
	if perm == "" {
		perm = roleAssignmentResource + ":" + roleAssignmentAction
	}
	reason := e.Reason
	if reason == "" && e.Cause != nil {
		reason = e.Cause.Error()
	}
	return perm + " denied: " + reason
}

// Unwrap returns the authorizer's error.
func (e *RoleAssignmentDeniedError) Unwrap() error { return e.Cause }

// ErrorCode classifies the refusal for toolErrorCode (ClassifiedError).
func (e *RoleAssignmentDeniedError) ErrorCode() qberrors.ErrorCode {
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	switch {
	case stderrors.As(e.Cause, &rbacDenied), stderrors.As(e.Cause, &abacDenied):
		return qberrors.ErrForbidden
	case stderrors.Is(e.Cause, errUserWriteNoIdentity):
		return qberrors.ErrUnauthorized
	default:
		return qberrors.ErrUnavailable
	}
}

// SetRoleAssignmentAuthorizer installs the resolver of go-qrdb's RBAC
// authorizer, the one the tool permissions use, for the roles:assign check on
// user create and update. It is resolved per call because the embedded node is
// built later in the lifecycle than the tool registry.
func (r *ToolRegistry) SetRoleAssignmentAuthorizer(resolve func() qrdbsdk.Authorizer) {
	r.roleAssignAuthz = resolve
}

// SetRoleAssignmentAuthorizer forwards the roles:assign authorizer resolver to
// the tool registry.
func (s *Server) SetRoleAssignmentAuthorizer(resolve func() qrdbsdk.Authorizer) {
	if s.tools != nil {
		s.tools.SetRoleAssignmentAuthorizer(resolve)
	}
}

// authorizeRoleAssignment reports whether the caller may assign roles in
// tenantID. A user create or update that carries roles assigns them as surely
// as the role-assign tool does, so it needs the same roles:assign on top of
// the tool's own permission: without it, a caller holding only users:update
// could write the tenant Admin role into its own account. It fails closed:
// with no identity or no authorizer, a role-bearing call is refused.
func (r *ToolRegistry) authorizeRoleAssignment(ctx context.Context, tenantID string) error {
	return r.authorizeUserWrite(ctx, tenantID, roleAssignmentResource, roleAssignmentAction)
}

// authorizeUserWrite reports whether the caller holds resource:action in
// tenantID, on top of the tool's own permission. A user create or update that
// writes roles, authorization attributes or a lifecycle state does what the
// role and lifecycle tools do, so it needs the same grant (REST UpdateUser and
// gRPC requireUserUpdateArguments ask the same ones). It fails closed: with no
// identity or no authorizer, the write is refused.
func (r *ToolRegistry) authorizeUserWrite(ctx context.Context, tenantID, resource, action string) error {
	perm := resource + ":" + action
	identity := qrdbsdk.IdentityFromContext(ctx)
	if identity == nil {
		return &RoleAssignmentDeniedError{Permission: perm, Cause: errUserWriteNoIdentity}
	}
	var authz qrdbsdk.Authorizer
	if r.roleAssignAuthz != nil {
		authz = r.roleAssignAuthz()
	}
	if authz == nil {
		return &RoleAssignmentDeniedError{Permission: perm, Cause: errUserWriteNoAuthorizer}
	}
	tenantCtx := qrdbsdk.ContextWithTenant(ctx, tenantID)
	if err := authz.Authorize(tenantCtx, identity, resource, action); err != nil {
		return &RoleAssignmentDeniedError{Permission: perm, Cause: err}
	}
	return nil
}

func (r *ToolRegistry) executeIAMUserDelete(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	req := &service.IAMDeleteUserRequest{
		TenantID: getString(args, "tenant_id"),
		UserID:   userID,
	}

	resp, err := iamSvc.DeleteUser(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMUserList(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	ints := newIntArgReader(args)
	limit := ints.IntOr("limit", 100)
	offset := ints.Int("offset")
	if err := ints.Err(); err != nil {
		return nil, err
	}

	req := &service.IAMListUsersRequest{
		TenantID: getString(args, "tenant_id"),
		Limit:    limit,
		Offset:   offset,
	}

	if filterRaw, ok := args["filter"].(map[string]interface{}); ok {
		req.Filter = filterRaw
	}

	resp, err := iamSvc.ListUsers(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMUserAssignRole(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	// The IAMService interface uses AssignRoleRequest (alias for AuthAssignRoleRequest)
	// which has Username and RoleName fields, not TenantID/UserID/RoleID.
	// Map the MCP args to the expected interface types.
	req := &service.AssignRoleRequest{
		Username: getString(args, "user_id"),
		RoleName: getString(args, "role_id"),
	}

	resp, err := iamSvc.AssignRole(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMUserRevokeRole(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	// The IAMService interface uses RevokeRoleRequest (alias for AuthRevokeRoleRequest)
	// which has Username and RoleName fields, not TenantID/UserID/RoleID.
	// Map the MCP args to the expected interface types.
	req := &service.RevokeRoleRequest{
		Username: getString(args, "user_id"),
		RoleName: getString(args, "role_id"),
	}

	resp, err := iamSvc.RevokeRole(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// =============================================================================
// Execution Handlers - Roles
// =============================================================================

func (r *ToolRegistry) executeIAMRoleCreate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.IAMCreateRoleRequest{
		TenantID:    getString(args, "tenant_id"),
		ID:          getString(args, "id"),
		Name:        getString(args, "name"),
		Description: getString(args, "description"),
	}

	if permsRaw, ok := args["permissions"].([]interface{}); ok {
		req.Permissions = make([]string, len(permsRaw))
		for i, p := range permsRaw {
			if str, ok := p.(string); ok {
				req.Permissions[i] = str
			}
		}
	}

	resp, err := iamSvc.CreateRole(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMRoleGet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.IAMGetRoleRequest{
		TenantID: getString(args, "tenant_id"),
		RoleID:   getString(args, "role_id"),
	}

	resp, err := iamSvc.GetRole(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMRoleUpdate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.IAMUpdateRoleRequest{
		TenantID: getString(args, "tenant_id"),
		RoleID:   getString(args, "role_id"),
	}

	if name := getString(args, "name"); name != "" {
		req.Name = &name
	}
	if desc := getString(args, "description"); desc != "" {
		req.Description = &desc
	}
	if permsRaw, ok := args["permissions"].([]interface{}); ok {
		perms := make([]string, len(permsRaw))
		for i, p := range permsRaw {
			if str, ok := p.(string); ok {
				perms[i] = str
			}
		}
		req.Permissions = &perms
	}

	resp, err := iamSvc.UpdateRole(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMRoleDelete(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.IAMDeleteRoleRequest{
		TenantID: getString(args, "tenant_id"),
		RoleID:   getString(args, "role_id"),
	}

	resp, err := iamSvc.DeleteRole(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMRoleList(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	ints := newIntArgReader(args)
	limit := ints.IntOr("limit", 100)
	offset := ints.Int("offset")
	if err := ints.Err(); err != nil {
		return nil, err
	}

	req := &service.IAMListRolesRequest{
		TenantID: getString(args, "tenant_id"),
		Limit:    limit,
		Offset:   offset,
	}

	if filterRaw, ok := args["filter"].(map[string]interface{}); ok {
		req.Filter = filterRaw
	}

	resp, err := iamSvc.ListRoles(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMRoleReconcile(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.IAMReconcileRolesRequest{
		TenantID: getString(args, "tenant_id"),
	}

	resp, err := iamSvc.ReconcileBuiltInRoles(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// =============================================================================
// Execution Handlers - Policies
// =============================================================================

func (r *ToolRegistry) executeIAMPolicyCreate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	// Policies are not versioned: refuse a version rather than drop it.
	if err := iam.RefusePolicyVersionIn(args); err != nil {
		return nil, err
	}

	policyRaw, ok := args["policy"].(map[string]interface{})
	if !ok {
		return nil, api.NewInvalidTypeError("policy", "an object")
	}

	tenantID := getString(args, "tenant_id")

	// Try direct parse as server-format policy first (has apiVersion, kind, metadata, spec)
	policy := &iam.Policy{}
	if err := parseJSONObject(policyRaw, policy); err != nil {
		return nil, api.NewInvalidFormatError("policy", err)
	}

	// If the policy doesn't have apiVersion, try parsing from SDK format with spec_yaml
	var name string
	if policy.APIVersion == "" {
		policy, name, err = buildPolicyFromSDKFormat(policyRaw, tenantID)
	} else {
		policy, err = decodePolicyDocument(policyRaw)
	}
	if err != nil {
		return nil, err
	}

	req := &service.CreatePolicyRequest{
		TenantID: tenantID,
		Name:     name,
		Policy:   policy,
	}

	resp, err := iamSvc.CreatePolicy(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// buildPolicyFromSDKFormat constructs an iam.Policy from SDK-format fields.
// The SDK sends {name, spec_yaml, description, enabled, ...} instead of the
// server format {apiVersion, kind, metadata, spec}. The policy's rules come
// from spec_yaml or from rules, a list in the document's own spec.rules shape.
func buildPolicyFromSDKFormat(policyRaw map[string]interface{}, tenantID string) (*iam.Policy, string, error) {
	if _, ok := policyRaw["rules"]; ok {
		return buildPolicyFromStructuredRules(policyRaw, tenantID)
	}
	if err := refuseUntranslatedPolicyKeys(policyRaw); err != nil {
		return nil, "", err
	}
	name, _ := policyRaw["name"].(string)
	specYAML, _ := policyRaw["spec_yaml"].(string)
	if specYAML == "" {
		// Without spec_yaml there are no rules to store, and a rule-less
		// policy is never what the caller described.
		return nil, "", api.NewRequiredFieldError("policy.spec_yaml")
	}
	// Keep a full document's own metadata.name: the service checks it
	// against the body's name (iam.CheckPolicyName). A bare spec declares
	// none and takes the body's name.
	policy, err := parseSDKPolicySpec(policyRaw, tenantID, "", specYAML)
	if err != nil {
		return nil, "", err
	}
	if policy.Metadata.Name == "" {
		policy.Metadata.Name = name
	}
	return policy, name, nil
}

// buildPolicyFromStructuredRules constructs an iam.Policy from an SDK-format
// policy that carries rules instead of spec_yaml.
func buildPolicyFromStructuredRules(policyRaw map[string]interface{}, tenantID string) (*iam.Policy, string, error) {
	if specYAML, ok := policyRaw["spec_yaml"]; ok && specYAML != "" {
		return nil, "", api.NewInvalidFormatMessageError("policy.rules", "set spec_yaml or rules, not both")
	}
	rest := make(map[string]interface{}, len(policyRaw))
	for key, value := range policyRaw {
		if key != "rules" {
			rest[key] = value
		}
	}
	if err := refuseUntranslatedPolicyKeys(rest); err != nil {
		return nil, "", err
	}
	rules, err := decodeStructuredRules(policyRaw["rules"])
	if err != nil {
		return nil, "", err
	}
	priority, err := getStrictInt(policyRaw, "priority")
	if err != nil {
		return nil, "", err
	}
	name, _ := policyRaw["name"].(string)
	desc, _ := policyRaw["description"].(string)
	return &iam.Policy{
		APIVersion: "v1",
		Kind:       "Policy",
		Metadata: iam.PolicyMetadata{
			Name:        name,
			Tenant:      tenantID,
			Description: desc,
			Labels:      getStringMap(policyRaw, "labels"),
			Priority:    priority,
		},
		Spec: iam.PolicySpec{Rules: rules},
	}, name, nil
}

// decodeStructuredRules decodes a rules argument strictly: a key the engine's
// rule does not define, and a condition that says nothing, is refused, since
// a rule stored without it would permit more than its author wrote. The
// engine judges the rest, a nested condition included.
func decodeStructuredRules(raw interface{}) ([]iam.Rule, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, api.NewInvalidFormatError("policy.rules", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var rules []iam.Rule
	if err := decoder.Decode(&rules); err != nil {
		return nil, api.NewInvalidFormatError("policy.rules", err)
	}
	if len(rules) == 0 {
		return nil, api.NewRequiredFieldError("policy.rules")
	}
	if err := refuseEmptyRuleConditions("policy.rules", rules); err != nil {
		return nil, err
	}
	return rules, nil
}

// decodePolicyDocument decodes a full policy document (one with apiVersion)
// strictly: a key the engine's policy does not define, at any level, and a
// condition that says nothing are refused, since a policy stored without them
// would permit more than its author wrote. Two keys the document does not
// define are read beside it: a version, which is refused unless it is zero,
// and enabled, which is refused unless it is true.
func decodePolicyDocument(policyRaw map[string]interface{}) (*iam.Policy, error) {
	if err := iam.RefusePolicyVersion(policyRaw["version"]); err != nil {
		return nil, err
	}
	if enabled, ok := policyRaw["enabled"]; ok && enabled != true {
		return nil, api.NewInvalidFormatMessageError("policy.enabled",
			"stored policies are enabled and deny by default")
	}
	document := make(map[string]interface{}, len(policyRaw))
	for key, value := range policyRaw {
		if key != "version" && key != "enabled" {
			document[key] = value
		}
	}
	data, err := json.Marshal(document)
	if err != nil {
		return nil, api.NewInvalidFormatError("policy", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	policy := &iam.Policy{}
	if err := decoder.Decode(policy); err != nil {
		return nil, api.NewInvalidFormatError("policy", err)
	}
	if err := refuseEmptyRuleConditions("policy.spec.rules", policy.Spec.Rules); err != nil {
		return nil, err
	}
	return policy, nil
}

// refuseEmptyRuleConditions refuses a rule of list with a when or unless
// entry that sets nothing.
func refuseEmptyRuleConditions(list string, rules []iam.Rule) error {
	for i := range rules {
		at := list + "[" + strconv.Itoa(i) + "]."
		if err := refuseEmptyConditions(at+"when", rules[i].When); err != nil {
			return err
		}
		if err := refuseEmptyConditions(at+"unless", rules[i].Unless); err != nil {
			return err
		}
	}
	return nil
}

// refuseEmptyConditions refuses a condition list with an entry that sets
// nothing.
func refuseEmptyConditions(field string, conditions []iam.Condition) error {
	for i, c := range conditions {
		if strings.TrimSpace(c.Expression) == "" && len(c.And) == 0 && len(c.Or) == 0 && c.Not == nil {
			return api.NewRequiredFieldError(field + "[" + strconv.Itoa(i) + "].expression")
		}
	}
	return nil
}

// sdkPolicyKeys are the SDK-format policy keys the MCP policy tools
// translate. Any other key would be dropped, storing a policy that differs
// from the request, so it is refused instead.
var sdkPolicyKeys = map[string]bool{
	"name":        true,
	"description": true,
	"labels":      true,
	"priority":    true,
	"spec_yaml":   true,
	"version":     true,
	"enabled":     true,
	"effect":      true,
}

// refuseUntranslatedPolicyKeys refuses an SDK-format policy carrying a key
// the MCP policy tools do not translate, or a policy-level enabled or effect
// the server cannot honour: stored policies are enabled and deny by default.
func refuseUntranslatedPolicyKeys(policyRaw map[string]interface{}) error {
	keys := make([]string, 0, len(policyRaw))
	for key := range policyRaw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !sdkPolicyKeys[key] {
			return api.NewInvalidFormatMessageError("policy."+key,
				"not translated by the MCP policy tools; describe the policy in spec_yaml instead")
		}
	}
	if enabled, ok := policyRaw["enabled"]; ok && enabled != true {
		return api.NewInvalidFormatMessageError("policy.enabled",
			"stored policies are enabled and deny by default")
	}
	if effect, ok := policyRaw["effect"]; ok && !isZeroNumber(effect) {
		return api.NewInvalidFormatMessageError("policy.effect",
			"stored policies are enabled and deny by default")
	}
	return nil
}

// sdkPolicyRecordKeys are the keys an SDK iam.Policy serializes that describe
// the stored record, not the document. Validation checks only the document,
// so it ignores them; create and update still refuse them.
var sdkPolicyRecordKeys = []string{"tenant_id", "created_at", "updated_at", "created_by", "updated_by"}

// withoutSDKPolicyRecordKeys returns a copy of policyRaw without the SDK
// record keys, leaving every other key for refuseUntranslatedPolicyKeys.
func withoutSDKPolicyRecordKeys(policyRaw map[string]interface{}) map[string]interface{} {
	document := make(map[string]interface{}, len(policyRaw))
	for key, value := range policyRaw {
		document[key] = value
	}
	for _, key := range sdkPolicyRecordKeys {
		delete(document, key)
	}
	return document
}

// isZeroNumber reports whether v is a numeric zero, the SDK's EffectDeny.
func isZeroNumber(v interface{}) bool {
	switch n := v.(type) {
	case float64:
		return n == 0
	case int:
		return n == 0
	case int64:
		return n == 0
	}
	return false
}

// parseSDKPolicySpec parses an SDK-format spec_yaml under the request's
// metadata.
func parseSDKPolicySpec(policyRaw map[string]interface{}, tenantID, name, specYAML string) (*iam.Policy, error) {
	priority, err := getStrictInt(policyRaw, "priority")
	if err != nil {
		return nil, err
	}
	desc, _ := policyRaw["description"].(string)
	policy, err := iam.ParsePolicyYAML([]byte(specYAML), iam.PolicyMetadata{
		Name:        name,
		Tenant:      tenantID,
		Description: desc,
		Labels:      getStringMap(policyRaw, "labels"),
		Priority:    priority,
	})
	if err != nil {
		return nil, api.NewInvalidFormatError("spec_yaml", err)
	}
	return policy, nil
}

// patchPolicyFromSDKFormat builds the replacement for an SDK-format update
// on top of the stored policy. A spec_yaml replaces the spec; without one,
// only the metadata the request carries is patched, so an update never
// stores a policy with blank rules. Description, labels and priority come
// from the request when it carries the key, else from the document's own
// metadata, else from the stored policy; the created time is always the
// stored one.
func patchPolicyFromSDKFormat(ctx context.Context, iamSvc service.IAMService, policyRaw map[string]interface{}, tenantID, name string) (*iam.Policy, error) {
	if err := refuseUntranslatedPolicyKeys(policyRaw); err != nil {
		return nil, err
	}
	stored, err := iamSvc.GetPolicy(ctx, &service.GetPolicyRequest{TenantID: tenantID, Name: name})
	if err != nil {
		return nil, err
	}
	if stored == nil || stored.Policy == nil {
		return nil, api.NewInvalidInputError("policy " + name + " has no stored document to patch")
	}
	base := stored.Policy

	var policy *iam.Policy
	if specYAML, _ := policyRaw["spec_yaml"].(string); specYAML != "" {
		// Parse without the requested name or the request's metadata:
		// a full document keeps its own metadata.name, which the service
		// checks against the requested name (iam.CheckPolicyName), and the
		// request's fields are applied below, so an empty one clears.
		policy, err = iam.ParsePolicyYAML([]byte(specYAML), iam.PolicyMetadata{Tenant: tenantID})
		if err != nil {
			return nil, api.NewInvalidFormatError("spec_yaml", err)
		}
		if policy.Metadata.Name == "" {
			policy.Metadata.Name = name
		}
		// Metadata neither the request nor the document sets keeps its
		// stored value.
		if policy.Metadata.Description == "" {
			policy.Metadata.Description = base.Metadata.Description
		}
		if len(policy.Metadata.Labels) == 0 {
			policy.Metadata.Labels = base.Metadata.Labels
		}
		if policy.Metadata.Priority == 0 {
			policy.Metadata.Priority = base.Metadata.Priority
		}
	} else {
		// A record that failed to load holds no spec to keep: only a
		// spec_yaml can repair it.
		if base.LoadError != nil {
			return nil, api.NewInvalidInputError("policy " + name +
				" failed to load; only a spec_yaml can repair it")
		}
		copied := *base
		policy = &copied
	}
	if desc, ok := policyRaw["description"].(string); ok {
		policy.Metadata.Description = desc
	}
	if _, ok := policyRaw["labels"]; ok {
		policy.Metadata.Labels = getStringMap(policyRaw, "labels")
	}
	if _, ok := policyRaw["priority"]; ok {
		policy.Metadata.Priority, err = getStrictInt(policyRaw, "priority")
		if err != nil {
			return nil, err
		}
	}
	policy.Metadata.Created = base.Metadata.Created
	policy.Metadata.Tenant = tenantID
	return policy, nil
}

func (r *ToolRegistry) executeIAMPolicyGet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.GetPolicyRequest{
		TenantID: getString(args, "tenant_id"),
		Name:     getString(args, "name"),
	}

	resp, err := iamSvc.GetPolicy(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(policyGetResult{Policy: iam.NewPolicyView(resp.Policy), Timestamp: resp.Timestamp})
}

func (r *ToolRegistry) executeIAMPolicyUpdate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	// Policies are not versioned: refuse a version rather than drop it.
	if err := iam.RefusePolicyVersionIn(args); err != nil {
		return nil, err
	}

	policyRaw, ok := args["policy"].(map[string]interface{})
	if !ok {
		return nil, api.NewInvalidTypeError("policy", "an object")
	}

	tenantID := getString(args, "tenant_id")
	name := getString(args, "name")

	policy := &iam.Policy{}
	if err := parseJSONObject(policyRaw, policy); err != nil {
		return nil, api.NewInvalidFormatError("policy", err)
	}

	// Without apiVersion the policy is in SDK format: translate it rather
	// than store the empty document the server-format decode produced.
	if policy.APIVersion == "" {
		policy, err = patchPolicyFromSDKFormat(ctx, iamSvc, policyRaw, tenantID, name)
	} else {
		policy, err = decodePolicyDocument(policyRaw)
	}
	if err != nil {
		return nil, err
	}

	req := &service.UpdatePolicyRequest{
		TenantID: tenantID,
		Name:     name,
		Policy:   policy,
	}

	resp, err := iamSvc.UpdatePolicy(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMPolicyDelete(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.DeletePolicyRequest{
		TenantID: getString(args, "tenant_id"),
		Name:     getString(args, "name"),
	}

	resp, err := iamSvc.DeletePolicy(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMPolicyList(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	ints := newIntArgReader(args)
	limit := ints.IntOr("limit", 100)
	offset := ints.Int("offset")
	if err := ints.Err(); err != nil {
		return nil, err
	}

	req := &service.ListPoliciesRequest{
		TenantID: getString(args, "tenant_id"),
		Limit:    limit,
		Offset:   offset,
	}

	if filterRaw, ok := args["filter"].(map[string]interface{}); ok {
		req.Filter = filterRaw
	}

	resp, err := iamSvc.ListPolicies(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(policyListResult{
		Policies:   iam.NewPolicyViews(resp.Policies),
		TotalCount: resp.TotalCount,
		Timestamp:  resp.Timestamp,
	})
}

// policyGetResult is the iam_policy_get result: the service response with
// the policy in its transport view, so a flagged record carries load_error.
type policyGetResult struct {
	Policy    iam.PolicyView `json:"policy"`
	Timestamp time.Time      `json:"timestamp"`
}

// policyListResult is the iam_policy_list result: the service response with
// each policy in its transport view, so a flagged entry carries load_error.
type policyListResult struct {
	Policies   []iam.PolicyView `json:"policies"`
	TotalCount int64            `json:"total_count,omitempty"`
	Timestamp  time.Time        `json:"timestamp"`
}

func (r *ToolRegistry) executeIAMPolicyTest(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	// Handle simulate format from SDK: flat args with subject/action/resource
	// (sent by Policy.Simulate which maps to this tool).
	if _, hasPolicy := args["policy"]; !hasPolicy {
		return r.executeIAMPolicySimulate(ctx, iamSvc, args)
	}

	policyRaw, ok := args["policy"].(map[string]interface{})
	if !ok {
		return nil, api.NewInvalidTypeError("policy", "an object")
	}

	policy := &iam.Policy{}
	if err := parseJSONObject(policyRaw, policy); err != nil {
		return nil, api.NewInvalidFormatError("policy", err)
	}

	checkRaw, ok := args["check"].(map[string]interface{})
	if !ok {
		return nil, api.NewInvalidTypeError("check", "an object")
	}

	check := &iam.CheckRequest{}
	if err := parseJSONObject(checkRaw, check); err != nil {
		return nil, api.NewInvalidFormatError("check", err)
	}

	req := &service.TestPolicyRequest{
		Policy: policy,
		Check:  check,
	}

	resp, err := iamSvc.TestPolicy(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// executeIAMPolicySimulate handles the simulate/evaluate format where the SDK
// sends flat fields (tenant_id, subject, action, resource) rather than the
// test format (policy, check). This builds a CheckRequest and evaluates
// against all policies in the tenant.
func (r *ToolRegistry) executeIAMPolicySimulate(ctx context.Context, iamSvc service.IAMService, args map[string]interface{}) (interface{}, error) {
	tenantID := getString(args, "tenant_id")

	// Build subject from args
	subject := iam.Subject{
		TenantID: tenantID,
		Tenant:   tenantID,
	}
	if subjectRaw, ok := args["subject"].(map[string]interface{}); ok {
		if id, ok := subjectRaw["id"].(string); ok {
			subject.ID = id
		}
		if authenticated, ok := subjectRaw["authenticated"].(bool); ok && authenticated {
			if subject.ID == "" {
				subject.ID = "authenticated"
			}
		}
		if rolesRaw, ok := subjectRaw["roles"].([]interface{}); ok {
			for _, r := range rolesRaw {
				if s, ok := r.(string); ok {
					subject.Roles = append(subject.Roles, s)
				}
			}
		}
		if groupsRaw, ok := subjectRaw["groups"].([]interface{}); ok {
			for _, g := range groupsRaw {
				if s, ok := g.(string); ok {
					subject.Groups = append(subject.Groups, s)
				}
			}
		}
	} else if subjectStr, ok := args["subject"].(string); ok {
		subject.ID = subjectStr
	}

	check := &iam.CheckRequest{
		Subject:  subject,
		Action:   getString(args, "action"),
		Resource: getString(args, "resource"),
	}

	if ctxMap, ok := args["context"].(map[string]interface{}); ok {
		check.Context = ctxMap
	}

	req := &service.TestPolicyRequest{
		Check: check,
	}

	resp, err := iamSvc.TestPolicy(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// =============================================================================
// Execution Handlers - Applications
// =============================================================================

func (r *ToolRegistry) executeIAMAppRegister(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.RegisterAppRequest{
		TenantID:                getString(args, "tenant_id"),
		Name:                    getString(args, "name"),
		ResourcePrefix:          getString(args, "resource_prefix"),
		TokenEndpointAuthMethod: getString(args, "token_endpoint_auth_method"),
		JWKSURI:                 getString(args, "jwks_uri"),
		JWKS:                    getString(args, "jwks"),
	}

	if urisRaw, ok := args["redirect_uris"].([]interface{}); ok {
		req.RedirectURIs = make([]string, len(urisRaw))
		for i, u := range urisRaw {
			if str, ok := u.(string); ok {
				req.RedirectURIs[i] = str
			}
		}
	}

	if grantTypesRaw, ok := args["grant_types"].([]interface{}); ok {
		req.GrantTypes = make([]string, len(grantTypesRaw))
		for i, g := range grantTypesRaw {
			if str, ok := g.(string); ok {
				req.GrantTypes[i] = str
			}
		}
	}

	if respTypesRaw, ok := args["response_types"].([]interface{}); ok {
		req.ResponseTypes = make([]string, len(respTypesRaw))
		for i, rt := range respTypesRaw {
			if str, ok := rt.(string); ok {
				req.ResponseTypes[i] = str
			}
		}
	}

	resp, err := iamSvc.RegisterApp(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMAppGet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.GetAppRequest{
		ClientID: getString(args, "client_id"),
	}

	resp, err := iamSvc.GetApp(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// AppUpdateArgsError reports quicbaas_iam_app_update arguments that do not
// decode into an update request. It classifies as invalid input.
type AppUpdateArgsError struct {
	Cause error
}

// Error implements the error interface.
func (e *AppUpdateArgsError) Error() string {
	return "iam.app.update: invalid arguments: " + e.Cause.Error()
}

// Unwrap returns the decode error.
func (e *AppUpdateArgsError) Unwrap() error {
	return e.Cause
}

// ErrorCode classifies the error as invalid input for the MCP tool result.
func (e *AppUpdateArgsError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrInvalidInput
}

func (r *ToolRegistry) executeIAMAppUpdate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	// Every argument the request knows is carried to the app manager, which
	// applies it or refuses it with AppFieldNotStoredError; none is dropped.
	data, err := json.Marshal(args)
	if err != nil {
		return nil, &AppUpdateArgsError{Cause: err}
	}
	req := &service.UpdateAppRequest{}
	if err := json.Unmarshal(data, req); err != nil {
		return nil, &AppUpdateArgsError{Cause: err}
	}

	resp, err := iamSvc.UpdateApp(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMAppDelete(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	req := &service.DeleteAppRequest{
		ClientID: getString(args, "client_id"),
	}

	resp, err := iamSvc.DeleteApp(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMAppList(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	ints := newIntArgReader(args)
	limit := ints.IntOr("limit", 100)
	offset := ints.Int("offset")
	if err := ints.Err(); err != nil {
		return nil, err
	}

	req := &service.ListAppsRequest{
		TenantID: getString(args, "tenant_id"),
		Limit:    limit,
		Offset:   offset,
	}

	if filterRaw, ok := args["filter"].(map[string]interface{}); ok {
		req.Filter = filterRaw
	}

	resp, err := iamSvc.ListApps(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeIAMAppRotateSecret(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	clientID := getString(args, "client_id")
	req := &service.RotateAppSecretRequest{
		ClientID: clientID,
	}

	resp, err := iamSvc.RotateAppSecret(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(map[string]interface{}{
		"client_id":     clientID,
		"client_secret": resp.ClientSecret,
		"timestamp":     resp.Timestamp,
	})
}

// =============================================================================
// Policy Validate Handler
// =============================================================================

func (r *ToolRegistry) executeIAMPolicyValidate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	iamSvc, err := r.getIAMService()
	if err != nil {
		return nil, err
	}

	policyRaw, ok := args["policy"].(map[string]interface{})
	if !ok {
		return nil, api.NewInvalidTypeError("policy", "an object")
	}

	tenantID := getString(args, "tenant_id")

	// Try direct parse as server-format policy first
	policy := &iam.Policy{}
	if parseErr := parseJSONObject(policyRaw, policy); parseErr != nil {
		return nil, api.NewInvalidFormatError("policy", parseErr)
	}

	// If the policy doesn't have apiVersion, try parsing from SDK format
	name := getString(args, "name")
	if policy.APIVersion == "" {
		var bodyName string
		policy, bodyName, err = buildPolicyFromSDKFormat(withoutSDKPolicyRecordKeys(policyRaw), tenantID)
		if err != nil {
			return nil, err
		}
		// Validate what Create would store: the body's name applies when
		// no name is given.
		if name == "" {
			name = bodyName
		}
	} else if policy, err = decodePolicyDocument(policyRaw); err != nil {
		return nil, err
	}

	req := &service.ValidatePolicyRequest{
		Policy: policy,
		Name:   name,
	}

	resp, err := iamSvc.ValidatePolicy(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// =============================================================================
// Audit Query/Get/Delete Handlers
// =============================================================================

// auditLoggerAccessor provides access to the audit logger from the QuicBaaS service.
type auditLoggerAccessor interface {
	GetAuditLogger(ctx context.Context) (iam.AuditLogger, error)
}

// getAuditLogger retrieves the audit logger from the QuicBaaS service.
func (r *ToolRegistry) getAuditLogger(ctx context.Context) (iam.AuditLogger, error) {
	accessor, ok := r.service.(auditLoggerAccessor)
	if !ok {
		return nil, api.NewServiceUnavailableError("audit")
	}
	logger, err := accessor.GetAuditLogger(ctx)
	if err != nil {
		return nil, api.NewOperationFailedError("get audit logger", err)
	}
	if logger == nil {
		return nil, api.NewServiceUnavailableError("audit")
	}
	return logger, nil
}

func (r *ToolRegistry) executeIAMAuditQuery(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	auditLogger, err := r.getAuditLogger(ctx)
	if err != nil {
		return nil, err
	}

	filter := &iam.AuditFilter{
		TenantID: getString(args, "tenant_id"),
	}

	if category := getString(args, "category"); category != "" {
		filter.Categories = []iam.AuditCategory{iam.AuditCategory(category)}
	}
	if outcome := getString(args, "outcome"); outcome != "" {
		filter.Outcomes = []iam.AuditOutcome{iam.AuditOutcome(outcome)}
	}
	if actorID := getString(args, "actor_id"); actorID != "" {
		filter.ActorID = actorID
	}
	if resourceID := getString(args, "resource_id"); resourceID != "" {
		filter.ResourceID = resourceID
	}

	ints := newIntArgReader(args)
	limit := ints.IntOr("limit", 100)
	offset := ints.Int("offset")
	if err := ints.Err(); err != nil {
		return nil, err
	}
	filter.Limit = limit
	filter.Offset = offset

	if startTime := getString(args, "start_time"); startTime != "" {
		if t, parseErr := time.Parse(time.RFC3339, startTime); parseErr == nil {
			filter.StartTime = &t
		}
	}
	if endTime := getString(args, "end_time"); endTime != "" {
		if t, parseErr := time.Parse(time.RFC3339, endTime); parseErr == nil {
			filter.EndTime = &t
		}
	}

	events, total, err := auditLogger.Query(ctx, filter)
	if err != nil {
		return nil, err
	}

	return marshalResult(map[string]interface{}{
		"events":    events,
		"total":     total,
		"timestamp": time.Now(),
	})
}

func (r *ToolRegistry) executeIAMAuditGet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	auditLogger, err := r.getAuditLogger(ctx)
	if err != nil {
		return nil, err
	}

	tenantID := getString(args, "tenant_id")
	eventID := getString(args, "event_id")

	event, err := auditLogger.GetEvent(ctx, tenantID, eventID)
	if err != nil {
		return nil, &AuditEventGetError{EventID: eventID, Cause: err}
	}
	return marshalResult(event)
}

func (r *ToolRegistry) executeIAMAuditDelete(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	// DeleteOlderThan has no dry run and no event-type filter, so a call
	// asking for either is refused before anything is deleted. A dry_run
	// that is not a JSON boolean is refused too, never read as false.
	dryRun, err := getStrictBool(args, "dry_run")
	if err != nil {
		return nil, err
	}
	err = iamsdk.RefuseUnsupportedAuditDeleteScope(dryRun, auditDeleteEventTypeCount(args))
	if err != nil {
		return nil, err
	}

	auditLogger, err := r.getAuditLogger(ctx)
	if err != nil {
		return nil, err
	}

	tenantID := getString(args, "tenant_id")
	if err := r.requireAuditDeletePermission(ctx, tenantID); err != nil {
		return nil, err
	}

	beforeStr := getString(args, "before")
	before, parseErr := time.Parse(time.RFC3339, beforeStr)
	if parseErr != nil {
		return nil, api.NewInvalidFormatError("before", parseErr)
	}

	// The audit record is append-only (pkg/server/node_audit_logger.go
	// DeleteOlderThan is a no-op on the node's chain), so an authorized
	// delete removes nothing on every transport, whichever logger the
	// service provides; before is still validated above.
	_ = auditLogger
	_ = before
	return marshalResult(map[string]interface{}{
		"deleted":   0,
		"timestamp": time.Now(),
	})
}

// auditDeleteEventTypeCount counts the event types an audit delete asks to
// be scoped to. The SDK encodes AuditEventType as an integer, so every entry
// counts whatever its JSON type; any other non-nil value counts as one.
func auditDeleteEventTypeCount(args map[string]interface{}) int {
	switch v := args["event_types"].(type) {
	case nil:
		return 0
	case []interface{}:
		return len(v)
	case []string:
		return len(v)
	default:
		return 1
	}
}

// requireAuditDeletePermission requires audit_events:delete on tenantID for the
// authenticated subject, as REST DeleteOldAuditEvents and the embedded
// transport do. The tool's route permission is also audit_events:delete; this
// second check, against the target tenant, is defence in depth. It fails
// closed when no authenticated subject is bound.
func (r *ToolRegistry) requireAuditDeletePermission(ctx context.Context, tenantID string) error {
	const op = "mcp.iam.audit.delete"
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated || subject.ID == "" {
		return api.NewInsufficientPermissionsError(op)
	}
	mgr, err := r.getAdminManager(ctx)
	if err != nil {
		return err
	}
	resp, err := mgr.CheckPermission(ctx, &iam.AdminCheckRequest{
		UserID:       subject.UserID,
		Permission:   iam.PermAuditDelete,
		TenantID:     tenantID,
		ResourceType: "audit",
	})
	if err != nil {
		// A target outside the caller's tenant is refused by the check
		// itself; it is the same denial as a missing grant.
		if qberrors.Code(err) == qberrors.ErrForbidden {
			return api.NewInsufficientPermissionsError(op)
		}
		return err
	}
	if resp == nil || !resp.Allowed {
		return api.NewInsufficientPermissionsError(op)
	}
	return nil
}

// =============================================================================
// Audit Tools
// =============================================================================

func (r *ToolRegistry) registerAuditTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_audit_query",
		Description: "Query audit events with filters",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID to query audit events for",
				},
				"category": map[string]interface{}{
					"type":        "string",
					"description": "Filter by audit category (authentication, authorization, management, data_access, security)",
				},
				"outcome": map[string]interface{}{
					"type":        "string",
					"description": "Filter by outcome (success, failure, error)",
				},
				"actor_id": map[string]interface{}{
					"type":        "string",
					"description": "Filter by actor user ID",
				},
				"resource_id": map[string]interface{}{
					"type":        "string",
					"description": "Filter by resource ID",
				},
				"start_time": map[string]interface{}{
					"type":        "string",
					"description": "Start time in RFC3339 format",
					"format":      "date-time",
				},
				"end_time": map[string]interface{}{
					"type":        "string",
					"description": "End time in RFC3339 format",
					"format":      "date-time",
				},
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum number of results",
					"default":     100,
				},
				"offset": map[string]interface{}{
					"type":        "integer",
					"description": "Number of results to skip",
					"default":     0,
				},
			},
			"required": []string{"tenant_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_audit_get",
		Description: "Get a specific audit event by ID",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID",
				},
				"event_id": map[string]interface{}{
					"type":        "string",
					"description": "Audit event ID",
				},
			},
			"required": []string{"tenant_id", "event_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_audit_delete",
		Description: "Delete audit events older than a specified time",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID",
				},
				"before": map[string]interface{}{
					"type":        "string",
					"description": "Delete events before this time (RFC3339 format)",
					"format":      "date-time",
				},
				"dry_run": map[string]interface{}{
					"type":        "boolean",
					"description": "Unsupported: true is refused, as is any non-boolean value",
				},
			},
			"required": []string{"tenant_id", "before"},
		},
	})
}

// convertStringNumerics converts string values that look like numbers to their
// numeric equivalents. This is needed when the SDK sends settings as
// map[string]string but the server struct expects int/bool fields.
func convertStringNumerics(m map[string]interface{}) map[string]interface{} {
	result := make(map[string]interface{}, len(m))
	for k, v := range m {
		if strVal, ok := v.(string); ok {
			// Try integer
			if intVal, err := strconv.Atoi(strVal); err == nil {
				result[k] = intVal
				continue
			}
			// Try boolean
			if strVal == "true" {
				result[k] = true
				continue
			}
			if strVal == "false" {
				result[k] = false
				continue
			}
		}
		result[k] = v
	}
	return result
}

// AuditEventGetError indicates a failure to retrieve an audit event by ID.
type AuditEventGetError struct {
	EventID string
	Cause   error
}

// Error implements the error interface.
func (e *AuditEventGetError) Error() string {
	return "audit event " + e.EventID + ": " + e.Cause.Error()
}

// Unwrap returns the underlying cause for errors.Is/As support.
func (e *AuditEventGetError) Unwrap() error {
	return e.Cause
}

// stringSlice keeps the string members of a JSON array, which is what every
// enum-valued MCP array field carries.
func stringSlice(in []interface{}) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		if str, ok := v.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

// stringAttributes converts an MCP attribute object into the store's
// string-valued map, REFUSING any value that is not a string.
//
// The alternative — keeping the strings and discarding the rest — accepts a
// request and persists less than it asked for. For authorization attributes
// that is not a lossy convenience: a policy evaluated over the subset that
// survived is a different policy from the one the caller wrote, and nothing in
// the response says so.
func stringAttributes(in map[string]interface{}) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for k, v := range in {
		str, ok := v.(string)
		if !ok {
			return nil, api.NewInvalidInputError(
				"attributes." + k + " must be a string; attribute values are stored as strings")
		}
		out[k] = str
	}
	return out, nil
}

// TenantEngineObjectError indicates a malformed engine provisioning object on
// a tenant-create request. It is a distinct type because the alternative —
// ignoring the field — turns an explicit override into engine defaults, and a
// mistyped key into an all-defaults override, neither of which the caller
// asked for.
type TenantEngineObjectError struct {
	Field  string
	Reason string
	Cause  error
}

// Error implements the error interface.
func (e *TenantEngineObjectError) Error() string {
	msg := "iam.tenant.create: " + e.Field + ": " + e.Reason
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the underlying cause for errors.Is/As support.
func (e *TenantEngineObjectError) Unwrap() error {
	return e.Cause
}

// decodeTenantEngineObject strictly decodes one engine provisioning object out
// of the tool arguments into dst, reporting whether the caller supplied it.
//
// Decoding is strict about unknown fields on purpose: these objects are
// overrides whose ABSENCE means "keep the engine's configured defaults", so a
// mistyped key (max_databasses) would otherwise decode to an empty override
// and quietly replace the engine's defaults with an all-defaults, all-denied
// set. Numeric strings are normalized first because a model frequently quotes
// its numbers, and dropping those would zero every limit just as silently.
func decodeTenantEngineObject(args map[string]interface{}, field string, dst interface{}) (bool, error) {
	raw, present := args[field]
	if !present || raw == nil {
		return false, nil
	}
	obj, ok := raw.(map[string]interface{})
	if !ok {
		return false, &TenantEngineObjectError{Field: field, Reason: "expected a JSON object"}
	}

	data, err := json.Marshal(convertStringNumerics(obj))
	if err != nil {
		return false, &TenantEngineObjectError{Field: field, Reason: "is not encodable", Cause: err}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return false, &TenantEngineObjectError{Field: field, Reason: "does not match the expected shape", Cause: err}
	}
	return true, nil
}
