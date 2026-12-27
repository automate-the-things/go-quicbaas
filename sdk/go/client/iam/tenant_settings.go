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

package iam

import (
	"maps"
	"slices"
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// The entries of a tenant request's Settings that ParseTenantSettings reads.
const (
	tenantSettingMaxUsers    = "max_users"
	tenantSettingMFARequired = "mfa_required"
	tenantSettingDisplayName = "display_name"
)

// ErrTenantSettingRefused is the coded sentinel TenantSettingRefusedError
// unwraps to.
var ErrTenantSettingRefused = errors.NewInvalidInput("iam.tenant", "tenant request carries a setting that cannot be stored")

// TenantSettingRefusedError is returned when the Settings of a tenant create
// or update hold an entry the transport cannot carry: a setting it has no
// field for, or a value the field cannot hold. The request is refused whole,
// so a caller is never told a dropped setting was stored.
type TenantSettingRefusedError struct {
	// Setting is the key of the refused entry.
	Setting string
	// Reason is why the entry was refused.
	Reason string
}

// Error implements the error interface.
func (e *TenantSettingRefusedError) Error() string {
	return "tenant setting " + strconv.Quote(e.Setting) + " refused: " + e.Reason
}

// Unwrap returns ErrTenantSettingRefused so callers can match the coded
// sentinel.
func (e *TenantSettingRefusedError) Unwrap() error {
	return ErrTenantSettingRefused
}

// TenantSettingValues are the tenant settings a create or update carries. A
// nil field was not set, so an update leaves the stored setting unchanged; a
// field that points at 0, false or "" is applied.
type TenantSettingValues struct {
	MaxUsers    *int32
	MFARequired *bool
	DisplayName *string
}

// IsZero reports whether the request sets no tenant setting.
func (v TenantSettingValues) IsZero() bool {
	return v == TenantSettingValues{}
}

// ParseTenantSettings reads the DisplayName and Settings of a tenant create
// or update into typed values. The entries are max_users, mfa_required and
// display_name; a non-empty displayName wins over the entry. Any other entry,
// and a value that does not parse, is refused with a
// TenantSettingRefusedError that names it. The embedded and gRPC transports
// call it before they write or send anything.
func ParseTenantSettings(displayName string, settings map[string]string) (TenantSettingValues, error) {
	var values TenantSettingValues
	// Sorted, so a request with two bad entries always names the same one.
	for _, key := range slices.Sorted(maps.Keys(settings)) {
		value := settings[key]
		switch key {
		case tenantSettingMaxUsers:
			parsed, err := strconv.ParseInt(value, 10, 32)
			if err != nil {
				return TenantSettingValues{}, &TenantSettingRefusedError{Setting: key, Reason: "the value is not a 32-bit integer"}
			}
			maxUsers := int32(parsed)
			values.MaxUsers = &maxUsers
		case tenantSettingMFARequired:
			required, err := strconv.ParseBool(value)
			if err != nil {
				return TenantSettingValues{}, &TenantSettingRefusedError{Setting: key, Reason: "the value is not true or false"}
			}
			values.MFARequired = &required
		case tenantSettingDisplayName:
			values.DisplayName = &value
		default:
			return TenantSettingValues{}, &TenantSettingRefusedError{Setting: key, Reason: "this transport has no field for it"}
		}
	}
	if displayName != "" {
		values.DisplayName = &displayName
	}
	return values, nil
}
