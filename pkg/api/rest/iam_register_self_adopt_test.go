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
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// ceremonyAccountManager is a WebAuthn manager whose public BeginRegistration,
// like go-xkms's, creates the registrant's account itself and leaves it
// active. Self-registration must never take that path: begin creates the
// pending account and opens the ceremony through the invite path, so the
// ceremony has no account of its own to create, and finish completes the one
// begin created.
type ceremonyAccountManager struct {
	*fakeWebAuthnManager
	t       *testing.T
	store   *iam.IdentityStore
	created *iam.User
}

func (m *ceremonyAccountManager) BeginRegistration(ctx context.Context, tenantID, email string) (map[string]interface{}, error) {
	user, err := m.store.CreateUser(ctx, tenantID, iam.CreateUserOptions{
		Email:     email,
		Username:  "ceremony-handle",
		Name:      "Ceremony",
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(m.t, err, "the ceremony fake could not create its account")
	m.created = user
	return m.fakeWebAuthnManager.BeginRegistration(ctx, tenantID, email)
}

// ListCredentials reports exactly the one credential the finish enrolls,
// which selfRegFinish sends as "abc".
func (m *ceremonyAccountManager) ListCredentials(ctx context.Context, tenantID, email string) ([]iam.WebAuthnCredentialSummary, error) {
	return stubCredentialLister{"abc"}.ListCredentials(ctx, tenantID, email)
}

// ceremonyAccountFixture is selfRegFixture with a manager whose public
// ceremony would create the registrant's account, active, at begin.
func ceremonyAccountFixture(t *testing.T, cfg config.IAMSelfServiceRegistrationConfig) (*IAMHandler, *selfRegService, *ceremonyAccountManager) {
	t.Helper()
	handler, svc := selfRegFixture(t, cfg)
	mgr := &ceremonyAccountManager{fakeWebAuthnManager: &fakeWebAuthnManager{}, t: t, store: svc.store}
	svc.mgr = mgr
	return handler, svc, mgr
}

// beginRegistrant runs begin and returns the one account it left for email:
// the server's pending account, never one the public ceremony created.
func beginRegistrant(t *testing.T, handler *IAMHandler, svc *selfRegService, mgr *ceremonyAccountManager, tenantName, tenantID, email string) (string, *iam.User) {
	t.Helper()
	sessionID := selfRegBegin(t, handler, tenantName, email)
	require.Nil(t, mgr.created, "begin must not run the public ceremony, which creates an account of its own")
	begun, err := svc.store.GetUserByEmail(context.Background(), tenantID, email)
	require.NoError(t, err, "begin must have created the registrant's account")
	require.Equal(t, iam.LifecyclePending, begun.Lifecycle, "begin creates the account pending")
	require.False(t, begun.CanAuthenticate(), "the account must not authenticate before finish")
	return sessionID, begun
}

func TestRegisterSelfFinish_AdoptsTheCeremonyAccountUnderEachGate(t *testing.T) {
	for _, tc := range []struct {
		name       string
		approval   bool
		emailVfy   bool
		wantStatus string
	}{
		{"admin approval", true, false, "pending"},
		{"email verification", false, true, "verification_required"},
		{"both gates", true, true, "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			handler, svc, mgr := ceremonyAccountFixture(t, config.IAMSelfServiceRegistrationConfig{
				Enabled:                  true,
				RequireAdminApproval:     tc.approval,
				RequireEmailVerification: tc.emailVfy,
				AllowedIsolationModes:    []string{config.TenantIsolationKeyspace},
				DefaultIsolationMode:     config.TenantIsolationKeyspace,
			})

			sessionID, begun := beginRegistrant(t, handler, svc, mgr, "Gate Co", "gate-co", "gina@gate.example")

			w := selfRegFinish(t, handler, sessionID)
			require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())
			require.Nil(t, mgr.created, "finish must not run the public ceremony either")

			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.Equal(t, tc.wantStatus, body["status"])
			assert.Empty(t, body["access_token"], "a gated registration must mint no token")
			assert.Empty(t, body["refresh_token"], "a gated registration must mint no token")
			assert.Empty(t, w.Header().Values("Set-Cookie"), "a gated registration must set no session cookie")

			// The account the passkey is bound to is the one begin created:
			// same ID, no second account, and it cannot authenticate.
			stored, err := svc.store.GetUserByEmail(ctx, "gate-co", "gina@gate.example")
			require.NoError(t, err)
			assert.Equal(t, begun.ID, stored.ID, "finish must complete begin's account, not create another")
			assert.Equal(t, fmt.Sprint(begun.ID), fmt.Sprint(body["user_id"]), "the response must name begin's account")
			assert.Equal(t, iam.LifecyclePending, stored.Lifecycle, "a gate holds the account pending")
			assert.False(t, stored.CanAuthenticate(), "an account awaiting a gate must not authenticate")
			assert.Equal(t, deriveHandle("gina@gate.example"), stored.Username, "finish sets the derived handle")
			assert.Equal(t, []string{"webauthn"}, stored.AuthMethods)
			assert.Equal(t, "true", stored.Attributes["self_registered"])

			// Approval restores access to that same account.
			userID := fmt.Sprint(stored.ID)
			req := httptest.NewRequest(http.MethodPost,
				"/api/v1/iam/users/"+userID+"/approve?tenant_id=gate-co", nil)
			req = withChiParams(req, map[string]string{"user_id": userID})
			aw := httptest.NewRecorder()
			handler.ApproveUser(aw, req)
			require.Equal(t, http.StatusOK, aw.Code, "approve body: %s", aw.Body.String())

			approved, err := svc.store.GetUser(ctx, "gate-co", stored.ID)
			require.NoError(t, err)
			assert.Equal(t, iam.LifecycleActive, approved.Lifecycle)
			assert.True(t, approved.CanAuthenticate(), "approval must restore the account's access")
		})
	}
}

// With no gate the account begin created is activated and the session names it.
func TestRegisterSelfFinish_AdoptsTheCeremonyAccountWithoutGates(t *testing.T) {
	ctx := context.Background()
	handler, svc, mgr := ceremonyAccountFixture(t, config.IAMSelfServiceRegistrationConfig{
		Enabled:               true,
		AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
		DefaultIsolationMode:  config.TenantIsolationKeyspace,
	})

	sessionID, begun := beginRegistrant(t, handler, svc, mgr, "Open Co", "open-co", "olga@open.example")

	w := selfRegFinish(t, handler, sessionID)
	require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())
	require.Nil(t, mgr.created, "finish must not run the public ceremony either")

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "active", body["status"])
	assert.NotEmpty(t, body["access_token"])
	assert.Equal(t, fmt.Sprint(begun.ID), fmt.Sprint(body["user_id"]))

	stored, err := svc.store.GetUserByEmail(ctx, "open-co", "olga@open.example")
	require.NoError(t, err)
	assert.Equal(t, begun.ID, stored.ID)
	assert.Equal(t, iam.LifecycleActive, stored.Lifecycle)
	assert.True(t, stored.CanAuthenticate())
}
