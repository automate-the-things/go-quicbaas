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

package grpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pagedInts is a listing of all answered one page at a time, the way the
// IAM storages answer a (limit, offset) listing: a negative offset reads
// from the start, an offset past the end is an empty page and a limit of 0
// is the rest of the listing.
func pagedInts(all []int, limit, offset int) []int {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(all) {
		return []int{}
	}
	end := len(all)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return all[offset:end]
}

// TestPageOf_TotalIsTheMatchCount checks that the IAM list RPCs report the
// number of matching records as the total, whatever page is asked for: the
// page is the storage's (limit, offset) answer, and the total is the count
// countListing and scanListing take over the whole listing.
func TestPageOf_TotalIsTheMatchCount(t *testing.T) {
	all := make([]int, 200)
	for i := range all {
		all[i] = i
	}
	fetch := func(limit, offset int) ([]int, error) { return pagedInts(all, limit, offset), nil }
	count := func(limit, offset int) (int, error) { return len(pagedInts(all, limit, offset)), nil }

	cases := []struct {
		name          string
		limit, offset int
		wantLen       int
		wantFirst     int
	}{
		{"first page", 10, 0, 10, 0},
		{"middle page", 10, 50, 10, 50},
		{"last partial page", 15, 190, 10, 190},
		{"offset past the end", 10, 500, 0, -1},
		{"no limit", 0, 0, 200, 0},
		{"negative offset", 10, -3, 10, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, err := fetch(tc.limit, tc.offset)
			require.NoError(t, err)
			// The total is counted with the adapter's page size and with a
			// page size that divides the listing unevenly and evenly.
			for _, pageSize := range []int{listCountPageSize, 7, 10, 200} {
				total, err := countListing(pageSize, count)
				require.NoError(t, err)
				assert.Equal(t, 200, total, "the total is every matching record (page size %d)", pageSize)
				scanned, err := scanListing(pageSize, fetch)
				require.NoError(t, err)
				assert.Len(t, scanned, 200, "the scan holds every matching record (page size %d)", pageSize)
			}
			assert.Len(t, page, tc.wantLen)
			if tc.wantFirst >= 0 {
				assert.Equal(t, tc.wantFirst, page[0])
			}
		})
	}
}
