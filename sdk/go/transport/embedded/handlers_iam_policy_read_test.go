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

package embedded

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// TestSDKPolicyFromInternal_ReadsRulesAndEnabled: the embedded read returns
// the stored rules and the enabled state, as REST, gRPC and MCP do, so a
// rule written through the SDK reads back.
func TestSDKPolicyFromInternal_ReadsRulesAndEnabled(t *testing.T) {
	p := &iam.Policy{
		Metadata: iam.PolicyMetadata{Name: "p1", Tenant: "t1"},
		Spec: iam.PolicySpec{Rules: []iam.Rule{
			{Name: "a", Effect: iam.EffectAllow, Priority: 3, Actions: []string{"read"}, Resources: []string{"keys/**"}},
			{Name: "d", Effect: iam.EffectDeny, Actions: []string{"write"}, Resources: []string{"keys/x"}},
		}},
	}
	got, err := sdkPolicyFromInternal(p)
	require.NoError(t, err)
	assert.True(t, got.Enabled)
	assert.Equal(t, []iamsdk.Rule{
		{Name: "a", Effect: iamsdk.EffectAllow, Priority: 3,
			Actions:   []iamsdk.ActionMatcher{{Pattern: "read"}},
			Resources: []iamsdk.ResourceMatcher{{Pattern: "keys/**"}}},
		{Name: "d", Effect: iamsdk.EffectDeny,
			Actions:   []iamsdk.ActionMatcher{{Pattern: "write"}},
			Resources: []iamsdk.ResourceMatcher{{Pattern: "keys/x"}}},
	}, got.Rules)
}

// TestSDKPolicyFromInternal_LoadErrorNotEnabled: a policy that failed to
// load is not in force and reads as not enabled.
func TestSDKPolicyFromInternal_LoadErrorNotEnabled(t *testing.T) {
	p := &iam.Policy{
		Metadata:  iam.PolicyMetadata{Name: "p1", Tenant: "t1"},
		LoadError: &iam.StoredPolicyDecodeError{Reason: "bad"},
	}
	got, err := sdkPolicyFromInternal(p)
	require.NoError(t, err)
	assert.False(t, got.Enabled)
	assert.Nil(t, got.Rules)
	assert.NotNil(t, got.LoadError)
}
