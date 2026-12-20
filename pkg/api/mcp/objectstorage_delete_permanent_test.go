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
	"encoding/json"
	"strconv"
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

// Object IDs are seeded from UnixNano, above 2^53: two adjacent IDs keep
// distinct, exact tokens in the put tool's result.
func TestExecuteObjectPut_ObjectIDAbove2To53KeepsItsToken(t *testing.T) {
	const base = uint64(1)<<53 + 1
	tokens := make([]string, 0, 2)
	for _, id := range []uint64{base, base + 1} {
		mockSvc := &mockObjectStorageService{}
		registry := newTestObjectStorageRegistry(mockSvc)
		mockSvc.On("PutObject", mock.Anything, mock.AnythingOfType("*service.PutObjectRequest")).
			Return(&service.PutObjectResponse{Key: "test:object.txt", ObjectID: id}, nil)

		result, err := registry.executeObjectPut(context.Background(), map[string]interface{}{
			"key":   "test:object.txt",
			"value": "aGVsbG8=",
		})
		require.NoError(t, err)
		text, err := json.Marshal(result)
		require.NoError(t, err)
		token := `"object_id":` + strconv.FormatUint(id, 10)
		assert.Contains(t, string(text), token)
		tokens = append(tokens, token)
	}
	assert.NotEqual(t, tokens[0], tokens[1])
}
