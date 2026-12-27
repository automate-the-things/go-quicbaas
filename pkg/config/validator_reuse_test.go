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

package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestValidator_ReuseReportsCurrentConfig proves a validator reused for a
// second configuration reports that configuration's errors (#3742): an
// error left by an earlier call neither stops the sections after the
// bootstrap check nor reaches the next result.
func TestValidator_ReuseReportsCurrentConfig(t *testing.T) {
	v := NewValidator()

	first := validatableConfig(t)
	first.Bootstrap = BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json")}
	err := v.Validate(first)
	require.ErrorIs(t, err, errSeedWithoutTrust)

	second := validatableConfig(t)
	second.Server.Mode = "not-a-mode"
	err = v.Validate(second)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid server mode", "the second config's server section is checked")
	require.NotErrorIs(t, err, errSeedWithoutTrust, "the first config's bootstrap error is not reported again")

	third := validatableConfig(t)
	require.NoError(t, v.Validate(third), "a valid config validates clean after two invalid ones")
}
