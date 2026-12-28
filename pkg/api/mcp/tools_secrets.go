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
	"context"
	"encoding/base64"
	"math"
	"strings"
	"time"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/conv"
)

func (r *ToolRegistry) registerSecretsTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_store",
		Description: "Store a secret with optional metadata and automatic encryption",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"secret_id": map[string]interface{}{
					"type":        "string",
					"description": "Secret identifier (optional for new secrets)",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Human-readable secret name",
				},
				"description": map[string]interface{}{
					"type":        "string",
					"description": "Secret description",
				},
				"data": map[string]interface{}{
					"type":        "string",
					"description": "Base64-encoded secret data",
				},
				"metadata": map[string]interface{}{
					"type":        "object",
					"description": "Version-specific metadata",
				},
				"tags": map[string]interface{}{
					"type":        "object",
					"description": "User-defined tags",
				},
				"expires_at": map[string]interface{}{
					"type":        "string",
					"description": "RFC 3339 timestamp for version expiration",
				},
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID for tenant-specific encryption key",
				},
				"key_id": map[string]interface{}{
					"type":        "string",
					"description": "Custom key identifier for encryption",
				},
				"algorithm": map[string]interface{}{
					"type":        "string",
					"description": "Encryption algorithm (e.g., AES-256-GCM, AES-128-GCM, CHACHA20-POLY1305)",
				},
			},
			"required": []string{"name", "data"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_get",
		Description: "Retrieve the latest version of a secret",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"secret_id": map[string]interface{}{
					"type":        "string",
					"description": "Secret identifier",
				},
				"version": map[string]interface{}{
					"type":        "integer",
					"description": "Specific version to retrieve (optional, defaults to latest)",
				},
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID for tenant-specific encryption key",
				},
			},
			"required": []string{"secret_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_list",
		Description: "List all secrets accessible to the authenticated user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum number of results",
					"default":     100,
				},
				"cursor": map[string]interface{}{
					"type":        "string",
					"description": "Pagination cursor",
				},
				"filter": map[string]interface{}{
					"type":        "object",
					"description": "Path prefix under the key \"prefix\"; no other key is applied",
				},
			},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_delete",
		Description: "Delete a secret (soft delete by default)",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"secret_id": map[string]interface{}{
					"type":        "string",
					"description": "Secret identifier",
				},
				"permanently_delete": map[string]interface{}{
					"type":        "boolean",
					"description": "Bypass soft-delete and permanently remove",
					"default":     false,
				},
			},
			"required": []string{"secret_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_versions",
		Description: "List all versions of a secret",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"secret_id": map[string]interface{}{
					"type":        "string",
					"description": "Secret identifier",
				},
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum number of results",
					"default":     100,
				},
				"cursor": map[string]interface{}{
					"type":        "string",
					"description": "Pagination cursor",
				},
			},
			"required": []string{"secret_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_rollback",
		Description: "Roll back to a previous version of a secret",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"secret_id": map[string]interface{}{
					"type":        "string",
					"description": "Secret identifier",
				},
				"target_version": map[string]interface{}{
					"type":        "integer",
					"description": "Version to roll back to",
				},
			},
			"required": []string{"secret_id", "target_version"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_rotate",
		Description: "Manually rotate a secret to a new value",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"secret_id": map[string]interface{}{
					"type":        "string",
					"description": "Secret identifier",
				},
				"new_data": map[string]interface{}{
					"type":        "string",
					"description": "Base64-encoded new secret data",
				},
				"metadata": map[string]interface{}{
					"type":        "object",
					"description": "Version-specific metadata",
				},
			},
			"required": []string{"secret_id", "new_data"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_set_rotation_policy",
		Description: "Set or update the automatic rotation policy for a secret",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"secret_id": map[string]interface{}{
					"type":        "string",
					"description": "Secret identifier",
				},
				"policy": map[string]interface{}{
					"type":        "object",
					"description": "Rotation policy configuration",
					"properties": map[string]interface{}{
						"enabled": map[string]interface{}{
							"type":        "boolean",
							"description": "Enable automatic rotation",
						},
						"interval": map[string]interface{}{
							"type":        "string",
							"description": "Rotation interval (e.g., '24h', '7d')",
						},
						"retain_versions": map[string]interface{}{
							"type":        "integer",
							"description": "Number of old versions to keep",
						},
						"rotation_lambda": map[string]interface{}{
							"type":        "string",
							"description": "Function ARN to call during rotation",
						},
					},
				},
			},
			"required": []string{"secret_id", "policy"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_get_rotation_policy",
		Description: "Retrieve the current rotation policy for a secret",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"secret_id": map[string]interface{}{
					"type":        "string",
					"description": "Secret identifier",
				},
			},
			"required": []string{"secret_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_get_prefix",
		Description: "Retrieve all secrets matching a path prefix for bulk operations",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"prefix": map[string]interface{}{
					"type":        "string",
					"description": "Path prefix to match (e.g., 'apps/myapp/')",
				},
				"include_data": map[string]interface{}{
					"type":        "boolean",
					"description": "Include secret data in response (default true)",
					"default":     true,
				},
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum number of secrets to return",
					"default":     100,
				},
				"cursor": map[string]interface{}{
					"type":        "string",
					"description": "Pagination cursor for fetching next page",
				},
			},
			"required": []string{"prefix"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_watch",
		Description: "Watch for real-time changes to secrets under a prefix",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"prefix": map[string]interface{}{
					"type":        "string",
					"description": "Path prefix to watch (e.g., 'apps/myapp/')",
				},
				"start_version": map[string]interface{}{
					"type":        "integer",
					"description": "Must be 0: a watch starts from the current state, and any other value is refused",
					"default":     0,
				},
				"timeout_seconds": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum time to wait for changes in seconds (0 for indefinite)",
					"default":     30,
				},
			},
			"required": []string{"prefix"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_secrets_update_status",
		Description: "Update the status of a secret (e.g., enable, disable, deprecate)",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"secret_id": map[string]interface{}{
					"type":        "string",
					"description": "Secret identifier",
				},
				"status": map[string]interface{}{
					"type":        "string",
					"description": "New status for the secret (active, inactive, deprecated)",
				},
			},
			"required": []string{"secret_id", "status"},
		},
	})
	r.registerSecretsEnsureTool()
	for _, tool := range r.tools {
		if strings.HasPrefix(tool.Name, "quicbaas_secrets_") {
			declareNamedTenant(tool.InputSchema)
		}
	}
}

// declareNamedTenant declares the optional string tenant_id argument every
// KV and secrets tool reads (namedTenantArgument), so a client learns from
// the schema that the target tenant is a string. A schema that already
// declares tenant_id keeps its own description.
func declareNamedTenant(schema map[string]interface{}) {
	props, ok := schema["properties"].(map[string]interface{})
	if !ok {
		return
	}
	if _, declared := props["tenant_id"]; declared {
		return
	}
	props["tenant_id"] = map[string]interface{}{
		"type":        "string",
		"description": "Tenant the call targets; any tenant but the caller's own is refused",
	}
}

// namedTenantArgument returns the tool's tenant_id argument. An omitted
// or null argument names no tenant; a present argument that is not a string
// is refused with an invalid-type error, so a malformed target never falls
// back to the caller's own tenant.
func namedTenantArgument(args map[string]interface{}) (string, error) {
	v, present := args["tenant_id"]
	if !present || v == nil {
		return "", nil
	}
	requested, ok := v.(string)
	if !ok {
		return "", api.NewInvalidTypeError("tenant_id", "a string")
	}
	return requested, nil
}

// secretsNamedTenant resolves the tool's tenant_id argument as
// tenantctx.ContextForTarget allows: the caller's own tenant runs the call in
// the caller's tenant; any other tenant, for every caller including the
// system tenant, is refused with an ErrForbidden error. A call that names no
// tenant runs on ctx unchanged and returns an empty tenant; a malformed
// tenant_id is refused (namedTenantArgument).
func secretsNamedTenant(ctx context.Context, args map[string]interface{}) (context.Context, string, error) {
	requested, err := namedTenantArgument(args)
	if err != nil || requested == "" {
		return ctx, "", err
	}
	return tenantctx.ContextForTarget(ctx, "mcp.secrets", requested)
}

// kvNamedTenant resolves the KV tool's tenant_id argument as
// tenantctx.ContextForTarget allows: the caller's own tenant runs the call in
// the caller's tenant; any other tenant, for every caller including the
// system tenant, is refused with an ErrForbidden error before the store is
// reached. A call that names no tenant runs on ctx unchanged; a malformed
// tenant_id is refused (namedTenantArgument).
func kvNamedTenant(ctx context.Context, args map[string]interface{}) (context.Context, error) {
	requested, err := namedTenantArgument(args)
	if err != nil || requested == "" {
		return ctx, err
	}
	ctx, _, err = tenantctx.ContextForTarget(ctx, "mcp.kv", requested)
	return ctx, err
}

func (r *ToolRegistry) executeSecretsStore(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, tenantID, err := secretsNamedTenant(ctx, args)
	if err != nil {
		return nil, err
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	var metadata map[string]string
	if metaRaw, ok := args["metadata"].(map[string]interface{}); ok {
		metadata = make(map[string]string)
		for k, v := range metaRaw {
			if str, ok := v.(string); ok {
				metadata[k] = str
			}
		}
	}

	var tags map[string]string
	if tagsRaw, ok := args["tags"].(map[string]interface{}); ok {
		tags = make(map[string]string)
		for k, v := range tagsRaw {
			if str, ok := v.(string); ok {
				tags[k] = str
			}
		}
	}

	// Decode base64-encoded secret data
	dataB64 := getString(args, "data")
	data, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil {
		return nil, api.NewInvalidBase64Error("data", err)
	}

	var expiresAt *time.Time
	if raw, ok := args["expires_at"]; ok {
		value, isString := raw.(string)
		if !isString {
			return nil, api.NewInvalidTypeError("expires_at", "string")
		}
		if value != "" {
			parsed, err := time.Parse(time.RFC3339, value)
			if err != nil {
				return nil, api.NewInvalidFormatError("expires_at", err)
			}
			expiresAt = &parsed
		}
	}

	req := &service.StoreSecretRequest{
		SecretID:    getString(args, "secret_id"),
		Name:        getString(args, "name"),
		Description: getString(args, "description"),
		Data:        data,
		Metadata:    metadata,
		Tags:        tags,
		ExpiresAt:   expiresAt,
		TenantID:    tenantID,
		KeyID:       getString(args, "key_id"),
		Algorithm:   getString(args, "algorithm"),
	}

	resp, err := secretsSvc.StoreSecret(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsGet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, err := secretsNamedTenant(ctx, args)
	if err != nil {
		return nil, err
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	req := &service.GetSecretRequest{
		SecretID: getString(args, "secret_id"),
		Version:  getUint64(args, "version"),
	}

	resp, err := secretsSvc.GetSecret(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsList(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	var filter map[string]string
	if filterRaw, ok := args["filter"].(map[string]interface{}); ok {
		filter = make(map[string]string)
		for k, v := range filterRaw {
			if str, ok := v.(string); ok {
				filter[k] = str
			}
		}
	}

	ints := newIntArgReader(args)
	req := &service.ListSecretsRequest{
		Limit:  ints.Int("limit"),
		Cursor: getString(args, "cursor"),
		Filter: filter,
	}
	if err := ints.Err(); err != nil {
		return nil, err
	}

	resp, err := secretsSvc.ListSecrets(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsDelete(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	req := &service.DeleteSecretRequest{
		SecretID:          getString(args, "secret_id"),
		PermanentlyDelete: getBool(args, "permanently_delete"),
	}

	resp, err := secretsSvc.DeleteSecret(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsVersions(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	ints := newIntArgReader(args)
	req := &service.ListSecretVersionsRequest{
		SecretID: getString(args, "secret_id"),
		Limit:    ints.Int("limit"),
		Cursor:   getString(args, "cursor"),
	}
	if err := ints.Err(); err != nil {
		return nil, err
	}

	resp, err := secretsSvc.ListSecretVersions(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsRollback(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	req := &service.RollbackSecretRequest{
		SecretID:      getString(args, "secret_id"),
		TargetVersion: getUint64(args, "target_version"),
	}

	resp, err := secretsSvc.RollbackSecret(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsRotate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	var metadata map[string]string
	if metaRaw, ok := args["metadata"].(map[string]interface{}); ok {
		metadata = make(map[string]string)
		for k, v := range metaRaw {
			if str, ok := v.(string); ok {
				metadata[k] = str
			}
		}
	}

	// Decode base64-encoded new data
	newDataB64 := getString(args, "new_data")
	newData, err := base64.StdEncoding.DecodeString(newDataB64)
	if err != nil {
		return nil, api.NewInvalidBase64Error("new_data", err)
	}

	req := &service.RotateSecretRequest{
		SecretID: getString(args, "secret_id"),
		NewData:  newData,
		Metadata: metadata,
	}

	resp, err := secretsSvc.RotateSecret(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsSetRotationPolicy(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	secretID := getString(args, "secret_id")
	if secretID == "" {
		return nil, api.NewRequiredFieldError("secret_id")
	}

	rawPolicy, ok := args["policy"].(map[string]interface{})
	if !ok {
		return nil, api.NewInvalidTypeError("policy", "an object")
	}

	policy, err := decodeSecretRotationPolicy(rawPolicy)
	if err != nil {
		return nil, err
	}

	req := &service.SetRotationPolicyRequest{
		SecretID: secretID,
		Policy:   policy,
	}

	resp, err := secretsSvc.SetRotationPolicy(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

// rotationPolicyDecodeOp names the operation in rotation policy decode errors.
const rotationPolicyDecodeOp = "mcp.secrets_set_rotation_policy"

// rotationPolicyFieldDecoder stores one policy field, given as its decoded
// JSON value, into the service policy.
type rotationPolicyFieldDecoder func(policy *service.SecretRotationPolicy, value interface{}) error

// rotationPolicyFieldDecoders holds one decoder per policy field the
// quicbaas_secrets_set_rotation_policy schema declares. next_rotation is not
// declared: the service schedules it.
var rotationPolicyFieldDecoders = map[string]rotationPolicyFieldDecoder{
	"enabled":         decodeRotationPolicyEnabled,
	"interval":        decodeRotationPolicyInterval,
	"retain_versions": decodeRotationPolicyRetainVersions,
	"rotation_lambda": decodeRotationPolicyLambda,
}

// decodeSecretRotationPolicy builds the service policy from the tool's policy
// object. It refuses a field the schema does not declare and a field of the
// wrong type.
func decodeSecretRotationPolicy(raw map[string]interface{}) (*service.SecretRotationPolicy, error) {
	policy := &service.SecretRotationPolicy{}
	for field, value := range raw {
		decode, ok := rotationPolicyFieldDecoders[field]
		if !ok {
			return nil, api.NewUnsupportedValueError(rotationPolicyDecodeOp, "policy field", field)
		}
		if err := decode(policy, value); err != nil {
			return nil, err
		}
	}
	return policy, nil
}

func decodeRotationPolicyEnabled(policy *service.SecretRotationPolicy, value interface{}) error {
	enabled, ok := value.(bool)
	if !ok {
		return api.NewInvalidTypeError("policy.enabled", "a boolean")
	}
	policy.Enabled = enabled
	return nil
}

func decodeRotationPolicyInterval(policy *service.SecretRotationPolicy, value interface{}) error {
	text, ok := value.(string)
	if !ok {
		return api.NewInvalidTypeError("policy.interval", "a duration string")
	}
	interval, err := time.ParseDuration(text)
	if err != nil {
		return api.NewInvalidFormatError("policy.interval", err)
	}
	policy.Interval = interval
	return nil
}

func decodeRotationPolicyRetainVersions(policy *service.SecretRotationPolicy, value interface{}) error {
	switch n := value.(type) {
	case int:
		policy.RetainVersions = n
		return nil
	case float64:
		// JSON numbers decode as float64: accept only whole values an int holds.
		if n == math.Trunc(n) {
			if versions, err := conv.SafeFloat64ToInt(n); err == nil {
				policy.RetainVersions = versions
				return nil
			}
		}
	}
	return api.NewInvalidTypeError("policy.retain_versions", "an integer")
}

func decodeRotationPolicyLambda(policy *service.SecretRotationPolicy, value interface{}) error {
	lambda, ok := value.(string)
	if !ok {
		return api.NewInvalidTypeError("policy.rotation_lambda", "a string")
	}
	policy.RotationLambda = lambda
	return nil
}

func (r *ToolRegistry) executeSecretsGetRotationPolicy(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	req := &service.GetRotationPolicyRequest{
		SecretID: getString(args, "secret_id"),
	}

	resp, err := secretsSvc.GetRotationPolicy(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsGetPrefix(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	includeData := true
	if v, ok := args["include_data"].(bool); ok {
		includeData = v
	}

	ints := newIntArgReader(args)
	limit := ints.IntOr("limit", 100)
	if err := ints.Err(); err != nil {
		return nil, err
	}

	req := &service.GetSecretsByPrefixRequest{
		Prefix:      getString(args, "prefix"),
		IncludeData: includeData,
		Limit:       limit,
		Cursor:      getString(args, "cursor"),
	}

	resp, err := secretsSvc.GetSecretsByPrefix(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsUpdateStatus(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	req := &service.UpdateSecretStatusRequest{
		SecretID: getString(args, "secret_id"),
		Status:   service.SecretStatus(getString(args, "status")),
	}

	resp, err := secretsSvc.UpdateSecretStatus(ctx, req)
	if err != nil {
		return nil, err
	}
	return marshalResult(resp)
}

func (r *ToolRegistry) executeSecretsWatch(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ctx, _, tenantErr := secretsNamedTenant(ctx, args)
	if tenantErr != nil {
		return nil, tenantErr
	}
	secretsSvc := r.service.Secrets()
	if secretsSvc == nil {
		return nil, api.NewServiceUnavailableError("secrets")
	}

	ints := newIntArgReader(args)
	timeoutSeconds := ints.Int64("timeout_seconds")
	if timeoutSeconds == 0 {
		timeoutSeconds = 30
	}

	req := &service.WatchSecretsRequest{
		Prefix:       getString(args, "prefix"),
		StartVersion: ints.Int64("start_version"),
	}
	if err := ints.Err(); err != nil {
		return nil, err
	}
	timeout, err := conv.SafeSecondsToDuration(timeoutSeconds)
	if err != nil {
		return nil, newIntArgError("timeout_seconds", err)
	}

	// Create a context with timeout if specified
	watchCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		watchCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	ch, err := secretsSvc.WatchSecretsByPrefix(watchCtx, req)
	if err != nil {
		return nil, err
	}

	// Collect changes until timeout or context cancellation
	var changes []*service.SecretChange
	for {
		select {
		case change, ok := <-ch:
			if !ok {
				// Channel closed, return collected changes
				return marshalResult(map[string]interface{}{
					"changes": changes,
					"count":   len(changes),
				})
			}
			changes = append(changes, change)
		case <-watchCtx.Done():
			// Timeout or cancellation, return collected changes
			return marshalResult(map[string]interface{}{
				"changes": changes,
				"count":   len(changes),
			})
		}
	}
}
