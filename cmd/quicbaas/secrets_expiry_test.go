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

package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

func TestSecretMetadataWithExpiry(t *testing.T) {
	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	t.Run("no expiry", func(t *testing.T) {
		assert.Nil(t, secretMetadataWithExpiry(&service.StoreSecretRequest{}))
		metadata := map[string]string{"team": "backend"}
		assert.Equal(t, map[string]string{"team": "backend"},
			secretMetadataWithExpiry(&service.StoreSecretRequest{Metadata: metadata}))
	})

	t.Run("entry already set wins", func(t *testing.T) {
		metadata := map[string]string{"expires_at": "2029-01-01T00:00:00Z"}
		got := secretMetadataWithExpiry(&service.StoreSecretRequest{Metadata: metadata, ExpiresAt: &expiry})
		assert.Equal(t, map[string]string{"expires_at": "2029-01-01T00:00:00Z"}, got)
	})

	t.Run("expiry added to a copy", func(t *testing.T) {
		metadata := map[string]string{"team": "backend"}
		got := secretMetadataWithExpiry(&service.StoreSecretRequest{Metadata: metadata, ExpiresAt: &expiry})
		assert.Equal(t, map[string]string{"team": "backend", "expires_at": "2030-01-02T03:04:05Z"}, got)
		assert.Equal(t, map[string]string{"team": "backend"}, metadata, "the caller's map changed")
	})

	t.Run("expiry without metadata", func(t *testing.T) {
		got := secretMetadataWithExpiry(&service.StoreSecretRequest{ExpiresAt: &expiry})
		assert.Equal(t, map[string]string{"expires_at": "2030-01-02T03:04:05Z"}, got)
	})
}

func TestRESTSecretsClient_StoreSecretSendsExpiry(t *testing.T) {
	client, backend := newRESTSecretsTestClient(t)
	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	_, err := client.StoreSecret(context.Background(), &service.StoreSecretRequest{
		Name:      "db/prod",
		Data:      []byte("secret"),
		Metadata:  map[string]string{"team": "backend"},
		ExpiresAt: &expiry,
	})
	require.NoError(t, err)

	var body struct {
		Metadata map[string]string `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(backend.last(t).Body, &body))
	assert.Equal(t, map[string]string{"team": "backend", "expires_at": "2030-01-02T03:04:05Z"}, body.Metadata)
}

func TestMCPSecretsClient_StoreSecretSendsExpiry(t *testing.T) {
	var sent map[string]interface{}
	client := newMockMCPSecretsClient(t, func(_ context.Context, _, _ string, req interface{}) (interface{}, error) {
		args, ok := req.(map[string]interface{})
		require.True(t, ok)
		sent = args
		return marshalResp(map[string]interface{}{"secret_id": "db/prod", "version": float64(1)}), nil
	})
	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	_, err := client.StoreSecret(context.Background(), &service.StoreSecretRequest{
		Name: "db/prod", Data: []byte("secret"), ExpiresAt: &expiry,
	})
	require.NoError(t, err)
	assert.Equal(t, "2030-01-02T03:04:05Z", sent["expires_at"])

	_, err = client.StoreSecret(context.Background(), &service.StoreSecretRequest{
		Name: "db/prod", Data: []byte("secret"),
	})
	require.NoError(t, err)
	assert.NotContains(t, sent, "expires_at")
}
