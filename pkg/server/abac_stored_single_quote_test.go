//go:build rest && !integration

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

package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A single-quoted condition stored before go-qrdb refused that form, loaded
// at start: SyncABAC fails with an error that names the policy to the
// operator only, and the policies of every tenant stay unloaded until that
// one is deleted.
func TestStoredPolicy_SingleQuotedConditionAtStart(t *testing.T) {
	ctx := context.Background()
	f := newConditionFixture(t)
	require.NoError(t, f.storage.CreatePolicy(ctx, conditionTenant,
		conditionedPolicy(conditionTenant, "stored-single", singleQuotedCondition)))
	require.NoError(t, f.storage.CreatePolicy(ctx, conditionOtherTenant,
		conditionedPolicy(conditionOtherTenant, "stored-double", doubleQuotedCondition)))

	err := f.engine.SyncABAC(ctx)

	var reload *ABACReloadError
	require.ErrorAs(t, err, &reload)
	assert.Contains(t, reload.OperatorDetail(), conditionTenant+"/stored-single")
	assert.False(t, f.allowed(t, conditionTenant, "engineering"), "the policy's own tenant")
	assert.False(t, f.allowed(t, conditionOtherTenant, "engineering"), "another tenant")

	require.NoError(t, f.engine.DeletePolicy(ctx, conditionTenant, "stored-single"))
	assert.True(t, f.allowed(t, conditionOtherTenant, "engineering"), "another tenant, after the delete")
}
