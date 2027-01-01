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
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

func newGDPRDeletionRegistry(t *testing.T) (*ToolRegistry, *gdprMockQuicBaaS) {
	t.Helper()
	svc := newGDPRMockWithManager(t)
	// The caller holds every permission it is asked for; tests of a denial
	// bind their own authorizer.
	return &ToolRegistry{service: svc, logger: newTestLogger(t), grantAuthorizer: &deletionGrantAuthorizer{allow: true}}, svc
}

// deletionGrantAuthorizer decides every permission one way and records each
// one asked.
type deletionGrantAuthorizer struct {
	mu    sync.Mutex
	allow bool
	asked []string
}

func (a *deletionGrantAuthorizer) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, resource+":"+action)
	if a.allow {
		return nil
	}
	return errors.New(resource + ":" + action + " denied")
}

func (a *deletionGrantAuthorizer) made() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.asked...)
}

func gdprDeletionArgs(extra map[string]interface{}) map[string]interface{} {
	args := map[string]interface{}{
		"tenant_id":    "t1",
		"user_id":      "30001",
		"requested_by": "50100",
	}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

// TestExecuteIAMGDPRDeletionRequest_GracePeriod pins the grace window an MCP
// deletion request is filed with: an omitted or zero value takes the
// default window, and a positive one up to the maximum is kept.
func TestExecuteIAMGDPRDeletionRequest_GracePeriod(t *testing.T) {
	for _, tc := range []struct {
		name string
		days interface{}
		want int
	}{
		{"omitted takes the default", nil, iam.DefaultGracePeriodDays},
		{"zero takes the default", float64(0), iam.DefaultGracePeriodDays},
		{"positive is kept", float64(7), 7},
		{"maximum is kept", float64(iam.MaxGracePeriodDays), iam.MaxGracePeriodDays},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, svc := newGDPRDeletionRegistry(t)
			extra := map[string]interface{}{}
			if tc.days != nil {
				extra["grace_period_days"] = tc.days
			}

			result, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50100), gdprDeletionArgs(extra))
			require.NoError(t, err)
			id, ok := result.(map[string]interface{})["id"].(string)
			require.True(t, ok)

			got, err := svc.gdprMgr.GetDeletionStatus(gdprCallerContext(50100), id)
			require.NoError(t, err)
			assert.Equal(t, iam.DeletionStatusPending, got.Status)
			require.NotNil(t, got.GracePeriodEndsAt, "a deletion request must carry a grace window")
			want := got.RequestedAt.Add(time.Duration(tc.want) * 24 * time.Hour)
			assert.WithinDuration(t, want, *got.GracePeriodEndsAt, time.Minute)
		})
	}
}

// TestExecuteIAMGDPRDeletionRequest_GracePeriodOutOfRangeIsRefused pins the
// upper bound and the input parsing: a grace period above the maximum, or
// one that is not a whole number zero or more, is refused as invalid input
// and nothing is filed.
func TestExecuteIAMGDPRDeletionRequest_GracePeriodOutOfRangeIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		days interface{}
	}{
		{"above maximum", float64(iam.MaxGracePeriodDays + 1)},
		{"106752", float64(106752)},
		{"MaxInt32", float64(math.MaxInt32)},
		{"MaxInt64", int64(math.MaxInt64)},
		{"MaxInt64 as a JSON number", float64(math.MaxInt64)},
		{"negative", float64(-1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, _ := newGDPRDeletionRegistry(t)

			_, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50100),
				gdprDeletionArgs(map[string]interface{}{"grace_period_days": tc.days}))
			require.Error(t, err)
			assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err))

			// Nothing was filed, so a valid request afterwards is accepted.
			_, err = reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50100), gdprDeletionArgs(nil))
			require.NoError(t, err)
		})
	}
}

// TestExecuteIAMGDPRDeletionRequest_RequestedByIsTheCaller pins requested_by
// to the authenticated caller's account and refuses a call with no usable
// principal before anything is filed.
func TestExecuteIAMGDPRDeletionRequest_RequestedByIsTheCaller(t *testing.T) {
	t.Run("a different requested_by is overridden", func(t *testing.T) {
		reg, _ := newGDPRDeletionRegistry(t)

		result, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50200),
			gdprDeletionArgs(map[string]interface{}{"requested_by": "50100"}))
		require.NoError(t, err)
		assert.Equal(t, "50200", result.(map[string]interface{})["requested_by"])
	})

	for _, tc := range []struct {
		name string
		ctx  context.Context
		want int
	}{
		{"no principal", context.Background(), mcptransport.MCPAuthenticationRequired},
		{"unauthenticated principal", auth.SubjectIntoContext(context.Background(),
			interfaces.Subject{ID: "50100", TenantID: "t1"}), mcptransport.MCPAuthenticationRequired},
		{"principal that names no account", auth.SubjectIntoContext(context.Background(),
			interfaces.Subject{ID: "service-client", TenantID: "t1", Authenticated: true}), mcptransport.MCPPermissionDenied},
	} {
		t.Run(tc.name+" is refused", func(t *testing.T) {
			reg, _ := newGDPRDeletionRegistry(t)

			_, err := reg.executeIAMGDPRDeletionRequest(tc.ctx, gdprDeletionArgs(nil))
			require.Error(t, err)
			assert.Equal(t, tc.want, toolErrorCode(err))

			// Nothing was filed, so the caller's own request is accepted.
			_, err = reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50100), gdprDeletionArgs(nil))
			require.NoError(t, err, "a refused call must file nothing")
		})
	}
}

// A deletion request filed for another user takes the permission the user
// delete tool takes (tenants:delete); one's own erasure needs no more.
func TestExecuteIAMGDPRDeletionRequest_OtherUserNeedsDeletePermission(t *testing.T) {
	t.Run("other user, denied", func(t *testing.T) {
		reg, _ := newGDPRDeletionRegistry(t)
		authz := &deletionGrantAuthorizer{}
		reg.grantAuthorizer = authz

		_, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50200), gdprDeletionArgs(nil))
		require.Error(t, err)
		assert.Equal(t, mcptransport.MCPPermissionDenied, toolErrorCode(err))
		assert.Equal(t, []string{"tenants:delete"}, authz.made())

		// Nothing was filed: the user's own request is still accepted.
		reg.grantAuthorizer = nil
		_, err = reg.executeIAMGDPRDeletionRequest(gdprCallerContext(30001), gdprDeletionArgs(nil))
		require.NoError(t, err, "a refused call must file nothing")
	})
	t.Run("other user, allowed", func(t *testing.T) {
		reg, _ := newGDPRDeletionRegistry(t)
		authz := &deletionGrantAuthorizer{allow: true}
		reg.grantAuthorizer = authz

		_, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50200), gdprDeletionArgs(nil))
		require.NoError(t, err)
		assert.Equal(t, []string{"tenants:delete"}, authz.made())
	})
	t.Run("self, no authorizer", func(t *testing.T) {
		reg, _ := newGDPRDeletionRegistry(t)
		reg.grantAuthorizer = nil

		_, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(30001), gdprDeletionArgs(nil))
		require.NoError(t, err)
	})
}

// TestExecuteIAMGDPRDeletionCancel_CancelledByIsTheCaller pins cancelled_by
// to the authenticated caller's account and refuses a call with no
// principal, leaving the request pending.
func TestExecuteIAMGDPRDeletionCancel_CancelledByIsTheCaller(t *testing.T) {
	reg, svc := newGDPRDeletionRegistry(t)
	result, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50100), gdprDeletionArgs(nil))
	require.NoError(t, err)
	id := result.(map[string]interface{})["id"].(string)

	_, err = reg.executeIAMGDPRDeletionCancel(context.Background(), map[string]interface{}{
		"deletion_id": id, "cancelled_by": "50100",
	})
	require.Error(t, err)
	assert.Equal(t, mcptransport.MCPAuthenticationRequired, toolErrorCode(err))
	got, err := svc.gdprMgr.GetDeletionStatus(gdprCallerContext(50100), id)
	require.NoError(t, err)
	assert.Equal(t, iam.DeletionStatusPending, got.Status, "a refused cancel must leave the request pending")

	_, err = reg.executeIAMGDPRDeletionCancel(gdprCallerContext(50200), map[string]interface{}{
		"deletion_id": id, "cancelled_by": "50999",
	})
	require.NoError(t, err)
	got, err = svc.gdprMgr.GetDeletionStatus(gdprCallerContext(50100), id)
	require.NoError(t, err)
	assert.Equal(t, iam.DeletionStatusCancelled, got.Status)
	assert.Equal(t, "50200", got.CancelledBy)
}
