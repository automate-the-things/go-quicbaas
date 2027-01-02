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
	"encoding/json"
	"testing"
)

// A nil Labels map is left out of an update, so the stored labels stay; an
// empty non-nil map is sent, so the stored labels are cleared.
func TestUpdatePolicyRequest_LabelsNilAndEmpty(t *testing.T) {
	tests := map[string]struct {
		labels map[string]string
		want   string
	}{
		"nil":   {nil, `{}`},
		"empty": {map[string]string{}, `{"labels":{}}`},
		"set":   {map[string]string{"team": "platform"}, `{"labels":{"team":"platform"}}`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(UpdatePolicyRequest{Labels: tc.labels})
			if err != nil {
				t.Fatalf("Marshal() = %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("Marshal() = %s, want %s", got, tc.want)
			}
		})
	}
}
