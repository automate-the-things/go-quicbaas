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

package grpc

import (
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// TestToGRPCError_StorageABACDenialIsPermissionDenied: the service classifies
// an explicit ABAC deny from storage as ErrForbidden, which gRPC reports as
// PermissionDenied, not Internal.
func TestToGRPCError_StorageABACDenialIsPermissionDenied(t *testing.T) {
	err := ToGRPCError(&qberrors.QBError{
		Code: qberrors.ErrForbidden,
		Op:   "txn",
		Err:  &qrdbsdk.ABACPolicyDeniedError{Policy: "deny-finance", Rule: "deny-kv", Subject: "alice"},
	})
	if got := status.Code(err); got != codes.PermissionDenied {
		t.Fatalf("status = %v, want PermissionDenied", got)
	}
}
