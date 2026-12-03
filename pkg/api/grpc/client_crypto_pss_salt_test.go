package grpc

import (
	"math"
	"testing"
)

// TestPSSSaltLengthToProto pins the wire narrowing of the RSA-PSS salt
// length: -1 (automatic), 0 and positive values pass through, and an out of
// range value becomes math.MinInt32, which the server refuses, never -1.
func TestPSSSaltLengthToProto(t *testing.T) {
	cases := []struct {
		name string
		in   int
		want int32
	}{
		{"automatic", -1, -1},
		{"equals hash", 0, 0},
		{"explicit", 32, 32},
		{"above int32", math.MaxInt32 + 1, math.MinInt32},
		{"below int32", math.MinInt32 - 1, math.MinInt32},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pssSaltLengthToProto(tc.in); got != tc.want {
				t.Errorf("pssSaltLengthToProto(%d) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}
