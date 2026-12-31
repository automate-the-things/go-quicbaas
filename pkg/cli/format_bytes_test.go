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

package cli

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestFormatBytes_SignedAndUnsignedAgree checks that a count prints the same
// whichever of the two integer types carries it.
func TestFormatBytes_SignedAndUnsignedAgree(t *testing.T) {
	tests := []struct {
		bytes    int64
		expected string
	}{
		{0, "0 B"},
		{1023, "1023 B"},
		{1024, "1.0 KB"},
		{1536, "1.5 KB"},
		{1024*1024 - 1, "1024.0 KB"},
		{1 << 40, "1.0 TB"},
		{math.MaxInt64, "8.0 EB"},
	}
	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			assert.Equal(t, tt.expected, FormatBytes(tt.bytes))
			assert.Equal(t, tt.expected, FormatBytes(uint64(tt.bytes)))
		})
	}
}

// TestFormatBytes_EndsOfTheRange checks the counts only one of the two integer
// types can carry.
func TestFormatBytes_EndsOfTheRange(t *testing.T) {
	assert.Equal(t, "16.0 EB", FormatBytes(uint64(math.MaxUint64)))
	assert.Equal(t, "-1 B", FormatBytes(int64(-1)))
}
