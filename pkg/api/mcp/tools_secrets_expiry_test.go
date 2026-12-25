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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

func TestStoreSecretMCP_ExpiresAt(t *testing.T) {
	storeArgs := func(expiresAt ...interface{}) map[string]interface{} {
		args := map[string]interface{}{"name": "db/prod", "data": "c2VjcmV0"}
		if len(expiresAt) > 0 {
			args["expires_at"] = expiresAt[0]
		}
		return args
	}
	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	accepted := []struct {
		name string
		args map[string]interface{}
		want *time.Time
	}{
		{"utc", storeArgs("2030-01-02T03:04:05Z"), &expiry},
		{"offset", storeArgs("2030-01-02T05:04:05+02:00"), &expiry},
		{"absent", storeArgs(), nil},
		{"empty", storeArgs(""), nil},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			r, svc := newEnsureTestRegistry(t)
			var got *service.StoreSecretRequest
			svc.On("StoreSecret", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				got, _ = args.Get(1).(*service.StoreSecretRequest)
			}).Return(&service.StoreSecretResponse{SecretID: "db/prod", Version: 1}, nil).Once()

			_, err := r.ExecuteTool(context.Background(), "quicbaas_secrets_store", tt.args)
			require.NoError(t, err)
			svc.AssertExpectations(t)
			require.NotNil(t, got)
			if tt.want == nil {
				assert.Nil(t, got.ExpiresAt)
				return
			}
			require.NotNil(t, got.ExpiresAt)
			assert.True(t, tt.want.Equal(*got.ExpiresAt), got.ExpiresAt.String())
		})
	}

	refused := []struct {
		name  string
		value interface{}
	}{
		{"not a timestamp", "tomorrow"},
		{"number", float64(5)}, // JSON numbers arrive as float64
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			r, svc := newEnsureTestRegistry(t)
			_, err := r.ExecuteTool(context.Background(), "quicbaas_secrets_store", storeArgs(tt.value))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "expires_at")
			svc.AssertNotCalled(t, "StoreSecret", mock.Anything, mock.Anything)
		})
	}
}
