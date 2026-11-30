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

package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIAMGDPRConfig_DeletionGracePeriodDaysLoads pins the key the deletion
// default is read from, and that leaving it unset keeps the built-in value.
func TestIAMGDPRConfig_DeletionGracePeriodDaysLoads(t *testing.T) {
	t.Run("unset is zero", func(t *testing.T) {
		cfg := loadSelfRegYAML(t, `
iam:
  spiffe_trust_domain: example.org
`)
		assert.Equal(t, 0, cfg.IAM.GDPR.DeletionGracePeriodDays)
		v := NewValidator()
		v.validateIAM(&cfg.IAM)
		assert.NoError(t, v.Errors())
	})

	t.Run("set is read", func(t *testing.T) {
		cfg := loadSelfRegYAML(t, `
iam:
  gdpr:
    deletion_grace_period_days: 14
`)
		assert.Equal(t, 14, cfg.IAM.GDPR.DeletionGracePeriodDays)
		v := NewValidator()
		v.validateIAM(&cfg.IAM)
		assert.NoError(t, v.Errors())
	})
}

// TestValidator_IAMGDPR_DeletionGracePeriodDaysRange pins the boot gate on
// the deletion default: a value below zero or above the maximum is refused
// and the error names the key.
func TestValidator_IAMGDPR_DeletionGracePeriodDaysRange(t *testing.T) {
	for _, tc := range []struct {
		name string
		days int
		ok   bool
	}{
		{"zero", 0, true},
		{"one", 1, true},
		{"maximum", MaxDeletionGracePeriodDays, true},
		{"negative", -1, false},
		{"above maximum", MaxDeletionGracePeriodDays + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := NewValidator()
			v.validateIAM(&IAMConfig{GDPR: IAMGDPRConfig{DeletionGracePeriodDays: tc.days}})
			err := v.Errors()
			if tc.ok {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, strings.Contains(err.Error(), "iam.gdpr.deletion_grace_period_days"),
				"expected the error to name the deletion_grace_period_days key, got: %v", err)
		})
	}
}
