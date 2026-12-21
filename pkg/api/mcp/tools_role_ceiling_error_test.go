//go:build mcp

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

package mcp

import (
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// #2963 review P1: a storage error wrapped in the ceiling's cause chain (a
// failed stored-user lookup) never overrides the ceiling's own class.
func TestToolErrorCode_RoleCeilingPrecedesWrappedStorageError(t *testing.T) {
	for _, code := range []qberrors.ErrorCode{qberrors.ErrInternal, qberrors.ErrNotFound} {
		stored := &qberrors.QBError{Code: code, Op: "iam.GetUser", Err: stderrors.New("stored-user lookup failed")}
		err := &RoleCeilingDeniedError{Cause: &iam.RoleCeilingError{Err: stored}}
		assert.Equal(t, toolErrorCodeOf(qberrors.ErrUnavailable), toolErrorCode(err), "cause code %v", code)
	}
	denied := &RoleCeilingDeniedError{Cause: &iam.RoleCeilingError{Err: &qrdbsdk.PermissionDeniedError{}}}
	assert.Equal(t, toolErrorCodeOf(qberrors.ErrForbidden), toolErrorCode(denied))
}
