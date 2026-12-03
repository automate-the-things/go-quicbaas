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
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
)

// tenantSeedChain rebuilds the error chain of go-quicbaas#3006: tenant
// creation seeding a built-in role, whose quota read met a leader election.
func tenantSeedChain(leaf error) error {
	quota := qberrors.Wrapf(leaf, qberrors.ErrStorage, "iam.CheckQuota", "failed to get quota")
	seed := &qrdbadapter.RoleSeedError{Role: "admin", TenantID: "t1", Cause: quota}
	return qberrors.Wrapf(stderrors.Join(seed, nil), qberrors.ErrInternal,
		"iam.CreateTenant", "failed to seed tenant built-in roles")
}

// tenantSeedRollbackChain is tenantSeedChain whose rollback failed with a
// leader loss of its own, as CreateTenant joins them.
func tenantSeedRollbackChain() error {
	quota := qberrors.Wrapf(&qrdbservice.NotLeaderError{ShardID: 1}, qberrors.ErrStorage, "iam.CheckQuota", "failed to get quota")
	seed := &qrdbadapter.RoleSeedError{Role: "admin", TenantID: "t1", Cause: quota}
	rollback := &iam.TenantRollbackError{TenantID: "t1", Err: &qrdbservice.NotLeaderError{ShardID: 1}}
	return qberrors.Wrapf(stderrors.Join(seed, rollback), qberrors.ErrInternal,
		"iam.CreateTenant", "failed to seed tenant built-in roles")
}

// tenantSeedRetiredChain is tenantSeedChain whose clean rollback deleted the
// engine tenant, retiring its ID, as CreateTenant joins them.
func tenantSeedRetiredChain() error {
	quota := qberrors.Wrapf(&qrdbservice.NotLeaderError{ShardID: 1}, qberrors.ErrStorage, "iam.CheckQuota", "failed to get quota")
	seed := &qrdbadapter.RoleSeedError{Role: "admin", TenantID: "t1", Cause: quota}
	return qberrors.Wrapf(stderrors.Join(seed, &iam.TenantIDRetiredError{TenantID: "t1", Cause: seed}), qberrors.ErrInternal,
		"iam.CreateTenant", "failed to seed tenant built-in roles")
}

// provisionRollbackStub mirrors the server's tenant-provisioning rollback
// error (pkg/api/rest must not import pkg/server): a permanent cause plus a
// rollback failure, marked replay-unsafe because the rollback left state.
type provisionRollbackStub struct {
	cause       error
	rollbackErr error
}

func (e *provisionRollbackStub) Error() string {
	return "tenant provisioning: tenant t1: " + e.cause.Error() + "; rollback failed: " + e.rollbackErr.Error()
}

func (e *provisionRollbackStub) Unwrap() []error { return []error{e.cause, e.rollbackErr} }

func (e *provisionRollbackStub) ReplayUnsafe() bool { return true }

var _ iam.ReplayUnsafe = (*provisionRollbackStub)(nil)

// TestHandleServiceError_LeaderLoss pins that a qrdb leader election answers
// 503 retryable wherever it sits in a server-class chain, and that a
// request-class error keeps its own status (go-quicbaas#3006).
func TestHandleServiceError_LeaderLoss(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantRetry  bool
		wantCode   string
		wantMsg    string
		notInBody  []string
	}{
		{
			name:       "a_service_not_leader_in_internal_chain",
			err:        tenantSeedChain(&qrdbservice.NotLeaderError{ShardID: 1}),
			wantStatus: http.StatusServiceUnavailable,
			wantRetry:  true,
			wantCode:   qberrors.ErrLeaderNotAvailable.String(),
			notInBody:  []string{"t1", "CheckQuota", "CreateTenant", "not leader"},
		},
		{
			name:       "a2_rollback_failed_stays_500",
			err:        tenantSeedRollbackChain(),
			wantStatus: http.StatusInternalServerError,
			wantRetry:  false,
			wantCode:   qberrors.ErrInternal.String(),
			notInBody:  []string{"t1", "CheckQuota", "CreateTenant", "not leader"},
		},
		{
			name: "a3_user_rollback_failed_not_503",
			err: qberrors.Wrapf(&iam.UserRollbackError{
				TenantID: "t1",
				UserID:   7,
				Cause:    &qrdbservice.NotLeaderError{ShardID: 1},
				Rollback: stderrors.New("delete failed"),
			}, qberrors.ErrInternal, "iam.CreateUser", "x"),
			wantStatus: http.StatusInternalServerError,
			wantRetry:  false,
			wantCode:   qberrors.ErrInternal.String(),
			notInBody:  []string{"t1", "not leader", "delete failed"},
		},
		{
			name:       "a4_seed_rollback_retired_id_stays_500",
			err:        tenantSeedRetiredChain(),
			wantStatus: http.StatusInternalServerError,
			wantRetry:  false,
			wantCode:   qberrors.ErrInternal.String(),
			notInBody:  []string{"t1", "CheckQuota", "CreateTenant", "not leader", "retired"},
		},
		{
			name: "a5_provision_rollback_leader_loss_stays_500",
			err: qberrors.Wrapf(&provisionRollbackStub{
				cause:       stderrors.New("factor store refused the enrollment"),
				rollbackErr: &qrdbservice.NotLeaderError{ShardID: 1},
			}, qberrors.ErrInternal, "server.ProvisionTenant", "tenant provisioning failed"),
			wantStatus: http.StatusInternalServerError,
			wantRetry:  false,
			wantCode:   qberrors.ErrInternal.String(),
			notInBody:  []string{"t1", "factor store", "not leader"},
		},
		{
			name: "a6_tenant_engine_cleanup_leader_loss_stays_500",
			err: qberrors.Wrapf(&iam.TenantEngineCleanupError{TenantID: "t1", Err: &qrdbservice.NotLeaderError{ShardID: 1}},
				qberrors.ErrInternal, "iam.DeleteTenant", "qrdb engine tenant deletion failed"),
			wantStatus: http.StatusInternalServerError,
			wantRetry:  false,
			wantCode:   qberrors.ErrInternal.String(),
			notInBody:  []string{"t1", "not leader", "DeleteTenant"},
		},
		{
			name: "a7_user_rollback_over_unavailable_not_retryable",
			err: &iam.UserRollbackError{
				TenantID: "t1",
				UserID:   7,
				Cause:    iam.ErrInviteStoreUnavailable,
				Rollback: stderrors.New("delete refused by peer node-b"),
			},
			wantStatus: http.StatusInternalServerError,
			wantRetry:  false,
			wantCode:   qberrors.ErrInternal.String(),
			notInBody:  []string{"node-b", "t1", "invite store"},
		},
		{
			name: "a8_replay_unsafe_forbidden_keeps_403",
			err: qberrors.Wrapf(&provisionRollbackStub{
				cause:       stderrors.New("feature not entitled"),
				rollbackErr: stderrors.New("engine delete refused"),
			}, qberrors.ErrForbidden, "iam.CreateTenant", "entitlement refused"),
			wantStatus: http.StatusForbidden,
			wantRetry:  false,
		},
		{
			name: "a9_replay_unsafe_bare_unavailable_qberror",
			err: qberrors.Wrapf(&provisionRollbackStub{
				cause:       stderrors.New("factor store refused the enrollment"),
				rollbackErr: stderrors.New("delete refused by peer node-b"),
			}, qberrors.ErrUnavailable, "server.ProvisionTenant", "tenant provisioning failed"),
			wantStatus: http.StatusInternalServerError,
			wantRetry:  false,
			wantCode:   qberrors.ErrInternal.String(),
			notInBody:  []string{"t1", "factor store", "node-b"},
		},
		{
			name:       "b_transport_not_leader_in_internal_chain",
			err:        tenantSeedChain(&qrdbtransport.NotLeaderError{ShardID: 1}),
			wantStatus: http.StatusServiceUnavailable,
			wantRetry:  true,
			wantCode:   qberrors.ErrLeaderNotAvailable.String(),
			notInBody:  []string{"t1", "CheckQuota", "CreateTenant", "not leader"},
		},
		{
			name: "c_plain_internal_stays_500",
			err: qberrors.Wrapf(stderrors.New("disk on fire"), qberrors.ErrInternal,
				"iam.CreateTenant", "failed to seed tenant built-in roles"),
			wantStatus: http.StatusInternalServerError,
			wantRetry:  false,
			wantCode:   qberrors.ErrInternal.String(),
			notInBody:  []string{"disk on fire", "CreateTenant"},
		},
		{
			name: "d_not_found_wrapping_not_leader_stays_404",
			err: qberrors.Wrapf(&qrdbservice.NotLeaderError{ShardID: 1}, qberrors.ErrNotFound,
				"iam.GetRole", "role not found"),
			wantStatus: http.StatusNotFound,
			wantRetry:  false,
		},
		{
			name:       "e_bare_service_not_leader",
			err:        &qrdbservice.NotLeaderError{ShardID: 1},
			wantStatus: http.StatusServiceUnavailable,
			wantRetry:  true,
			wantCode:   qberrors.ErrLeaderNotAvailable.String(),
			wantMsg:    qberrors.ErrLeaderNotAvailable.String() + ": " + ErrMsgServerFailure,
			notInBody:  []string{"not leader", "shard"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, _, cleanup := setupMockServer(t)
			defer cleanup()

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", nil)
			server.handleServiceError(w, r, tt.err)

			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", w.Code, tt.wantStatus, w.Body.String())
			}
			var resp struct {
				Error     string `json:"error"`
				Code      string `json:"code"`
				Retryable bool   `json:"retryable"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode response: %v (body %s)", err, w.Body.String())
			}
			if resp.Retryable != tt.wantRetry {
				t.Errorf("retryable = %v, want %v (body %s)", resp.Retryable, tt.wantRetry, w.Body.String())
			}
			if tt.wantCode != "" && resp.Code != tt.wantCode {
				t.Errorf("code = %q, want %q", resp.Code, tt.wantCode)
			}
			if tt.wantMsg != "" && resp.Error != tt.wantMsg {
				t.Errorf("error = %q, want %q", resp.Error, tt.wantMsg)
			}
			body := w.Body.String()
			for _, secret := range tt.notInBody {
				if strings.Contains(body, secret) {
					t.Errorf("body discloses %q: %s", secret, body)
				}
			}
		})
	}
}
