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
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNodeAuditLogger_Query_BoundsPaging proves Query answers a page inside
// the matched events for every offset and limit a caller can pass.
func TestNodeAuditLogger_Query_BoundsPaging(t *testing.T) {
	l := newTestNodeAuditLogger()
	const total = 3
	for range total {
		require.NoError(t, l.Log(context.Background(), &AuditEvent{TenantID: "tenant-a", Action: "login"}))
	}

	tests := []struct {
		name          string
		offset, limit int
		want          int
	}{
		{"first page", 0, 2, 2},
		{"last page is short", 2, 2, 1},
		{"offset below zero reads from the start", -1, 2, 2},
		{"smallest offset", math.MinInt, 2, 2},
		{"offset at the end", total, 2, 0},
		{"offset past the end", total + 1, 2, 0},
		{"largest offset", math.MaxInt, math.MaxInt, 0},
		{"limit below zero reads the default page", 0, -1, total},
		{"largest limit", 1, math.MaxInt, total - 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, gotTotal, err := l.Query(context.Background(),
				&AuditFilter{TenantID: "tenant-a", Offset: tt.offset, Limit: tt.limit})
			require.NoError(t, err)
			assert.Len(t, events, tt.want)
			assert.Equal(t, total, gotTotal)
		})
	}
}
