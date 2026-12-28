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

// Package tenantsettings converts between the settings map of the SDK's tenant
// type and the typed tenant settings the embedded and gRPC transports carry.
package tenantsettings

import (
	"maps"
	"net/netip"
	"slices"
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// The entries of the settings map that are not named networks.
const (
	keyMaxUsers    = "max_users"
	keyMFARequired = "mfa_required"
	keyDisplayName = "display_name"
)

// ErrRefused is the coded sentinel RefusedError unwraps to.
var ErrRefused = errors.NewInvalidInput("iam.tenant", "tenant request carries a setting that cannot be stored")

// RefusedError is returned when the settings of a tenant create or update hold
// a value its field cannot hold. The request is refused whole, so a caller is
// never told a dropped setting was stored.
type RefusedError struct {
	// Setting is the key of the refused entry.
	Setting string
	// Reason is why the entry was refused.
	Reason string
}

// Error implements the error interface.
func (e *RefusedError) Error() string {
	return "tenant setting " + strconv.Quote(e.Setting) + " refused: " + e.Reason
}

// Unwrap returns ErrRefused so callers can match the coded sentinel.
func (e *RefusedError) Unwrap() error {
	return ErrRefused
}

// Values are the tenant settings a create or update carries. A nil field was
// not set, so an update leaves the stored setting unchanged; a field that
// points at 0, false or "" is applied.
type Values struct {
	MaxUsers    *int32
	MFARequired *bool
	DisplayName *string
	// NamedNetworks maps a network name to its CIDR block.
	NamedNetworks map[string]string
}

// IsZero reports whether the request sets no tenant setting.
func (v Values) IsZero() bool {
	return v.MaxUsers == nil && v.MFARequired == nil && v.DisplayName == nil && v.NamedNetworks == nil
}

// Parse reads the display name and the settings of a tenant create or update
// into typed values. The entries max_users, mfa_required and display_name are
// settings; a non-empty displayName wins over the entry. Every other entry is
// a named network, and its value is a CIDR block such as 10.0.0.0/8. A value
// that does not parse is refused with a RefusedError that names its entry, so
// a setting this request cannot carry is not stored as a network.
func Parse(displayName string, settings map[string]string) (Values, error) {
	var values Values
	// Sorted, so a request with two bad entries always names the same one.
	for _, key := range slices.Sorted(maps.Keys(settings)) {
		value := settings[key]
		switch key {
		case keyMaxUsers:
			parsed, err := strconv.ParseInt(value, 10, 32)
			if err != nil {
				return Values{}, &RefusedError{Setting: key, Reason: "the value is not a 32-bit integer"}
			}
			maxUsers := int32(parsed)
			values.MaxUsers = &maxUsers
		case keyMFARequired:
			required, err := strconv.ParseBool(value)
			if err != nil {
				return Values{}, &RefusedError{Setting: key, Reason: "the value is not true or false"}
			}
			values.MFARequired = &required
		case keyDisplayName:
			values.DisplayName = &value
		default:
			if _, err := netip.ParsePrefix(value); err != nil {
				return Values{}, &RefusedError{Setting: key, Reason: "it is not a known setting, and its value is not the CIDR block of a named network"}
			}
			if values.NamedNetworks == nil {
				values.NamedNetworks = make(map[string]string)
			}
			values.NamedNetworks[key] = value
		}
	}
	if displayName != "" {
		values.DisplayName = &displayName
	}
	return values, nil
}

// Format returns the settings map of a tenant response: the named networks,
// max_users and mfa_required. Parse reads it back to the same values. The
// display name has its own field on the SDK's tenant.
func Format(maxUsers int, mfaRequired bool, networks map[string]string) map[string]string {
	settings := make(map[string]string, len(networks)+2)
	maps.Copy(settings, networks)
	settings[keyMaxUsers] = strconv.Itoa(maxUsers)
	settings[keyMFARequired] = strconv.FormatBool(mfaRequired)
	return settings
}
