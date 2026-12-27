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

package service

import (
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

func requireInvalidInput(t *testing.T, err error) {
	t.Helper()
	var qbErr *errors.QBError
	require.ErrorAs(t, err, &qbErr)
	require.Equal(t, errors.ErrInvalidInput, qbErr.Code)
}

// TestKMSService_ListKeyVersions_CursorContinuesTheList reads five versions
// two at a time: the pages together name each version once.
func TestKMSService_ListKeyVersions_CursorContinuesTheList(t *testing.T) {
	manager := newMockKMSManager()
	manager.keys["paged-key"] = &mockKeyData{
		keyID: "paged-key", algorithm: "AES-256-GCM", version: 5, status: "enabled", createdAt: time.Now(),
	}
	svc := newKMSService(manager, newMockLogger())

	var listed []uint64
	cursor := ""
	for page := 0; page < 3; page++ {
		resp, err := svc.ListKeyVersions(systemTenantCtx(), &ListKeyVersionsRequest{KeyID: "paged-key", Limit: 2, Cursor: cursor})
		require.NoError(t, err)
		for _, v := range resp.Versions {
			listed = append(listed, v.Version)
		}
		cursor = resp.NextCursor
		require.Equal(t, page < 2, resp.HasMore)
		require.Equal(t, resp.HasMore, cursor != "")
	}
	require.Equal(t, []uint64{1, 2, 3, 4, 5}, listed)

	past, err := svc.ListKeyVersions(systemTenantCtx(), &ListKeyVersionsRequest{KeyID: "paged-key", Cursor: "6"})
	require.NoError(t, err)
	require.Empty(t, past.Versions)
	require.False(t, past.HasMore)

	for _, bad := range []string{"0", "-1", "next"} {
		_, err := svc.ListKeyVersions(systemTenantCtx(), &ListKeyVersionsRequest{KeyID: "paged-key", Cursor: bad})
		requireInvalidInput(t, err)
	}
}

// TestCryptoService_GenerateDataKey_KeySizeBytes asserts an explicit size
// decides the data key's length, over the key attributes, and a size out of
// range is refused.
func TestCryptoService_GenerateDataKey_KeySizeBytes(t *testing.T) {
	cryptoMgr, _ := aeadCryptoManager(t)
	manager := newMockKMSManager()
	registerMockKey(t, manager, "dek-master", 1)
	svc := newCryptoService(cryptoMgr, manager, newMockLogger(), nil)
	attrs := &xkmssdk.KeyAttributes{SymmetricAlgorithm: xkmssdk.SymmetricAES192GCM}

	for size, want := range map[int]int{0: 24, 1: 1, 16: 16, 64: 64, MaxDataKeyBytes: MaxDataKeyBytes} {
		resp, err := svc.GenerateDataKey(systemTenantCtx(), &GenerateDataKeyRequest{
			KeyID: "dek-master", KeyAttributes: attrs, KeySizeBytes: size,
		})
		require.NoError(t, err)
		require.Len(t, resp.Plaintext, want)
	}

	for _, size := range []int{-1, MaxDataKeyBytes + 1} {
		_, err := svc.GenerateDataKey(systemTenantCtx(), &GenerateDataKeyRequest{KeyID: "dek-master", KeySizeBytes: size})
		requireInvalidInput(t, err)
	}
}
