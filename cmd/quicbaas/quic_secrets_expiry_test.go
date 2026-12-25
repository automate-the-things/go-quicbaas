//go:build quic && rest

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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

func TestQUICSecretsClient_StoreSecretSendsExpiry(t *testing.T) {
	type wireBody struct {
		Metadata map[string]string `json:"metadata"`
	}
	bodies := make(chan wireBody, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body wireBody
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		bodies <- body
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(&service.StoreSecretResponse{SecretID: "db/prod", Version: 1})
	}))
	t.Cleanup(srv.Close)

	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stderr"})
	require.NoError(t, err)
	restClient, err := rest.NewRESTClient(srv.URL, log)
	require.NoError(t, err)
	client := &QUICSecretsClient{client: restClient}
	t.Cleanup(func() { assert.NoError(t, client.Close()) })

	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	metadata := map[string]string{"team": "backend"}
	_, err = client.StoreSecret(context.Background(), &service.StoreSecretRequest{
		Name: "db/prod", Data: []byte("secret"), Metadata: metadata, ExpiresAt: &expiry,
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "backend", "expires_at": "2030-01-02T03:04:05Z"}, (<-bodies).Metadata)
	assert.Equal(t, map[string]string{"team": "backend"}, metadata, "the caller's map changed")

	_, err = client.StoreSecret(context.Background(), nil)
	assert.Error(t, err)
}
