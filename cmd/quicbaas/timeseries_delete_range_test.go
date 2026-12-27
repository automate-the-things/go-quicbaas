//go:build timeseries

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

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// TestTSDeleteCommand_OneSidedRangeRefused proves that a delete with only one
// end of the time range is refused, instead of being sent without a range.
func TestTSDeleteCommand_OneSidedRangeRefused(t *testing.T) {
	tests := []struct {
		name      string
		startTime string
		endTime   string
	}{
		{name: "only start", startTime: "2024-01-01T00:00:00Z"},
		{name: "only end", endTime: "2024-01-02T00:00:00Z"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origFactory := timeSeriesClientFactory
			origMetric, origTags := tsMetric, tsTags
			origStart, origEnd := tsStartTime, tsEndTime
			origFormat := outputFormat
			t.Cleanup(func() {
				timeSeriesClientFactory = origFactory
				tsMetric, tsTags = origMetric, origTags
				tsStartTime, tsEndTime = origStart, origEnd
				outputFormat = origFormat
			})

			var sent []*cli.TSDeleteRequest
			timeSeriesClientFactory = func() (TimeSeriesClient, error) {
				return &MockTimeSeriesClient{
					TSDeleteSeriesFunc: func(_ context.Context, req *cli.TSDeleteRequest) (*cli.TSDeleteResponse, error) {
						sent = append(sent, req)
						return &cli.TSDeleteResponse{Success: true}, nil
					},
				}, nil
			}

			// Creating the command binds the flags and resets the variables.
			cmd := newTSDeleteCommand()
			tsMetric = "cpu.usage"
			tsTags = nil
			tsStartTime = tt.startTime
			tsEndTime = tt.endTime
			outputFormat = "table"

			err := runTSDeleteCommand(cmd, []string{})

			for _, req := range sent {
				assert.Fail(t, "the delete was sent",
					"has start: %t, has end: %t", req.StartTime != nil, req.EndTime != nil)
			}
			require.Error(t, err)
			assert.True(t, errors.IsInvalidInput(err), "want invalid input, got: %v", err)
			assert.Contains(t, err.Error(), "--start")
			assert.Contains(t, err.Error(), "--end")
		})
	}
}
