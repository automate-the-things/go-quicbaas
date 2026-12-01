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

package platformtoken

import (
	"context"
	"errors"
	"fmt"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestIsStoreUnavailable(t *testing.T) {
	live := func(cause error) error { return &LivenessCheckError{Cause: cause} }
	coded := func(code qrdbsdk.ErrorCode) error { return &qrdbsdk.QRDBError{Code: code} }

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"unavailable", live(coded(qrdbsdk.ErrUnavailable)), true},
		{"leader not available", live(coded(qrdbsdk.ErrLeaderNotAvailable)), true},
		{"cluster not ready", live(coded(qrdbsdk.ErrClusterNotReady)), true},
		{"timeout", live(coded(qrdbsdk.ErrTimeout)), true},
		{"deadline exceeded code", live(coded(qrdbsdk.ErrDeadlineExceeded)), true},
		{"wrapped coded cause", live(fmt.Errorf("get: %w", coded(qrdbsdk.ErrLeaderNotAvailable))), true},
		{"sdk not leader", live(&qrdbsdk.NotLeaderError{}), true},
		{"transport not leader", live(&transport.NotLeaderError{}), true},
		{"grpc unavailable", live(status.Error(codes.Unavailable, "x")), true},
		{"grpc deadline exceeded", live(status.Error(codes.DeadlineExceeded, "x")), true},
		{"context deadline", live(context.DeadlineExceeded), true},
		{"wrapped liveness error", fmt.Errorf("x: %w", live(coded(qrdbsdk.ErrUnavailable))), true},

		{"nil", nil, false},
		{"non-liveness unavailable", coded(qrdbsdk.ErrUnavailable), false},
		{"non-liveness plain", errors.New("boom"), false},
		{"nil cause", live(nil), false},
		{"plain cause", live(errors.New("boom")), false},
		{"not found code", live(coded(qrdbsdk.ErrNotFound)), false},
		{"grpc not found", live(status.Error(codes.NotFound, "x")), false},
		{"grpc permission denied", live(status.Error(codes.PermissionDenied, "x")), false},
		{"context canceled", live(context.Canceled), false},
		{"token inactive", &TokenInactiveError{Subject: "u1"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsStoreUnavailable(tt.err); got != tt.want {
				t.Errorf("IsStoreUnavailable(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
