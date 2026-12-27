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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestParseTenantSettings proves each entry lands in its field, a zero value
// is present, and what the request does not set stays nil.
func TestParseTenantSettings(t *testing.T) {
	t.Parallel()

	none, err := ParseTenantSettings("", nil)
	require.NoError(t, err)
	assert.True(t, none.IsZero())

	zero, err := ParseTenantSettings("", map[string]string{"max_users": "0", "mfa_required": "false", "display_name": ""})
	require.NoError(t, err)
	assert.False(t, zero.IsZero())
	require.NotNil(t, zero.MaxUsers)
	assert.Zero(t, *zero.MaxUsers)
	require.NotNil(t, zero.MFARequired)
	assert.False(t, *zero.MFARequired)
	require.NotNil(t, zero.DisplayName)
	assert.Empty(t, *zero.DisplayName)

	named, err := ParseTenantSettings("Field", map[string]string{"max_users": "7", "display_name": "Entry"})
	require.NoError(t, err)
	assert.Equal(t, int32(7), *named.MaxUsers)
	assert.Equal(t, "Field", *named.DisplayName)
	assert.Nil(t, named.MFARequired)
}

// TestParseTenantSettings_RefusesByName proves an unknown entry and a value
// that does not parse are refused with the typed error that names the entry.
func TestParseTenantSettings_RefusesByName(t *testing.T) {
	t.Parallel()
	cases := map[string]map[string]string{
		"theme":        {"theme": "dark", "max_users": "5"},
		"max_users":    {"max_users": "2147483648", "theme": "dark"},
		"mfa_required": {"mfa_required": ""},
	}
	for key, settings := range cases {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			values, err := ParseTenantSettings("Acme", settings)

			var refused *TenantSettingRefusedError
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
