//go:build mcp

package mcp

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

func requireQBCode(t *testing.T, err error, want dberrors.ErrorCode, msgAndArgs ...interface{}) {
	t.Helper()
	var qbErr *dberrors.QBError
	require.ErrorAs(t, err, &qbErr, msgAndArgs...)
	assert.Equal(t, want, qbErr.Code, msgAndArgs...)
}

// kmsCreateTools are the tools that make a key, with the arguments each needs.
var kmsCreateTools = map[string]map[string]interface{}{
	"quicbaas_kms_generate_key": {"name": "guarded", "algorithm": "AES-256-GCM"},
	"quicbaas_kms_import_key": {
		"name": "guarded", "algorithm": "AES-256-GCM", "key_material": "bWF0ZXJpYWw=", "wrapping_key_id": "w",
	},
}

// Without the KMS service nothing keeps the protection of a key, so a key that
// asks for it is not made. The manager mock expects no call: making a key
// panics.
func TestKMSFallback_ProtectedKeyIsNotMade(t *testing.T) {
	for tool, args := range kmsCreateTools {
		for name, flag := range map[string]interface{}{"asked for": true, "not readable": "true"} {
			t.Run(tool+"/"+name, func(t *testing.T) {
				mockKMS := NewMockKMSManager()
				mockKMS.On("GenerateKey", mock.Anything, mock.Anything).Return(nil, assert.AnError).Maybe()
				mockKMS.On("ImportKey", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, assert.AnError).Maybe()
				call := map[string]interface{}{"deletion_protection": flag}
				for k, v := range args {
					call[k] = v
				}

				_, err := newTestRegistryWithMockKMS(t, mockKMS).ExecuteTool(context.Background(), tool, call)

				assert.Empty(t, mockKMS.Calls, "a refused creation reached the manager")
				if flag != true {
					var boolErr *BoolArgError
					require.ErrorAs(t, err, &boolErr)
					return
				}
				requireQBCode(t, err, dberrors.ErrNotImplemented)
				assert.ErrorContains(t, err, "needs the KMS service")
			})
		}
	}
}

// The service is told that an imported key is to be protected.
func TestExecuteKMSImportKey_ProtectionReachesService(t *testing.T) {
	for _, protected := range []bool{true, false} {
		svc := newTestQuicBaaSWithKMSOps()
		_, err := NewToolRegistry(svc, newTestLogger(t)).ExecuteTool(context.Background(), "quicbaas_kms_import_key", map[string]interface{}{
			"name": "k", "algorithm": "AES-256-GCM", "key_material": "bWF0ZXJpYWw=", "wrapping_key_id": "w",
			"deletion_protection": protected,
		})
		require.NoError(t, err)
		require.NotNil(t, svc.kmsSvc.importKeyReq)
		assert.Equal(t, protected, svc.kmsSvc.importKeyReq.DeletionProtection)
	}
}

// The manager cannot say whether an ordinary key was meant to be protected.
func TestKMSFallback_DeleteNeedsForce(t *testing.T) {
	mockKMS := NewMockKMSManager()
	mockKMS.On("GetKey", mock.Anything, "k").Return(createTestKeyMetadata("k", "k", "AES-256-GCM"), nil)
	mockKMS.On("DisableKey", mock.Anything, "k").Return(nil).Maybe()
	mockKMS.On("DeleteKey", mock.Anything, "k").Return(nil)
	registry := newTestRegistryWithMockKMS(t, mockKMS)

	_, err := registry.executeKMSDeleteKey(context.Background(), map[string]interface{}{"key_id": "k"})
	requireQBCode(t, err, dberrors.ErrForbidden)
	assert.ErrorContains(t, err, "set force to delete it")
	mockKMS.AssertNotCalled(t, "DisableKey", mock.Anything, mock.Anything)
	mockKMS.AssertNotCalled(t, "DeleteKey", mock.Anything, mock.Anything)

	_, err = registry.executeKMSDeleteKey(context.Background(), map[string]interface{}{"key_id": "k", "force": true})
	require.NoError(t, err)
	mockKMS.AssertCalled(t, "DeleteKey", mock.Anything, "k")
}

// Every whole number of 32 bits is a window that is not implemented, in each
// form a number can arrive in; the next one is not a window.
func TestExecuteKMSDeleteKey_WindowRange(t *testing.T) {
	registry := newTestRegistryWithMockKMS(t, NewMockKMSManager())
	for _, tt := range []struct {
		window interface{}
		want   dberrors.ErrorCode
	}{
		{float64(math.MinInt32), dberrors.ErrNotImplemented},
		{float64(math.MaxInt32), dberrors.ErrNotImplemented},
		{math.MinInt32, dberrors.ErrNotImplemented},
		{math.MaxInt32, dberrors.ErrNotImplemented},
		{json.Number("-2147483648"), dberrors.ErrNotImplemented},
		{json.Number("2147483647"), dberrors.ErrNotImplemented},
		{float64(math.MinInt32) - 1, dberrors.ErrInvalidInput},
		{float64(math.MaxInt32) + 1, dberrors.ErrInvalidInput},
	} {
		_, err := registry.ExecuteTool(context.Background(), "quicbaas_kms_delete_key", map[string]interface{}{
			"key_id": "k", "pending_window_days": tt.window, "force": true,
		})
		requireQBCode(t, err, tt.want, "window %T %v", tt.window, tt.window)
	}
}
