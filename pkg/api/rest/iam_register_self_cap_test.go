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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// beginSelfRegistration posts one registration begin for tenantName and
// returns the recorder.
func beginSelfRegistration(t *testing.T, handler *IAMHandler, tenantName, email string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(SelfRegisterBeginRequest{
		TenantName: tenantName, Email: email, DisplayName: "Jane",
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register/begin", bytes.NewReader(body))
	w := httptest.NewRecorder()
	handler.RegisterSelfBegin(w, req)
	return w
}

// lowerSelfRegistrationCap sets the pending cap to what the store holds now
// plus room, and restores it when the test ends.
func lowerSelfRegistrationCap(t *testing.T, room int64) {
	t.Helper()
	saved := selfRegistrationPendingCap
	selfRegistrationPendingCap = globalRegSessionStore.pending.Load() + room
	t.Cleanup(func() { selfRegistrationPendingCap = saved })
}

// The registrations open at once are bounded across every source: a begin
// over the cap is refused with 429 and Retry-After before any tenant is
// provisioned, and a slot frees when a registration leaves the store.
func TestRegisterSelfBegin_PendingCapRefusesBeforeProvisioning(t *testing.T) {
	handler := setupSelfRegHandler(t, config.IAMSelfServiceRegistrationConfig{Enabled: true})
	tenants := handler.server.service.(*selfRegService).tenants
	lowerSelfRegistrationCap(t, 1)

	first := beginSelfRegistration(t, handler, "Cap One", "one@cap.example")
	require.Equal(t, http.StatusOK, first.Code, "first begin: %s", first.Body.String())
	var resp SelfRegisterBeginResponse
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &resp))
	t.Cleanup(func() { globalRegSessionStore.take(resp.SessionID) })
	firstTenant := tenants.lastCreateOpts.ID

	refused := beginSelfRegistration(t, handler, "Cap Two", "two@cap.example")
	require.Equal(t, http.StatusTooManyRequests, refused.Code, "begin over the cap: %s", refused.Body.String())
	require.Equal(t, selfRegistrationCapRetryAfter, refused.Header().Get("Retry-After"))
	require.Contains(t, refused.Body.String(), ErrRateLimited)
	require.Equal(t, firstTenant, tenants.lastCreateOpts.ID,
		"a begin refused at the cap must provision no tenant")

	_, ok := globalRegSessionStore.take(resp.SessionID)
	require.True(t, ok)

	again := beginSelfRegistration(t, handler, "Cap Three", "three@cap.example")
	require.Equal(t, http.StatusOK, again.Code, "a taken registration frees its slot: %s", again.Body.String())
	var againResp SelfRegisterBeginResponse
	require.NoError(t, json.Unmarshal(again.Body.Bytes(), &againResp))
	_, ok = globalRegSessionStore.take(againResp.SessionID)
	require.True(t, ok)
}

// failingInviteWebAuthnManager refuses to open the ceremony.
type failingInviteWebAuthnManager struct {
	fakeWebAuthnManager
}

var errInviteCeremonyRefused = errors.New("ceremony refused")

func (f *failingInviteWebAuthnManager) BeginInviteRegistration(_ context.Context, _, _ string) (map[string]interface{}, error) {
	return nil, errInviteCeremonyRefused
}

// A begin that fails after reserving its slot gives the slot back, so failed
// begins cannot fill the cap.
func TestRegisterSelfBegin_FailedBeginReleasesItsSlot(t *testing.T) {
	handler := setupSelfRegHandler(t, config.IAMSelfServiceRegistrationConfig{Enabled: true})
	handler.server.service.(*selfRegService).mgr = &failingInviteWebAuthnManager{}
	lowerSelfRegistrationCap(t, 1)
	before := globalRegSessionStore.pending.Load()

	w := beginSelfRegistration(t, handler, "Cap Fail", "fail@cap.example")
	require.NotEqual(t, http.StatusOK, w.Code)
	require.NotEqual(t, http.StatusTooManyRequests, w.Code)
	require.Equal(t, before, globalRegSessionStore.pending.Load(),
		"a failed begin must release the slot it reserved")
}
