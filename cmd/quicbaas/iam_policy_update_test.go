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

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// TestBuildPolicyUpdateRequest_CarriesMetadata: the servers read a
// policy's description, labels and priority from the update request's
// fields, so a file's metadata must reach those fields as well as the spec.
func TestBuildPolicyUpdateRequest_CarriesMetadata(t *testing.T) {
	raw := []byte(`apiVersion: abac.quicbaas.io/v1
kind: Policy
metadata:
  name: p1
  tenant: t1
  description: second
  priority: 7
  labels:
    tier: gold
spec:
  rules:
    - name: r
      effect: allow
      actions: [read]
      resources: [keys/**]
`)
	var doc map[string]interface{}
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	req, err := buildPolicyUpdateRequest(doc["metadata"].(map[string]interface{}), raw)
	require.NoError(t, err)
	require.NotNil(t, req.Description)
	assert.Equal(t, "second", *req.Description)
	require.NotNil(t, req.Priority)
	assert.Equal(t, 7, *req.Priority)
	assert.Equal(t, map[string]string{"tier": "gold"}, req.Labels)
	assert.Equal(t, raw, req.SpecYAML)
	assert.Nil(t, req.Enabled)
	assert.Nil(t, req.Effect)
}

// TestBuildPolicyUpdateRequest_UnsetMetadataLeftUnset: metadata the file
// does not set is not sent, so the stored value stays.
func TestBuildPolicyUpdateRequest_UnsetMetadataLeftUnset(t *testing.T) {
	req, err := buildPolicyUpdateRequest(map[string]interface{}{"name": "p1", "tenant": "t1"}, []byte("x"))
	require.NoError(t, err)
	assert.Nil(t, req.Description)
	assert.Nil(t, req.Priority)
	assert.Nil(t, req.Labels)
}

// TestBuildPolicyUpdateRequest_RefusesBadMetadata: a priority or label of
// the wrong type is refused rather than dropped.
func TestBuildPolicyUpdateRequest_RefusesBadMetadata(t *testing.T) {
	for name, md := range map[string]map[string]interface{}{
		"priority": {"priority": "high"},
		"labels":   {"labels": []interface{}{"a"}},
		"label":    {"labels": map[string]interface{}{"a": 1}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := buildPolicyUpdateRequest(md, nil)
			require.Error(t, err)
		})
	}
}

// TestIAMPolicyCommand_HasUpdate: the policy command offers update.
func TestIAMPolicyCommand_HasUpdate(t *testing.T) {
	cmd, _, err := newIAMPolicyCommand().Find([]string{"update"})
	require.NoError(t, err)
	assert.Equal(t, "update", cmd.Name())
}
