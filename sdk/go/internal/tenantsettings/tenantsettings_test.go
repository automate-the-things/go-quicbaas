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

package tenantsettings

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestParse proves each entry lands in its field, a zero value
// is present, and what the request does not set stays nil.
func TestParse(t *testing.T) {
	t.Parallel()

	none, err := Parse("", nil)
	require.NoError(t, err)
	assert.True(t, none.IsZero())

	zero, err := Parse("", map[string]string{"max_users": "0", "mfa_required": "false", "display_name": ""})
	require.NoError(t, err)
	assert.False(t, zero.IsZero())
	require.NotNil(t, zero.MaxUsers)
	assert.Zero(t, *zero.MaxUsers)
	require.NotNil(t, zero.MFARequired)
	assert.False(t, *zero.MFARequired)
	require.NotNil(t, zero.DisplayName)
	assert.Empty(t, *zero.DisplayName)

	named, err := Parse("Field", map[string]string{"max_users": "7", "display_name": "Entry"})
	require.NoError(t, err)
	assert.Equal(t, int32(7), *named.MaxUsers)
	assert.Equal(t, "Field", *named.DisplayName)
	assert.Nil(t, named.MFARequired)
}

// TestFormat proves a response's settings map carries max_users, mfa_required
// and the named networks, and that Parse reads the same values back.
func TestFormat(t *testing.T) {
	t.Parallel()
	settings := Format(7, true, map[string]string{"office": "10.0.0.0/8", "vpn": "2001:db8::/32"})
	assert.Equal(t, map[string]string{
		"max_users": "7", "mfa_required": "true", "office": "10.0.0.0/8", "vpn": "2001:db8::/32",
	}, settings)

	values, err := Parse("", settings)
	require.NoError(t, err)
	assert.Equal(t, int32(7), *values.MaxUsers)
	assert.True(t, *values.MFARequired)
	assert.Equal(t, map[string]string{"office": "10.0.0.0/8", "vpn": "2001:db8::/32"}, values.NamedNetworks)
	assert.Nil(t, values.DisplayName)

	assert.Equal(t, map[string]string{"max_users": "0", "mfa_required": "false"}, Format(0, false, nil))
}

// TestParse_RefusesByName proves a value that does not parse is refused with
// the typed error that names the entry.
func TestParse_RefusesByName(t *testing.T) {
	t.Parallel()
	cases := map[string]map[string]string{
		"max_users":    {"max_users": "2147483648", "office": "10.0.0.0/8"},
		"mfa_required": {"mfa_required": ""},
		// A setting the request type does not carry is not a network.
		"sandbox_policy": {"sandbox_policy": "required", "office": "10.0.0.0/8"},
		"authz_mode":     {"authz_mode": ""},
		"office":         {"office": "10.0.0.0/33", "vpn": "172.16.0.0/12"},
		"host":           {"host": "10.0.0.5"},
	}
	for key, settings := range cases {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			values, err := Parse("Acme", settings)

			var refused *RefusedError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, key, refused.Setting)
			assert.ErrorContains(t, err, key)
			var coded *errors.QBError
			require.ErrorAs(t, err, &coded)
			assert.Equal(t, errors.CodeInvalidInput, coded.Code)
			assert.True(t, values.IsZero())
		})
	}
}
