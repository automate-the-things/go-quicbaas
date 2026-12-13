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
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// unreadableKVStore fails every read, so the scheduler cannot load its
// durable job ID counter and its Start fails.
type unreadableKVStore struct{ covMockKVStore }

var errUnreadableKVStore = stderrors.New("store unreadable")

func (m *unreadableKVStore) Get(context.Context, string) ([]byte, error) {
	return nil, errUnreadableKVStore
}

func (m *unreadableKVStore) Scan(context.Context, string, func(string, []byte) error) error {
	return errUnreadableKVStore
}

// TestNewQuicBaaS_FailedSchedulerStartLeavesRotationUnscheduled: a scheduler
// whose Start failed runs no job, so the secrets service is built as having
// no scheduler and refuses to enable a rotation policy it could never run.
func TestNewQuicBaaS_FailedSchedulerStartLeavesRotationUnscheduled(t *testing.T) {
	kvStore := &unreadableKVStore{}
	builder := &serviceBuilder{
		config: &ServiceConfig{
			NodeID:                1,
			Version:               "1.0.0",
			RequestTimeout:        5 * time.Second,
			MaxConcurrentRequests: 100,
			EnableScheduler:       true,
		},
		raftNode:       &mockRaftNode{},
		logger:         createTestLogger(t),
		secretsManager: &covMockSecretsManager{},
		qrdbClient:     newSvcBoostMockQRDBProvider(nil, nil),
		kvStoreProvider: func(_ uint64) interface{} {
			return kvStore
		},
	}

	svc, err := newQuicBaaS(builder)
	require.NoError(t, err, "a scheduler that fails to start does not fail construction")
	defer svc.Close()

	impl := svc.(*quicBaaS)
	secretsImpl, ok := impl.secretsService.(*secretsService)
	require.True(t, ok)
	assert.True(t, secretsImpl.rotationUnscheduled,
		"rotation policies are refused when the scheduler never started")

	_, err = secretsImpl.SetRotationPolicy(tenantctx.WithSystem(context.Background()), &SetRotationPolicyRequest{
		SecretID: "app/s",
		Policy:   &SecretRotationPolicy{Enabled: true, Interval: time.Hour},
	})
	require.Error(t, err)
	var notScheduled *SecretRotationNotScheduledError
	assert.ErrorAs(t, err, &notScheduled)
}
