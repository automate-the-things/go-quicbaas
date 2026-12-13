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
	"errors"
	"testing"
)

// falseMarkerError is a replay-unsafe marker that says the error is safe to
// replay, wrapping whatever it is given.
type falseMarkerError struct{ err error }

func (e *falseMarkerError) Error() string { return "false marker" }

func (e *falseMarkerError) Unwrap() error { return e.err }

func (e *falseMarkerError) ReplayUnsafe() bool { return false }

func TestIsReplayUnsafe_FalseMarkerDoesNotHideTrueMarker(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"false marker wraps true marker", &falseMarkerError{err: MarkReplayUnsafe(errors.New("x"))}, true},
		{"joined false and true markers", errors.Join(&falseMarkerError{}, MarkReplayUnsafe(errors.New("y"))), true},
		{"false marker alone", &falseMarkerError{}, false},
		{"nil", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsReplayUnsafe(tt.err); got != tt.want {
				t.Fatalf("IsReplayUnsafe() = %v, want %v", got, tt.want)
			}
		})
	}
}
