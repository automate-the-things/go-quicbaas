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

package secrets

import (
	"errors"
	"strings"
)

// DEKID represents a Data Encryption Key identifier.
// DEKIDs follow the format:
//   - "dek:global" for the global DEK
//   - "dek:tenant:{tenant-id}" for tenant-specific DEKs
//   - "dek:tenant:{tenant-id}:db:{db-name}" for database-specific DEKs
type DEKID string

// DEKIDGlobal is the DEKID for the global data encryption key.
const DEKIDGlobal DEKID = "dek:global"

// DEKID format constants.
const (
	dekPrefix     = "dek:"
	globalScope   = "global"
	tenantScope   = "tenant"
	dbScope       = "db"
	dekSeparator  = ":"
	minDEKIDParts = 2 // dek:global
	tenantIDParts = 3 // dek:tenant:id
)

// dbScopeMarker is the separator pattern that identifies a database-scoped DEKID
// within the tenant portion of the string.
const dbScopeMarker = dekSeparator + dbScope + dekSeparator

// DEKID errors.
var (
	// ErrInvalidDEKIDFormat indicates the DEKID format is invalid.
	ErrInvalidDEKIDFormat = errors.New("secrets: invalid DEKID format")

	// ErrEmptyDEKID indicates an empty DEKID string was provided.
	ErrEmptyDEKID = errors.New("secrets: DEKID cannot be empty")

	// ErrInvalidTenantID indicates an invalid or empty tenant ID.
	ErrInvalidTenantID = errors.New("secrets: invalid or empty tenant ID")

	// ErrInvalidDBName indicates an invalid or empty database name.
	ErrInvalidDBName = errors.New("secrets: invalid or empty database name")
)

// ParseDEKID parses and validates a DEKID string.
// Returns an error if the format is invalid.
func ParseDEKID(s string) (DEKID, error) {
	// Trim whitespace
	s = strings.TrimSpace(s)

	// Check for empty string
	if s == "" {
		return "", ErrEmptyDEKID
	}

	// Check for dek: prefix
	if !strings.HasPrefix(s, dekPrefix) {
		return "", ErrInvalidDEKIDFormat
	}

	// Split into minimum parts first to determine scope
	parts := strings.SplitN(s, dekSeparator, tenantIDParts)
	if len(parts) < minDEKIDParts {
		return "", ErrInvalidDEKIDFormat
	}

	// Validate scope
	scope := parts[1]
	switch scope {
	case globalScope:
		// Global DEK should be exactly "dek:global"
		if len(parts) != minDEKIDParts {
			return "", ErrInvalidDEKIDFormat
		}
		return DEKIDGlobal, nil

	case tenantScope:
		// Tenant DEK requires a tenant ID
		if len(parts) < tenantIDParts {
			return "", ErrInvalidDEKIDFormat
		}

		// Extract everything after "dek:tenant:"
		remainder := strings.TrimSpace(strings.TrimPrefix(s, dekPrefix+tenantScope+dekSeparator))
		if remainder == "" {
			return "", ErrInvalidTenantID
		}

		// Check if this is a database-scoped DEKID by looking for ":db:" in the remainder.
		if idx := strings.Index(remainder, dbScopeMarker); idx >= 0 {
			tenantID := strings.TrimSpace(remainder[:idx])
			if tenantID == "" {
				return "", ErrInvalidTenantID
			}
			dbName := strings.TrimSpace(remainder[idx+len(dbScopeMarker):])
			if dbName == "" {
				return "", ErrInvalidDBName
			}
			return DEKID(s), nil
		}

		// Check for trailing ":db" without a name
		if strings.HasSuffix(remainder, dekSeparator+dbScope) {
			return "", ErrInvalidDBName
		}

		return DEKID(s), nil

	default:
		return "", ErrInvalidDEKIDFormat
	}
}

// IsDEKID checks if a string starts with the DEKID prefix.
// This is a quick check that does not perform full validation.
func IsDEKID(s string) bool {
	return strings.HasPrefix(s, dekPrefix)
}

// NewTenantDEKID creates a new tenant-specific DEKID.
// Returns an empty DEKID if the tenant ID is invalid.
func NewTenantDEKID(tenantID string) DEKID {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return ""
	}
	return DEKID(dekPrefix + tenantScope + dekSeparator + tenantID)
}

// String returns the string representation of the DEKID.
func (d DEKID) String() string {
	return string(d)
}
