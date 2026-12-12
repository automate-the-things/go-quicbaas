//go:build rest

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

package rest

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// gdprCallerID is the account of the authenticated caller in the deletion
// tests. It differs from the subject user so a test can tell the two apart.
const gdprCallerID uint64 = 72

// gdprCallerRequest is gdprRequest made by an authenticated caller whose
// account is callerID.
func gdprCallerRequest(t *testing.T, method string, body interface{}, params map[string]string, callerID uint64) *http.Request {
	t.Helper()
	req := gdprRequest(t, method, body, params)
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: strconv.FormatUint(callerID, 10), TenantID: gdprTenant})
	return req.WithContext(auth.SubjectIntoContext(ctx, interfaces.Subject{
		ID:            strconv.FormatUint(callerID, 10),
		TenantID:      gdprTenant,
		Authenticated: true,
		UserID:        callerID,
	}))
}

// TestRequestDeletion_GracePeriod pins the grace window of a REST deletion
// request: an omitted, zero or negative grace_period_days takes the default
// window, and a positive one up to the maximum is kept.
func TestRequestDeletion_GracePeriod(t *testing.T) {
	userParams := map[string]string{"tenant_id": gdprTenant, "user_id": gdprUser}

	for _, tc := range []struct {
		name string
		body map[string]interface{}
		days int
	}{
		{"omitted takes the default", map[string]interface{}{"reason": "user request"}, iam.DefaultGracePeriodDays},
		{"zero takes the default", map[string]interface{}{"reason": "user request", "grace_period_days": 0}, iam.DefaultGracePeriodDays},
		{"positive is kept", map[string]interface{}{"reason": "user request", "grace_period_days": 7}, 7},
		{"maximum is kept", map[string]interface{}{"reason": "user request", "grace_period_days": iam.MaxGracePeriodDays}, iam.MaxGracePeriodDays},
		{"negative takes the default", map[string]interface{}{"reason": "user request", "grace_period_days": -1}, iam.DefaultGracePeriodDays},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, cleanup := setupGDPRHandler(t)
			defer cleanup()

			w := httptest.NewRecorder()
			handler.RequestDeletion(w, gdprCallerRequest(t, http.MethodPost, tc.body, userParams, gdprCallerID))
			require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())

			var got iam.DataDeletionRequest
			require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
			assert.Equal(t, iam.DeletionStatusPending, got.Status)
			require.NotNil(t, got.GracePeriodEndsAt, "a deletion request must carry a grace window")
			want := time.Now().Add(time.Duration(tc.days) * 24 * time.Hour)
			assert.WithinDuration(t, want, *got.GracePeriodEndsAt, 5*time.Minute)
		})
	}
}

// TestRequestDeletion_GracePeriodAboveMaximumIsRefused pins the upper bound:
// a grace period above iam.MaxGracePeriodDays is refused 400 and nothing is
// filed.
func TestRequestDeletion_GracePeriodAboveMaximumIsRefused(t *testing.T) {
	userParams := map[string]string{"tenant_id": gdprTenant, "user_id": gdprUser}

	for _, days := range []int64{iam.MaxGracePeriodDays + 1, 106752, math.MaxInt32, math.MaxInt64} {
		t.Run(strconv.FormatInt(days, 10), func(t *testing.T) {
			handler, cleanup := setupGDPRHandler(t)
			defer cleanup()

			w := httptest.NewRecorder()
			handler.RequestDeletion(w, gdprCallerRequest(t, http.MethodPost,
				map[string]interface{}{"reason": "user request", "grace_period_days": days}, userParams, gdprCallerID))
			assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())

			// Nothing was filed, so a valid request afterwards is accepted.
			w = httptest.NewRecorder()
			handler.RequestDeletion(w, gdprCallerRequest(t, http.MethodPost,
				map[string]interface{}{"reason": "user request"}, userParams, gdprCallerID))
			assert.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
		})
	}
}

// TestRequestDeletion_RequestedByIsTheCaller pins requested_by to the
// authenticated caller's account: a body naming another user is overridden,
// an omitted one is filled, and a request with no authenticated principal is
// refused 401.
func TestRequestDeletion_RequestedByIsTheCaller(t *testing.T) {
	userParams := map[string]string{"tenant_id": gdprTenant, "user_id": gdprUser}

	for _, tc := range []struct {
		name string
		body map[string]interface{}
	}{
		{"omitted", map[string]interface{}{"reason": "user request"}},
		{"names the subject user", map[string]interface{}{"reason": "user request", "requested_by": gdprUser}},
		{"names another user", map[string]interface{}{"reason": "user request", "requested_by": "99"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, cleanup := setupGDPRHandler(t)
			defer cleanup()

			w := httptest.NewRecorder()
			handler.RequestDeletion(w, gdprCallerRequest(t, http.MethodPost, tc.body, userParams, gdprCallerID))
			require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())

			var got iam.DataDeletionRequest
			require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
			assert.Equal(t, gdprCallerID, got.RequestedBy)
		})
	}

	t.Run("no principal is refused", func(t *testing.T) {
		handler, cleanup := setupGDPRHandler(t)
		defer cleanup()

		w := httptest.NewRecorder()
		handler.RequestDeletion(w, gdprRequest(t, http.MethodPost,
			map[string]interface{}{"reason": "user request", "requested_by": gdprUser}, userParams))
		assert.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", w.Body.String())
	})

	t.Run("a principal that names no account is refused", func(t *testing.T) {
		handler, cleanup := setupGDPRHandler(t)
		defer cleanup()

		req := gdprRequest(t, http.MethodPost, map[string]interface{}{"reason": "user request"}, userParams)
		req = req.WithContext(auth.SubjectIntoContext(req.Context(), interfaces.Subject{
			ID: "service-client", TenantID: gdprTenant, Authenticated: true,
		}))
		w := httptest.NewRecorder()
		handler.RequestDeletion(w, req)
		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	})
}

// TestCancelDeletion_CancelledByIsTheCaller pins cancelled_by to the
// authenticated caller's account, whatever the query names, and refuses a
// cancellation with no authenticated principal without changing the request.
func TestCancelDeletion_CancelledByIsTheCaller(t *testing.T) {
	userParams := map[string]string{"tenant_id": gdprTenant, "user_id": gdprUser}

	requestOne := func(t *testing.T, handler *IAMHandler) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.RequestDeletion(w, gdprCallerRequest(t, http.MethodPost,
			map[string]interface{}{"reason": "user request"}, userParams, gdprCallerID))
		require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
		var got iam.DataDeletionRequest
		require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
		require.NotEmpty(t, got.ID)
		return got.ID
	}

	t.Run("query cancelled_by is ignored", func(t *testing.T) {
		handler, cleanup := setupGDPRHandler(t)
		defer cleanup()
		deletionID := requestOne(t, handler)

		delParams := map[string]string{"tenant_id": gdprTenant, "user_id": gdprUser, "deletion_id": deletionID}
		req := gdprCallerRequest(t, http.MethodDelete, nil, delParams, gdprCallerID)
		q := req.URL.Query()
		q.Set("cancelled_by", "99")
		req.URL.RawQuery = q.Encode()

		w := httptest.NewRecorder()
		handler.CancelDeletion(w, req)
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

		var got iam.DataDeletionRequest
		require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
		assert.Equal(t, iam.DeletionStatusCancelled, got.Status)
		assert.Equal(t, strconv.FormatUint(gdprCallerID, 10), got.CancelledBy)
	})

	t.Run("no principal is refused", func(t *testing.T) {
		handler, cleanup := setupGDPRHandler(t)
		defer cleanup()
		deletionID := requestOne(t, handler)

		delParams := map[string]string{"tenant_id": gdprTenant, "user_id": gdprUser, "deletion_id": deletionID}
		w := httptest.NewRecorder()
		handler.CancelDeletion(w, gdprRequest(t, http.MethodDelete, nil, delParams))
		assert.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", w.Body.String())

		// The request is still pending.
		w = httptest.NewRecorder()
		handler.GetDeletionStatus(w, gdprRequest(t, http.MethodGet, nil, delParams))
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		var got iam.DataDeletionRequest
		require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
		assert.Equal(t, iam.DeletionStatusPending, got.Status)
		assert.Empty(t, got.CancelledBy)
	})
}
