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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestRequestDeletion_GracePeriod pins the grace window of a REST deletion
// request: an omitted or zero grace_period_days takes the default window, a
// positive one is kept, and a negative one is refused with 400.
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, cleanup := setupGDPRHandler(t)
			defer cleanup()

			w := httptest.NewRecorder()
			handler.RequestDeletion(w, gdprRequest(t, http.MethodPost, tc.body, userParams))
			require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())

			var got iam.DataDeletionRequest
			require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
			assert.Equal(t, iam.DeletionStatusPending, got.Status)
			require.NotNil(t, got.GracePeriodEndsAt, "a deletion request must carry a grace window")
			want := time.Now().Add(time.Duration(tc.days) * 24 * time.Hour)
			assert.WithinDuration(t, want, *got.GracePeriodEndsAt, 5*time.Minute)
		})
	}

	t.Run("negative is refused", func(t *testing.T) {
		handler, cleanup := setupGDPRHandler(t)
		defer cleanup()

		w := httptest.NewRecorder()
		handler.RequestDeletion(w, gdprRequest(t, http.MethodPost,
			map[string]interface{}{"reason": "user request", "grace_period_days": -1}, userParams))
		assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	})
}
