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

package messaging

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDeltaComputer_NestedTypeChange pins that a nested value whose type
// changed is one set of the whole value.
func TestDeltaComputer_NestedTypeChange(t *testing.T) {
	object := map[string]interface{}{"b": float64(1)}
	array := []interface{}{"x", float64(2)}

	cases := []struct {
		name     string
		oldValue interface{}
		newValue interface{}
	}{
		{"object to string", object, "x"},
		{"object to number", object, float64(7)},
		{"object to boolean", object, true},
		{"object to array", object, array},
		{"string to object", "x", object},
		{"number to object", float64(7), object},
		{"boolean to object", true, object},
		{"array to object", array, object},
		{"object to false", object, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dc := NewDeltaComputer(newDeltaTestLogger(t))

			delta, err := dc.Compute(
				map[string]interface{}{"a": tc.oldValue},
				map[string]interface{}{"a": tc.newValue},
			)
			require.NoError(t, err)
			require.NotNil(t, delta)
			require.Len(t, delta.Changes, 1)

			change := delta.Changes[0]
			assert.Equal(t, "a", change.Path)
			assert.Equal(t, OpSet, change.Operation)
			assert.Equal(t, tc.newValue, change.Value)
			assert.Equal(t, tc.oldValue, change.OldValue)
		})
	}
}
