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

//go:build integration
// +build integration

package iam_test

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// maxPolicyCheckLatency is what a policy check may take beyond a plain request.
const maxPolicyCheckLatency = 10 * time.Millisecond

// latencyPair holds the elapsed times of one plain request and the policy
// check sent next to it.
type latencyPair struct {
	plain time.Duration
	check time.Duration
}

// checkLatency summarises the pairs of one run.
type checkLatency struct {
	medianPlain      time.Duration
	medianCheck      time.Duration
	medianDifference time.Duration
	maxDifference    time.Duration
}

// withinLimit reports whether the policy check is fast enough: the median of
// the differences, check minus plain, is below maxPolicyCheckLatency.
func (l checkLatency) withinLimit() bool {
	return l.medianDifference < maxPolicyCheckLatency
}

// summarizeCheckLatency returns the summary of pairs, which must not be empty.
func summarizeCheckLatency(pairs []latencyPair) checkLatency {
	plain := make([]time.Duration, len(pairs))
	check := make([]time.Duration, len(pairs))
	difference := make([]time.Duration, len(pairs))
	for i, pair := range pairs {
		plain[i] = pair.plain
		check[i] = pair.check
		difference[i] = pair.check - pair.plain
	}
	return checkLatency{
		medianPlain:      medianDuration(plain),
		medianCheck:      medianDuration(check),
		medianDifference: medianDuration(difference),
		maxDifference:    slices.Max(difference),
	}
}

// medianDuration returns the median of values, which must not be empty, and
// leaves values unchanged. For an even count it is the mean of the middle two.
func medianDuration(values []time.Duration) time.Duration {
	sorted := slices.Sorted(slices.Values(values))
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}

func TestMedianDuration(t *testing.T) {
	cases := []struct {
		name   string
		values []time.Duration
		want   time.Duration
	}{
		{"single value", []time.Duration{7}, 7},
		{"odd count", []time.Duration{1, 2, 9}, 2},
		{"even count", []time.Duration{1, 2, 4, 9}, 3},
		{"unsorted", []time.Duration{9, 1, 5, 3, 7}, 5},
		{"negative values", []time.Duration{4, -6, -2}, -2},
		{"one outlier", []time.Duration{2, 3, time.Hour, 3, 4}, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := append([]time.Duration(nil), tc.values...)
			assert.Equal(t, tc.want, medianDuration(input))
			assert.Equal(t, tc.values, input, "the input must stay unchanged")
		})
	}
}

// TestCheckLatencyDecision proves the decision of TestPEPPerformance with
// made-up durations: load that slows both kinds of request does not fail it,
// a slower policy check does.
func TestCheckLatencyDecision(t *testing.T) {
	const slowdown = 12 * time.Millisecond

	run := func(plainExtra, checkExtra time.Duration) []latencyPair {
		pairs := make([]latencyPair, 100)
		for i := range pairs {
			jitter := time.Duration(i%7) * 100 * time.Microsecond
			pairs[i] = latencyPair{
				plain: 2*time.Millisecond + plainExtra,
				check: 3*time.Millisecond + jitter + checkExtra,
			}
		}
		return pairs
	}

	cases := []struct {
		name  string
		pairs []latencyPair
		want  bool
	}{
		{"quiet host", run(0, 0), true},
		{"both kinds slower", run(slowdown, slowdown), true},
		{"only the policy check slower", run(0, slowdown), false},
		{"difference at the limit", []latencyPair{{plain: 0, check: maxPolicyCheckLatency}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, summarizeCheckLatency(tc.pairs).withinLimit())
		})
	}
}

func TestSummarizeCheckLatency(t *testing.T) {
	// The median of the differences is not the difference of the medians: the
	// medians differ by 3 here.
	got := summarizeCheckLatency([]latencyPair{
		{plain: 1, check: 5},
		{plain: 2, check: 4},
		{plain: 9, check: 10},
	})
	assert.Equal(t, checkLatency{
		medianPlain:      2,
		medianCheck:      5,
		medianDifference: 2,
		maxDifference:    4,
	}, got)
}
