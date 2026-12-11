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

package service

import (
	"errors"
	"fmt"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// TestQRDBFailure_ClassifiesBothDenialsAsForbidden: an explicit ABAC deny from
// a transaction or batch call is a refusal like an RBAC denial, not a Raft
// failure, so the transports report it as a permission refusal.
func TestQRDBFailure_ClassifiesBothDenialsAsForbidden(t *testing.T) {
	for name, err := range map[string]error{
		"rbac": fmt.Errorf("txn: %w", &qrdbsdk.PermissionDeniedError{}),
		"abac": fmt.Errorf("txn: %w", &qrdbsdk.ABACPolicyDeniedError{Policy: "deny-finance", Rule: "deny-kv", Subject: "alice"}),
	} {
		if got := qrdbFailure("txn", err).Code; got != qberrors.ErrForbidden {
			t.Errorf("%s denial classified %v, want ErrForbidden", name, got)
		}
	}
	if got := qrdbFailure("txn", errors.New("raft: leader lost")).Code; got != qberrors.ErrRaft {
		t.Errorf("a storage failure classified %v, want ErrRaft", got)
	}
}
