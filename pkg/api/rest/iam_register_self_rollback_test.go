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
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// ceremonyIDManager is a ceremony whose verified result is chosen by the
// test, independently of the credential the finish request carries.
type ceremonyIDManager struct {
	ceremonyWebAuthnManager
	verified *iam.AttestationResult
}

func (f *ceremonyIDManager) FinishRegistration(_ context.Context, _, _ string, _ map[string]interface{}) (*iam.AttestationResult, error) {
	return f.verified, nil
}

// selfRegFinishWithCredential is selfRegFinish with a caller-chosen
// credential body.
func selfRegFinishWithCredential(t *testing.T, handler *IAMHandler, sessionID string, credential map[string]interface{}) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(SelfRegisterFinishRequest{
		SessionID:  sessionID,
		Credential: credential,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register/finish", bytes.NewReader(body))
	w := httptest.NewRecorder()
	handler.RegisterSelfFinish(w, req)
	return w
}

func useCeremonyID(handler *IAMHandler, verified *iam.AttestationResult) {
	handler.server.service.(*selfRegHookService).mgr = &ceremonyIDManager{
		ceremonyWebAuthnManager: ceremonyWebAuthnManager{stubCredentialLister: []string{"abc"}},
		verified:                verified,
	}
}

func selfRegKeyspaceConfig() config.IAMSelfServiceRegistrationConfig {
	return config.IAMSelfServiceRegistrationConfig{
		Enabled:               true,
		AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
		DefaultIsolationMode:  config.TenantIsolationKeyspace,
	}
}

// The account is adopted for the credential the ceremony verified, whatever
// ID the request body names.
func TestRegisterSelfFinish_BindsCeremonyCredentialNotRequestBody(t *testing.T) {
	handler, store := adoptionFixture(t, []string{"abc"}, nil, seedAccount(t, nil, false))
	useCeremonyID(handler, (*iam.AttestationResult)(nil).WithCredentialID("abc"))
	sessionID := selfRegBegin(t, handler, "Acme Inc", adoptionEmail)

	w := selfRegFinishWithCredential(t, handler, sessionID,
		map[string]interface{}{"id": "xyz", "rawId": "xyz", "response": map[string]interface{}{}})
	require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())

	u, _ := storedRegistrant(t, store)
	assert.Equal(t, "true", u.Attributes["self_registered"])
}

// A body that names the stored credential does not adopt the account when the
// ceremony verified a different one.
func TestRegisterSelfFinish_RefusesWhenCeremonyVerifiedAnotherCredential(t *testing.T) {
	handler, store := adoptionFixture(t, []string{"abc"}, nil, seedAccount(t, nil, false))
	useCeremonyID(handler, (*iam.AttestationResult)(nil).WithCredentialID("other"))
	sessionID := selfRegBegin(t, handler, "Acme Inc", adoptionEmail)

	w := selfRegFinishWithCredential(t, handler, sessionID,
		map[string]interface{}{"id": "abc", "rawId": "abc", "response": map[string]interface{}{}})
	requireRefusedFinish(t, w)

	u, roles := storedRegistrant(t, store)
	assert.Empty(t, roles, "no role granted")
	assert.Equal(t, "Existing", u.Name, "account not adopted")
	assert.NotEmpty(t, u.ID, "the refused adoption removed the account")
	// The refusal leaves the account and the tenant as they were.
	tenants, err := handler.getTenantManager(context.Background())
	require.NoError(t, err)
	_, err = tenants.GetTenant(context.Background(), adoptionTenant)
	assert.NoError(t, err, "the refused adoption removed the tenant")
}

// A ceremony that reports no credential ID adopts nothing.
func TestRegisterSelfFinish_RefusesAdoptionWithoutCeremonyID(t *testing.T) {
	handler, store := adoptionFixture(t, []string{"abc"}, nil, seedAccount(t, nil, false))
	useCeremonyID(handler, nil)
	sessionID := selfRegBegin(t, handler, "Acme Inc", adoptionEmail)

	w := selfRegFinishWithCredential(t, handler, sessionID,
		map[string]interface{}{"id": "abc", "rawId": "abc", "response": map[string]interface{}{}})
	requireRefusedFinish(t, w)

	u, roles := storedRegistrant(t, store)
	assert.Empty(t, roles, "no role granted")
	assert.Equal(t, "Existing", u.Name, "account not adopted")
	assert.NotEmpty(t, u.ID, "the refused adoption removed the account")
	// The refusal leaves the account and the tenant as they were.
	tenants, err := handler.getTenantManager(context.Background())
	require.NoError(t, err)
	_, err = tenants.GetTenant(context.Background(), adoptionTenant)
	assert.NoError(t, err, "the refused adoption removed the tenant")
}

// A finish whose role grant fails removes the tenant it created, so a retry
// of the same registration gets the same tenant ID.
func TestRegisterSelfFinish_FailedGrantFreesTenantName(t *testing.T) {
	ctx := context.Background()
	handler, svc := selfRegFixture(t, selfRegKeyspaceConfig())
	svc.tenants.roleSeeder = nil

	sessionID := selfRegBegin(t, handler, "Bare Co", "bob@bare.example")
	w := selfRegFinish(t, handler, sessionID)
	require.Equal(t, http.StatusInternalServerError, w.Code, "finish body: %s", w.Body.String())

	_, err := svc.tenants.GetTenant(ctx, "bare-co")
	require.Error(t, err, "the failed finish left its tenant behind")

	svc.tenants.roleSeeder = qrdbadapter.WrapRole(svc.store)
	sessionID = selfRegBegin(t, handler, "Bare Co", "bob@bare.example")
	w = selfRegFinish(t, handler, sessionID)
	require.Equal(t, http.StatusOK, w.Code, "retry body: %s", w.Body.String())
	var resp SelfRegisterFinishResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "bare-co", resp.TenantID, "the retry got a suffixed tenant ID")
}

// A finish that fails at token issuance, after the account is provisioned,
// removes the tenant too.
func TestRegisterSelfFinish_FailedTokenIssuanceRemovesTenant(t *testing.T) {
	armed := &atomic.Bool{}
	handler := setupSelfRegHandlerWithStorages(t, selfRegKeyspaceConfig(),
		func(inner iam.UserStorage) iam.UserStorage {
			return inner
		}, func(kv interfaces.KVStore) interfaces.KVStore {
			return &leaderLossPutKV{introspectMemKV: kv.(*introspectMemKV), armed: armed}
		})

	sessionID := selfRegBegin(t, handler, "Acme Inc", "alice@acme.example")
	armed.Store(true)

	w := selfRegFinish(t, handler, sessionID)
	require.Equal(t, http.StatusInternalServerError, w.Code, "finish body: %s", w.Body.String())

	ctx := context.Background()
	tenants, err := handler.getTenantManager(ctx)
	require.NoError(t, err)
	_, err = tenants.GetTenant(ctx, "acme-inc")
	assert.Error(t, err, "the failed finish left its tenant behind")
}

// A successful finish that leaves the account pending keeps its tenant.
func TestRegisterSelfFinish_PendingKeepsTenant(t *testing.T) {
	cfg := selfRegKeyspaceConfig()
	cfg.RequireAdminApproval = true
	handler, svc := selfRegFixture(t, cfg)

	sessionID := selfRegBegin(t, handler, "Acme Inc", "alice@acme.example")
	w := selfRegFinish(t, handler, sessionID)
	require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())
	var resp SelfRegisterFinishResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "pending", resp.Status)

	_, err := svc.tenants.GetTenant(context.Background(), "acme-inc")
	assert.NoError(t, err, "a pending registration lost its tenant")
}
