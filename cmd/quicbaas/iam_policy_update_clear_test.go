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

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// A metadata key the file has is sent also when empty, so it replaces the
// stored value; each clears alone and the keys the file lacks are not sent.
func TestBuildPolicyUpdateRequest_ClearsEachMetadataValueAlone(t *testing.T) {
	tests := map[string]struct {
		metadata        string
		wantDescription *string
		wantPriority    *int
		wantLabels      map[string]string
	}{
		"empty description": {metadata: "description: \"\"", wantDescription: ptrTo("")},
		"null description":  {metadata: "description:", wantDescription: ptrTo("")},
		"zero priority":     {metadata: "priority: 0", wantPriority: ptrTo(0)},
		"empty labels":      {metadata: "labels: {}", wantLabels: map[string]string{}},
		"null labels":       {metadata: "labels:", wantLabels: map[string]string{}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var metadata map[string]interface{}
			require.NoError(t, yaml.Unmarshal([]byte("name: p1\n"+tc.metadata+"\n"), &metadata))
			req, err := buildPolicyUpdateRequest(metadata, []byte("x"))
			require.NoError(t, err)
			assert.Equal(t, tc.wantDescription, req.Description)
			assert.Equal(t, tc.wantPriority, req.Priority)
			if tc.wantLabels == nil {
				assert.Nil(t, req.Labels, "labels the file lacks are not sent")
			} else {
				require.NotNil(t, req.Labels, "labels the file has are sent")
				assert.Equal(t, tc.wantLabels, req.Labels)
			}
		})
	}
}

func TestBuildPolicyUpdateRequest_RefusesNonStringDescription(t *testing.T) {
	_, err := buildPolicyUpdateRequest(map[string]interface{}{"description": 42}, nil)
	require.Error(t, err)
}

func ptrTo[T any](v T) *T { return &v }
