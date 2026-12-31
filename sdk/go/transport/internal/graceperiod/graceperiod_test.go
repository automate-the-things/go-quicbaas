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

package graceperiod

import (
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestDaysUntil pins the day conversion: a partial day rounds up, so the
// window never ends before the requested time, and a time not in the
// future yields 0.
func TestDaysUntil(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		scheduled time.Time
		want      int
	}{
		{"zero time", time.Time{}, 0},
		{"in the past", now.Add(-time.Hour), 0},
		{"now", now, 0},
		{"one nanosecond ahead", now.Add(time.Nanosecond), 1},
		{"half a day ahead", now.Add(12 * time.Hour), 1},
		{"exactly seven days ahead", now.Add(7 * 24 * time.Hour), 7},
		{"just under seven days ahead", now.Add(7*24*time.Hour - time.Millisecond), 7},
		{"just over seven days ahead", now.Add(7*24*time.Hour + time.Millisecond), 8},
		{"ninety days ahead", now.Add(90 * 24 * time.Hour), 90},
		{"far future is not capped", now.AddDate(500, 0, 0), 106752},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, DaysUntil(tc.scheduled, now))
		})
	}
}

// TestInt32 pins that narrowing saturates instead of wrapping.
func TestInt32(t *testing.T) {
	for _, tc := range []struct {
		in   int
		want int32
	}{
		{0, 0},
		{7, 7},
		{-1, -1},
		{math.MaxInt32, math.MaxInt32},
		{math.MaxInt32 + 1, math.MaxInt32},
		{1<<32 + 7, math.MaxInt32},
		{math.MaxInt64, math.MaxInt32},
		{math.MinInt32 - 1, math.MinInt32},
		{math.MinInt64, math.MinInt32},
	} {
		t.Run(strconv.Itoa(tc.in), func(t *testing.T) {
			assert.Equal(t, tc.want, Int32(tc.in))
		})
	}
}
