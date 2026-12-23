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
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// leaderLossUpdateStorage answers UpdateUser with a qrdb leader loss once
// armed, and otherwise delegates to the wrapped storage. Begin provisions the
// account, so finish's first store write after it takes the session is the
// update that binds the credential and activates the account.
type leaderLossUpdateStorage struct {
	iam.UserStorage
	armed *atomic.Bool
}

func (s *leaderLossUpdateStorage) UpdateUser(ctx context.Context, user *iam.User) error {
	if s.armed.Load() {
		return &qrdbservice.NotLeaderError{ShardID: 1}
	}
	return s.UserStorage.UpdateUser(ctx, user)
}

func (s *leaderLossUpdateStorage) GetUserByEmail(ctx context.Context, tenantID, email string) (*iam.User, error) {
	if s.armed.Load() {
		return nil, &qrdbservice.NotLeaderError{ShardID: 1}
	}
	return s.UserStorage.GetUserByEmail(ctx, tenantID, email)
}

// TestRegisterSelfFinish_LeaderLossAfterSessionConsumedIsTerminal pins that
// a leader loss after the registration session was consumed is answered as a
// terminal failure: a retry cannot succeed, because the session is gone.
func TestRegisterSelfFinish_LeaderLossAfterSessionConsumedIsTerminal(t *testing.T) {
	armed := &atomic.Bool{}
	handler := setupSelfRegHandlerWithUserStorage(t, config.IAMSelfServiceRegistrationConfig{
		Enabled:               true,
		AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
		DefaultIsolationMode:  config.TenantIsolationKeyspace,
	}, func(inner iam.UserStorage) iam.UserStorage {
		return &leaderLossUpdateStorage{UserStorage: inner, armed: armed}
	})

	// Begin writes the account too: arm the fault only once it has returned.
	sessionID := selfRegBegin(t, handler, "Acme Inc", "alice@acme.example")
	armed.Store(true)

	w := selfRegFinish(t, handler, sessionID)
	require.NotEqual(t, http.StatusServiceUnavailable, w.Code, "finish body: %s", w.Body.String())
	assert.Equal(t, http.StatusInternalServerError, w.Code, "finish body: %s", w.Body.String())

	var resp struct {
		Code      string `json:"code"`
		Retryable bool   `json:"retryable"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp), "finish body: %s", w.Body.String())
	assert.False(t, resp.Retryable, "finish body: %s", w.Body.String())
	assert.False(t, strings.Contains(strings.ToLower(w.Body.String()), "not leader"),
		"finish body discloses the leader loss: %s", w.Body.String())

	// The session was consumed: a retry with the same session cannot succeed.
	retry := selfRegFinish(t, handler, sessionID)
	assert.Equal(t, http.StatusBadRequest, retry.Code, "retry body: %s", retry.Body.String())
}

// leaderLossPutKV loses the shard leader on every Put once armed. As the
// token KV store, only token issuance writes to it.
type leaderLossPutKV struct {
	*introspectMemKV
	armed *atomic.Bool
}

func (k *leaderLossPutKV) Put(ctx context.Context, key string, value []byte) error {
	if k.armed.Load() {
		return &qrdbservice.NotLeaderError{ShardID: 1}
	}
	return k.introspectMemKV.Put(ctx, key, value)
}

// TestRegisterSelfFinish_LeaderLossAtTokenIssuanceIsTerminal pins that a
// leader loss while issuing the tokens, after the registration session was
// consumed and the tenant and user were created, answers a terminal 500: a
// replay of the session cannot succeed.
func TestRegisterSelfFinish_LeaderLossAtTokenIssuanceIsTerminal(t *testing.T) {
	armed := &atomic.Bool{}
	handler := setupSelfRegHandlerWithStorages(t, config.IAMSelfServiceRegistrationConfig{
		Enabled:               true,
		AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
		DefaultIsolationMode:  config.TenantIsolationKeyspace,
	}, func(inner iam.UserStorage) iam.UserStorage {
		return inner
	}, func(kv interfaces.KVStore) interfaces.KVStore {
		return &leaderLossPutKV{introspectMemKV: kv.(*introspectMemKV), armed: armed}
	})

	sessionID := selfRegBegin(t, handler, "Acme Inc", "alice@acme.example")
	armed.Store(true)

	w := selfRegFinish(t, handler, sessionID)
	require.NotEqual(t, http.StatusServiceUnavailable, w.Code, "finish body: %s", w.Body.String())
	assert.Equal(t, http.StatusInternalServerError, w.Code, "finish body: %s", w.Body.String())

	var resp struct {
		Code      string `json:"code"`
		Retryable bool   `json:"retryable"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp), "finish body: %s", w.Body.String())
	assert.False(t, resp.Retryable, "finish body: %s", w.Body.String())
	body := strings.ToLower(w.Body.String())
	assert.False(t, strings.Contains(body, "not leader"),
		"finish body discloses the leader loss: %s", w.Body.String())
	// Either message means the fault fired before token issuance.
	assert.False(t, strings.Contains(body, "could not grant"), "finish body: %s", w.Body.String())
	assert.False(t, strings.Contains(body, "could not read back"), "finish body: %s", w.Body.String())
}
