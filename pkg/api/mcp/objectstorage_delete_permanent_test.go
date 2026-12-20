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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// The server keeps no soft-deleted copy, so quicbaas_object_delete refuses a
// permanent argument that asks for anything but a permanent delete, before
// the service deletes anything; an absent or true permanent deletes.
func TestExecuteObjectDelete_PermanentArgument(t *testing.T) {
	for _, v := range []interface{}{false, "true", 1.0} {
		mockSvc := &mockObjectStorageService{}
		registry := newTestObjectStorageRegistry(mockSvc)

		_, err := registry.executeObjectDelete(context.Background(), map[string]interface{}{
			"key":       "test:object.txt",
			"permanent": v,
		})
		require.Error(t, err, "permanent=%v", v)
		var qbErr *dberrors.QBError
		require.ErrorAs(t, err, &qbErr, "permanent=%v", v)
		assert.Equal(t, dberrors.ErrInvalidInput, qbErr.Code, "permanent=%v", v)
		mockSvc.AssertNotCalled(t, "DeleteObject", mock.Anything, mock.Anything)
	}

	for _, args := range []map[string]interface{}{
		{"key": "test:object.txt"},
		{"key": "test:object.txt", "permanent": true},
	} {
		mockSvc := &mockObjectStorageService{}
		registry := newTestObjectStorageRegistry(mockSvc)
		mockSvc.On("DeleteObject", mock.Anything, mock.AnythingOfType("*service.DeleteObjectRequest")).
			Return(&service.DeleteObjectResponse{Key: "test:object.txt", Success: true, Permanent: true}, nil)

		_, err := registry.executeObjectDelete(context.Background(), args)
		require.NoError(t, err, "args=%v", args)
		mockSvc.AssertExpectations(t)
	}
}
