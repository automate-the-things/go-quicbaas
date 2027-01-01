//go:build rest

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

package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// getKMSListPage requests one page of the key listing.
func getKMSListPage(t *testing.T, server *Server, limit, cursor string) *ListKeysRESTResponse {
	t.Helper()
	query := url.Values{"limit": {limit}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/kms/keys?"+query.Encode(), nil)
	w := httptest.NewRecorder()
	server.HandleListKeys(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp ListKeysRESTResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	return &resp
}

func kmsListPageIDs(resp *ListKeysRESTResponse) []string {
	ids := make([]string, 0, len(resp.Keys))
	for _, key := range resp.Keys {
		ids = append(ids, key.KeyID)
	}
	return ids
}

// walkKMSListPages follows next_cursor in pages of two keys and returns the key
// IDs of each page.
func walkKMSListPages(t *testing.T, server *Server, total int) [][]string {
	t.Helper()
	var pages [][]string
	cursor := ""
	for range total + 1 {
		resp := getKMSListPage(t, server, "2", cursor)
		assert.Equal(t, total, resp.TotalCount)
		pages = append(pages, kmsListPageIDs(resp))
		if !resp.HasMore {
			assert.Empty(t, resp.NextCursor, "the last page has no cursor")
			return pages
		}
		require.NotEmpty(t, resp.NextCursor, "a page with more after it has a cursor")
		cursor = resp.NextCursor
	}
	require.Fail(t, "the listing did not end", "pages: %v", pages)
	return nil
}

func kmsListPagesHandle(keyID, algorithm string) *service.KeyHandle {
	return &service.KeyHandle{
		KeyID:     keyID,
		Algorithm: service.KeyAlgorithm(algorithm),
		Version:   1,
		Status:    service.KeyStatusEnabled,
		CreatedAt: time.Now(),
	}
}

func TestHandleListKeys_WalkReturnsEachOperatorKeyOnce(t *testing.T) {
	server, mockService, cleanup := setupMockServer(t)
	defer cleanup()

	mockService.On("ListKeys", mock.Anything, mock.Anything).Return(&service.ListKeysResponse{
		Keys: []*service.KeyHandle{
			kmsListPagesHandle("127.0.0.1", ""),
			kmsListPagesHandle("QuicBaaS Root CA", ""),
			kmsListPagesHandle("agent-embedded-host", "ECDSA-P256"),
			kmsListPagesHandle("key-a", "AES-256-GCM"),
			kmsListPagesHandle("key-b", "AES-256-GCM"),
			kmsListPagesHandle("key-c", "AES-256-GCM"),
			kmsListPagesHandle("key-cert", ""),
			kmsListPagesHandle("key-d", "AES-256-GCM"),
			kmsListPagesHandle("key-e", "AES-256-GCM"),
			kmsListPagesHandle("localhost", ""),
		},
		TotalCount: 10,
		Timestamp:  time.Now(),
	}, nil)

	pages := walkKMSListPages(t, server, 5)

	assert.Equal(t, [][]string{{"key-a", "key-b"}, {"key-c", "key-d"}, {"key-e"}}, pages)
}

// TestHandleListKeys_CursorPastFirstServiceAnswer covers a store with more keys
// than one service answer holds: the page after the cursor is in the second.
func TestHandleListKeys_CursorPastFirstServiceAnswer(t *testing.T) {
	server, mockService, cleanup := setupMockServer(t)
	defer cleanup()

	mockService.On("ListKeys", mock.Anything, mock.MatchedBy(func(req *service.ListKeysRequest) bool {
		return req.Cursor == ""
	})).Return(&service.ListKeysResponse{
		Keys: []*service.KeyHandle{
			kmsListPagesHandle("key-a", "AES-256-GCM"),
			kmsListPagesHandle("key-b", "AES-256-GCM"),
		},
		NextCursor: "key-b",
		HasMore:    true,
		TotalCount: 4,
		Timestamp:  time.Now(),
	}, nil).Once()
	mockService.On("ListKeys", mock.Anything, mock.MatchedBy(func(req *service.ListKeysRequest) bool {
		return req.Cursor == "key-b" && req.Limit == kmsListServiceFetchLimit && req.Filter["prefix"] == ""
	})).Return(&service.ListKeysResponse{
		Keys: []*service.KeyHandle{
			kmsListPagesHandle("key-c", "AES-256-GCM"),
			kmsListPagesHandle("key-d", "AES-256-GCM"),
		},
		TotalCount: 4,
		Timestamp:  time.Now(),
	}, nil).Once()

	resp := getKMSListPage(t, server, "2", "key-b")

	assert.Equal(t, []string{"key-c", "key-d"}, kmsListPageIDs(resp))
	assert.False(t, resp.HasMore)
	assert.Empty(t, resp.NextCursor)
	mockService.AssertNumberOfCalls(t, "ListKeys", 2)
}

func TestHandleListKeys_FallbackWalkReturnsEachKeyOnce(t *testing.T) {
	server, mockService, cleanup := setupMockServer(t)
	defer cleanup()

	var stored []interface{}
	for _, id := range []string{"key-d", "key-a", "localhost", "key-e", "key-c", "key-b"} {
		stored = append(stored, &kms.KeyMetadata{KeyID: id, Algorithm: "AES-256-GCM", Created: time.Now(), Updated: time.Now()})
	}
	mockKMSMgr := &MockKMSManager{}
	mockKMSMgr.On("ListKeys", mock.Anything, "").Return(stored, nil)
	mockService.DisableKMS = true
	mockService.On("KMSManager").Return(mockKMSMgr)

	pages := walkKMSListPages(t, server, 5)

	assert.Equal(t, [][]string{{"key-a", "key-b"}, {"key-c", "key-d"}, {"key-e"}}, pages)
}
