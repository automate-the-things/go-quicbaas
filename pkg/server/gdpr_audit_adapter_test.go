//go:build !integration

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

package server

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// recordingIAMAuditLogger records the events handed to Log. Any other
// AuditLogger verb panics through the nil embedded value.
type recordingIAMAuditLogger struct {
	iam.AuditLogger
	events []*iam.AuditEvent
}

func (r *recordingIAMAuditLogger) Log(_ context.Context, event *iam.AuditEvent) error {
	r.events = append(r.events, event)
	return nil
}

func TestGDPRAuditAdapter_EmitsOnTheNodeChain(t *testing.T) {
	rec := &recordingIAMAuditLogger{}
	var sink iam.GDPRAuditLogger = gdprAuditAdapter{logger: rec}

	require.NoError(t, sink.LogGDPREvent(context.Background(), "t1", "42", "data_deletion.completed",
		map[string]interface{}{"deletion_id": "d1"}))

	require.Len(t, rec.events, 1)
	got := rec.events[0]
	assert.Equal(t, "t1", got.TenantID)
	require.NotNil(t, got.Actor)
	assert.Equal(t, "42", got.Actor.UserID)
	assert.Equal(t, "data_deletion.completed", got.Action)
	assert.Equal(t, iam.AuditOutcomeSuccess, got.Outcome)
	assert.Equal(t, "d1", got.Details["deletion_id"])
}

func TestGDPRAuditAdapter_FailedActionIsAFailure(t *testing.T) {
	rec := &recordingIAMAuditLogger{}
	require.NoError(t, gdprAuditAdapter{logger: rec}.LogGDPREvent(context.Background(), "t1", "42",
		"data_deletion.failed", nil))

	require.Len(t, rec.events, 1)
	assert.Equal(t, iam.AuditOutcomeFailure, rec.events[0].Outcome)
}

// TestGDPRAuditAdapter_RefusedActionIsAFailure checks that a refused GDPR
// deletion is recorded as a failure, not a success.
func TestGDPRAuditAdapter_RefusedActionIsAFailure(t *testing.T) {
	rec := &recordingIAMAuditLogger{}
	require.NoError(t, gdprAuditAdapter{logger: rec}.LogGDPREvent(context.Background(), "t1", "42",
		"data_deletion.refused", nil))

	require.Len(t, rec.events, 1)
	assert.Equal(t, iam.AuditOutcomeFailure, rec.events[0].Outcome)
}

// TestIAMInit_GDPRManagerAuditsOnTheNodeChain checks the GDPR manager the
// server's IAM init builds: a GDPR event it emits lands on the node's audit
// chain.
func TestIAMInit_GDPRManagerAuditsOnTheNodeChain(t *testing.T) {
	srv := withTempServerCA(t)
	srv.qrdbAuditSink = qrdbsdk.NewAuditRingBuffer(1000)
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init must succeed")
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)

	got, err := srv.initializeIAMComponents()
	require.NoError(t, err)
	require.NotNil(t, got)
	gdpr := got.GetGDPRManager()
	require.NotNil(t, gdpr)

	ctx := context.Background()
	_, err = gdpr.GrantConsent(ctx, qrdbsdk.SystemTenantID, 42, iam.ConsentPurposeMarketing, "1.0", nil, "", "")
	require.NoError(t, err)

	events, _, err := got.GetAuditLogger().Query(ctx, &iam.AuditFilter{TenantID: qrdbsdk.SystemTenantID})
	require.NoError(t, err)
	var actions []string
	for _, e := range events {
		actions = append(actions, e.Action)
	}
	assert.Contains(t, actions, "consent.granted", "the GDPR manager must audit on the node chain")
}
