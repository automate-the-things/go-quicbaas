//go:build mcp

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

package mcp

import (
	"errors"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

func TestGetStrictInt(t *testing.T) {
	const key = "n"
	tests := []struct {
		name    string
		args    map[string]interface{}
		want    int
		wantErr bool
	}{
		{name: "absent", args: map[string]interface{}{}, want: 0},
		{name: "whole float", args: map[string]interface{}{key: float64(32.0)}, want: 32},
		{name: "zero", args: map[string]interface{}{key: float64(0)}, want: 0},
		{name: "int", args: map[string]interface{}{key: 7}, want: 7},
		{name: "int64", args: map[string]interface{}{key: int64(9)}, want: 9},
		{name: "uint64", args: map[string]interface{}{key: uint64(11)}, want: 11},
		{name: "uint64 overflow", args: map[string]interface{}{key: uint64(math.MaxUint64)}, wantErr: true},
		{name: "numeric string", args: map[string]interface{}{key: "16"}, want: 16},
		{name: "negative fraction", args: map[string]interface{}{key: -0.5}, wantErr: true},
		{name: "fraction", args: map[string]interface{}{key: 20.9}, wantErr: true},
		{name: "NaN", args: map[string]interface{}{key: math.NaN()}, wantErr: true},
		{name: "+Inf", args: map[string]interface{}{key: math.Inf(1)}, wantErr: true},
		{name: "out of range", args: map[string]interface{}{key: 1e300}, wantErr: true},
		{name: "empty string", args: map[string]interface{}{key: ""}, wantErr: true},
		{name: "non-numeric string", args: map[string]interface{}{key: "x"}, wantErr: true},
		{name: "bool", args: map[string]interface{}{key: true}, wantErr: true},
		{name: "nil", args: map[string]interface{}{key: nil}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := getStrictInt(tc.args, key)
			if !tc.wantErr {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
				return
			}
			require.Error(t, err)
			assert.Equal(t, 0, got)
			var argErr *strictIntArgError
			require.True(t, errors.As(err, &argErr), "want *strictIntArgError, got %T", err)
			assert.Equal(t, key, argErr.Arg)
			assert.Equal(t, qberrors.ErrInvalidInput, argErr.ErrorCode())
			assert.Equal(t, "mcp: n must be an integer", err.Error())
		})
	}
}
