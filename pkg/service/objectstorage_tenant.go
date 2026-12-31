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

// Package service provides the unified service facade for QuicBaaS.
// This file implements multi-tenant object storage isolation. A tenant caller's
// object keys are stored in the catalog as "tenant/{tenantID}/{key}", so two
// tenants can use the same key without colliding, and keys are returned to the
// caller with that prefix removed. The system scope uses keys as given and so
// sees the stored, tenant-scoped keys.
package service

import (
	"context"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// osTenantPrefix is the storage prefix for tenant-scoped object keys. It is
// the catalog's tenant namespace prefix, so a stored key
// tenant/{tenant}/{namespace}:{path} is one the catalog accepts.
const osTenantPrefix = catalog.TenantNamespacePrefix

// osTenantSeparator follows the tenant ID in the object storage namespace.
const osTenantSeparator = "/"

// osTenantScopedKey returns a tenant-scoped object key if tenantID is non-empty.
// For single-tenant mode (empty tenantID), the key is returned as-is.
// Format: "tenant/{tenantID}/{key}".
func osTenantScopedKey(tenantID, key string) string {
	if tenantID == "" {
		return key
	}
	return osTenantPrefix + tenantID + osTenantSeparator + key
}

// osTenantStripKey removes the tenant prefix from an object key.
// If the key doesn't have a tenant prefix, it is returned as-is.
func osTenantStripKey(tenantID, key string) string {
	if tenantID == "" {
		return key
	}
	prefix := osTenantPrefix + tenantID + osTenantSeparator
	return strings.TrimPrefix(key, prefix)
}

// osTenantKeyBelongsTo checks if an object key belongs to the given tenant.
// For single-tenant mode (empty tenantID), all keys belong.
// For multi-tenant mode, the key must have the matching tenant prefix.
func osTenantKeyBelongsTo(tenantID, key string) bool {
	if tenantID == "" {
		return true
	}
	prefix := osTenantPrefix + tenantID + osTenantSeparator
	return strings.HasPrefix(key, prefix)
}

// osTenantListPrefix returns the prefix to use when listing objects for a tenant.
// For single-tenant mode, returns empty string (list all).
// For multi-tenant mode, returns "tenant/{tenantID}/".
func osTenantListPrefix(tenantID string) string {
	if tenantID == "" {
		return ""
	}
	return osTenantPrefix + tenantID + osTenantSeparator
}

// osTenantScopedBucket returns a tenant-scoped bucket name if tenantID is non-empty.
// For single-tenant mode (empty tenantID), the bucket name is returned as-is.
// Format: "tenant/{tenantID}/{bucket}".
func osTenantScopedBucket(tenantID, bucket string) string {
	if tenantID == "" {
		return bucket
	}
	return osTenantPrefix + tenantID + osTenantSeparator + bucket
}

// osTenantStripBucket removes the tenant prefix from a bucket name.
// If the bucket name doesn't have a tenant prefix, it is returned as-is.
func osTenantStripBucket(tenantID, bucket string) string {
	if tenantID == "" {
		return bucket
	}
	prefix := osTenantPrefix + tenantID + osTenantSeparator
	return strings.TrimPrefix(bucket, prefix)
}

// osTenantBucketBelongsTo checks if a bucket name belongs to the given tenant.
// For single-tenant mode (empty tenantID), all buckets belong.
// For multi-tenant mode, the bucket must have the matching tenant prefix.
func osTenantBucketBelongsTo(tenantID, bucket string) bool {
	if tenantID == "" {
		return true
	}
	prefix := osTenantPrefix + tenantID + osTenantSeparator
	return strings.HasPrefix(bucket, prefix)
}

// osEnforceTenantAccess validates that the requesting tenant has access to the object.
// Returns nil if access is allowed, or an error if the tenant doesn't own the object.
func osEnforceTenantAccess(tenantID, key, operation string) error {
	if tenantID == "" {
		return nil // Single-tenant mode, no access control
	}
	if !osTenantKeyBelongsTo(tenantID, key) {
		return NewError(errors.ErrCrossTenantAccess, "objectstorage."+operation,
			"object does not belong to the requesting tenant")
	}
	return nil
}

// osEnforceBucketTenantAccess validates that the requesting tenant has access to the bucket.
// Returns nil if access is allowed, or an error if the tenant doesn't own the bucket.
func osEnforceBucketTenantAccess(tenantID, bucket, operation string) error {
	if tenantID == "" {
		return nil // Single-tenant mode, no access control
	}
	if !osTenantBucketBelongsTo(tenantID, bucket) {
		return NewError(errors.ErrCrossTenantAccess, "objectstorage."+operation,
			"bucket does not belong to the requesting tenant")
	}
	return nil
}

// objectStorageTenant resolves the tenant an object-storage request acts for
// and returns it in the service's own convention, where "" is the platform
// scope that every tenant check below exempts.
//
// The tenant a request names (an X-Tenant-ID header, a tenant_id field) is
// honoured only as tenantctx.Target allows: a caller may name only its own
// tenant, the system tenant included, and every other naming is refused
// (go-quicbaas#1150). A tenant caller that names nothing is scoped to its own
// tenant rather than to the platform scope, and a request with no tenant
// bound is refused. The service methods overwrite req.TenantID with the
// result, so every check after it reads the authorized tenant.
func objectStorageTenant(ctx context.Context, op, requested string) (string, error) {
	tenantID, err := tenantctx.Target(ctx, op, requested)
	if err != nil {
		return "", err
	}
	registry := objectscope.IsRegistryScope(ctx)
	if tenantctx.IsSystem(tenantID) {
		if registry {
			return objectscope.RegistryScope, nil
		}
		return "", nil
	}
	if tenantID == objectscope.RegistryScope && !registry {
		return "", &errors.QBError{
			Code: errors.ErrForbidden,
			Op:   op,
			Err:  &tenantctx.CrossTenantError{Operation: op, TargetTenant: tenantID},
		}
	}
	return tenantID, nil
}
