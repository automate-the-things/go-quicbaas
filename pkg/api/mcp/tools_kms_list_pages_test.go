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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// listPagesKMSService records the list request and answers a page that has more
// after it.
type listPagesKMSService struct {
	*testKMSService
	listReq *service.ListKeysRequest
}

func (s *listPagesKMSService) ListKeys(_ context.Context, req *service.ListKeysRequest) (*service.ListKeysResponse, error) {
	s.listReq = req
	return &service.ListKeysResponse{
		Keys: []*service.KeyHandle{
			{KeyID: "key-c", Algorithm: service.KeyAlgAES256GCM, Version: 1, Status: service.KeyStatusEnabled, CreatedAt: time.Now()},
		},
		NextCursor: "key-c",
		HasMore:    true,
		TotalCount: 5,
		Timestamp:  time.Now(),
	}, nil
}

type listPagesQuicBaaS struct {
	*testQuicBaaSWithKMSOps
	kms *listPagesKMSService
}

func (m *listPagesQuicBaaS) KMS() service.KMSService { return m.kms }

func TestExecuteKMSListKeys_CarriesCursor(t *testing.T) {
	svc := &listPagesKMSService{testKMSService: &testKMSService{}}
	registry := NewToolRegistry(&listPagesQuicBaaS{testQuicBaaSWithKMSOps: newTestQuicBaaSWithKMSOps(), kms: svc}, newTestLogger(t))

	result, err := registry.ExecuteTool(context.Background(), "quicbaas_kms_list_keys", map[string]interface{}{
		"limit":  float64(1),
		"cursor": "key-b",
	})
	require.NoError(t, err)

	require.NotNil(t, svc.listReq, "the listing goes through the KMS service")
	assert.Equal(t, "key-b", svc.listReq.Cursor)
	assert.Equal(t, 1, svc.listReq.Limit)

	page, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "key-c", page["next_cursor"])
	assert.Equal(t, true, page["has_more"])
}
