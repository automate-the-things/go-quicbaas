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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// accountCreatingWebAuthnManager models the public WebAuthn ceremony as the
// relying party runs it: an email it has not seen becomes an account when the
// ceremony begins, and the passkey is enrolled against that account.
type accountCreatingWebAuthnManager struct {
	fakeWebAuthnManager
	store *iam.IdentityStore
}

func (m *accountCreatingWebAuthnManager) BeginRegistration(ctx context.Context, tenantID, email string) (map[string]interface{}, error) {
	if _, err := m.store.CreateUser(ctx, tenantID, iam.CreateUserOptions{
		Email:    email,
		Username: "ceremony-" + deriveHandle(email),
		Name:     "Ceremony Account",
	}); err != nil {
		return nil, err
	}
	return m.fakeWebAuthnManager.BeginRegistration(ctx, tenantID, email)
}

func setupAccountCreatingSelfReg(t *testing.T) (*IAMHandler, *iam.IdentityStore) {
	t.Helper()
	handler := setupSelfRegHandler(t, config.IAMSelfServiceRegistrationConfig{
		Enabled:               true,
		AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
		DefaultIsolationMode:  config.TenantIsolationKeyspace,
	})
	svc, ok := handler.server.service.(*selfRegService)
	require.True(t, ok)
	svc.mgr = &accountCreatingWebAuthnManager{store: svc.store}
	return handler, svc.store
}

// The ceremony's own account is the registrant's account: finish completes it
// instead of creating a second user with the same email, which the store's
// email index refused.
func TestRegisterSelfFinish_CeremonyAccountIsTheRegistrantOnce(t *testing.T) {
	handler, store := setupAccountCreatingSelfReg(t)
	ctx := context.Background()
	const email = "founder@once.example"

	sessionID := selfRegBegin(t, handler, "Once Co", email)
	w := selfRegFinish(t, handler, sessionID)
	require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())

	var resp SelfRegisterFinishResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.TenantID)
	require.NotEmpty(t, resp.UserID)
	assert.Equal(t, "active", resp.Status)

	user, err := store.GetUserByEmail(ctx, resp.TenantID, email)
	require.NoError(t, err)
	assert.Equal(t, resp.UserID, user.ID, "the response names the one account with the email")
	assert.Equal(t, deriveHandle(email), user.Username)
	assert.Equal(t, iam.LifecycleActive, user.Lifecycle)
	assert.Equal(t, "true", user.Attributes["self_registered"])

	users, err := store.ListUsers(ctx, resp.TenantID, iam.ListOptions{})
	require.NoError(t, err)
	withEmail := 0
	for _, u := range users {
		if u.Email == email {
			withEmail++
		}
	}
	assert.Equal(t, 1, withEmail, "one user record for the registrant")
}

// An email that already holds an account in the tenant is still refused with
// the duplicate-email error, before the ceremony runs.
func TestRegisterSelfBegin_ExistingEmailRefused(t *testing.T) {
	handler, store := setupAccountCreatingSelfReg(t)
	ctx := context.Background()
	const email = "taken@dup.example"

	_, err := store.CreateUser(ctx, "dup-co", iam.CreateUserOptions{
		Email:    email,
		Username: "taken",
		Name:     "Taken",
	})
	require.NoError(t, err)

	w := postJSON(t, handler.RegisterSelfBegin, SelfRegisterBeginRequest{
		TenantName:  "Dup Co",
		Email:       email,
		DisplayName: "Second",
	})
	require.Equal(t, http.StatusConflict, w.Code, "begin body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "email already exists")
}
