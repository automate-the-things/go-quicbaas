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
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// --------------------------------------------------------------------------
// Helpers
// --------------------------------------------------------------------------

// buildHandlerWithRegEnabled creates a test server with self-service
// registration enabled and returns the IAMHandler and a cleanup function.
func buildHandlerWithRegEnabled(t *testing.T, cfg config.IAMSelfServiceRegistrationConfig) (*IAMHandler, func()) {
	t.Helper()
	server, mockService, _, handler, cleanup := setupIAMTestServer(t)
	_ = mockService

	server.config.IAMSelfServiceRegistration = cfg
	return handler, cleanup
}

// postJSON fires a POST to the given handler function with a JSON body.
func postJSON(t *testing.T, handler http.HandlerFunc, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler(w, req)
	return w
}

// --------------------------------------------------------------------------
// slugify
// --------------------------------------------------------------------------

func TestSlugify_BasicConversion(t *testing.T) {
	assert.Equal(t, "acme-corp", slugify("Acme Corp"))
	assert.Equal(t, "my-org", slugify("My Org"))
}

func TestSlugify_SpecialCharsStripped(t *testing.T) {
	// Exclamation mark is not alphanumeric/hyphen; replaced by hyphen then
	// collapsed into the surrounding context.
	result := slugify("Acme!Corp")
	assert.Equal(t, "acme-corp", result)
}

func TestSlugify_TooShortPadded(t *testing.T) {
	// A single-char name produces a slug shorter than 3; "org" is appended.
	result := slugify("a")
	assert.True(t, len(result) >= 3, "slug should be at least 3 chars, got %q", result)
}

func TestSlugify_TruncatedAt50(t *testing.T) {
	long := strings.Repeat("a", 60)
	result := slugify(long)
	assert.LessOrEqual(t, len(result), 50)
}

func TestSlugify_EmptyInput(t *testing.T) {
	// Empty name → no useful slug; deriveTenantID falls back to UUID.
	assert.Equal(t, "", slugify(""))
}

func TestSlugify_MultipleSpaces(t *testing.T) {
	// Multiple spaces collapse to a single hyphen.
	assert.Equal(t, "hello-world", slugify("  Hello   World  "))
}

func TestSlugify_SpecialAndSpaces(t *testing.T) {
	// Ampersand is stripped; surrounding spaces become hyphens that collapse.
	assert.Equal(t, "acme-corp", slugify("Acme & Corp"))
}

// --------------------------------------------------------------------------
// isReservedTenantID
// --------------------------------------------------------------------------

func TestIsReservedTenantID_SystemAndDefault(t *testing.T) {
	assert.True(t, isReservedTenantID("system"))
	assert.True(t, isReservedTenantID("default"))
}

func TestIsReservedTenantID_UnderscorePrefix(t *testing.T) {
	assert.True(t, isReservedTenantID("_internal"))
	assert.True(t, isReservedTenantID("_"))
}

func TestIsReservedTenantID_ColonPattern(t *testing.T) {
	assert.True(t, isReservedTenantID("ns:tenant"))
	assert.True(t, isReservedTenantID("a:b"))
}

func TestIsReservedTenantID_ValidIDs(t *testing.T) {
	assert.False(t, isReservedTenantID("acme"))
	assert.False(t, isReservedTenantID("my-org-42"))
	assert.False(t, isReservedTenantID("xyz"))
}

// --------------------------------------------------------------------------
// registrationSessionStore
// --------------------------------------------------------------------------

func TestRegistrationSessionStore_PutAndGet(t *testing.T) {
	store := &registrationSessionStore{}
	sess := newRegSession("acme", "Acme", "user@acme.com", "keyspace", 300)

	store.put("sess-1", sess)
	got, ok := store.get("sess-1")
	require.True(t, ok, "valid session should be retrievable")
	assert.Equal(t, "acme", got.tenantID)
	assert.Equal(t, "user@acme.com", got.email)
}

func TestRegistrationSessionStore_TTLExpiry(t *testing.T) {
	store := &registrationSessionStore{}

	// Use a negative duration so the session is immediately expired.
	sess := newRegSession("acme", "Acme", "user@acme.com", "keyspace", -1)
	store.put("expired", sess)
	_, ok := store.get("expired")
	assert.False(t, ok, "expired session should not be returned")
}

func TestRegistrationSessionStore_Delete(t *testing.T) {
	store := &registrationSessionStore{}
	sess := newRegSession("acme", "Acme", "user@acme.com", "keyspace", 1)
	store.put("to-delete", sess)
	store.delete("to-delete")
	_, ok := store.get("to-delete")
	assert.False(t, ok, "deleted session should not be retrievable")
}

func TestRegistrationSessionStore_GetMissing(t *testing.T) {
	store := &registrationSessionStore{}
	_, ok := store.get("nonexistent")
	assert.False(t, ok)
}

// newRegSession is a constructor helper for tests.
func newRegSession(tenantID, tenantName, email, isolationMode string, ttlSeconds int) *registrationSession {
	return &registrationSession{
		tenantID:      tenantID,
		tenantName:    tenantName,
		email:         email,
		isolationMode: isolationMode,
		expiresAt:     time.Now().Add(time.Duration(ttlSeconds) * time.Second),
	}
}

// selfRegFinishState is the lifecycle RegisterSelfFinish asks for.
func selfRegFinishState(cfg config.IAMSelfServiceRegistrationConfig) iam.Lifecycle {
	if cfg.RequireAdminApproval || cfg.RequireEmailVerification {
		return iam.LifecyclePending
	}
	return iam.LifecycleActive
}

// TestProvisionRegistrant_AdoptsCeremonyAccountInRequiredState covers finish
// adopting the account the passkey ceremony already created active. The
// lifecycle table has no active -> pending move, so a held registration must
// still succeed and leave the account unable to authenticate.
func TestProvisionRegistrant_AdoptsCeremonyAccountInRequiredState(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cfg        config.IAMSelfServiceRegistrationConfig
		wantUsable bool
	}{
		{"admin approval", config.IAMSelfServiceRegistrationConfig{RequireAdminApproval: true}, false},
		{"email verification", config.IAMSelfServiceRegistrationConfig{RequireEmailVerification: true}, false},
		{"no gates", config.IAMSelfServiceRegistrationConfig{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			mem := iam.NewMemoryStorage()
			store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
			sess := newRegSession("acme", "Acme", "alice@acme.example", "keyspace", 60)
			sess.displayName = "Alice"

			ceremony, err := store.CreateUser(ctx, "acme", iam.CreateUserOptions{
				Email:     sess.email,
				Username:  deriveHandle(sess.email),
				Lifecycle: iam.LifecycleActive,
			})
			require.NoError(t, err)

			got, err := provisionRegistrant(ctx, store, sess, selfRegFinishState(tc.cfg), ceremonyCreds("abc"), "abc")
			require.NoError(t, err, "finish must succeed")
			require.Equal(t, ceremony.ID, got.ID, "finish adopts the ceremony's account")

			stored, err := store.GetUser(ctx, "acme", ceremony.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUsable, stored.Lifecycle.CanAuthenticate(),
				"stored lifecycle %q", stored.Lifecycle)
			if tc.wantUsable {
				assert.Equal(t, iam.LifecycleActive, stored.Lifecycle)
			}
		})
	}
}

// TestProvisionRegistrant_CreatesHeldAccountPending covers finish when no
// account exists yet: a held registration creates it pending.
func TestProvisionRegistrant_CreatesHeldAccountPending(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.IAMSelfServiceRegistrationConfig
		want iam.Lifecycle
	}{
		{"admin approval", config.IAMSelfServiceRegistrationConfig{RequireAdminApproval: true}, iam.LifecyclePending},
		{"email verification", config.IAMSelfServiceRegistrationConfig{RequireEmailVerification: true}, iam.LifecyclePending},
		{"no gates", config.IAMSelfServiceRegistrationConfig{}, iam.LifecycleActive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			mem := iam.NewMemoryStorage()
			store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
			sess := newRegSession("acme", "Acme", "alice@acme.example", "keyspace", 60)
			sess.displayName = "Alice"

			got, err := provisionRegistrant(ctx, store, sess, selfRegFinishState(tc.cfg), ceremonyCreds("abc"), "abc")
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Lifecycle)
		})
	}
}

// TestAdoptionLifecycle_NeverRequestsARejectedMove pins that the adoption
// target is always reachable from the current state, and that a held target
// never yields a state that can authenticate.
func TestAdoptionLifecycle_NeverRequestsARejectedMove(t *testing.T) {
	all := []iam.Lifecycle{
		iam.LifecyclePending, iam.LifecycleActive, iam.LifecycleSuspended,
		iam.LifecycleLocked, iam.LifecycleDisabled, iam.LifecycleDeleting,
	}
	for _, current := range all {
		target := adoptionLifecycle(current, iam.LifecyclePending)
		assert.True(t, current.CanTransitionTo(target), "%s -> %s is rejected", current, target)
		assert.False(t, target.CanAuthenticate(), "%s adopted for a held registration became %s", current, target)
	}
	assert.Equal(t, iam.LifecycleActive, adoptionLifecycle(iam.LifecyclePending, iam.LifecycleActive))
}

// --------------------------------------------------------------------------
// RegisterSelfBegin — gate checks
// --------------------------------------------------------------------------

func TestRegisterSelfBegin_DisabledReturns403(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: false,
	})
	defer cleanup()

	w := postJSON(t, handler.RegisterSelfBegin, SelfRegisterBeginRequest{
		TenantName:  "Acme",
		Email:       "user@acme.com",
		DisplayName: "Alice",
	})

	assert.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, ErrSelfRegistrationDisabled, body["error"])
}

func TestRegisterSelfBegin_MissingTenantName(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: true,
	})
	defer cleanup()

	w := postJSON(t, handler.RegisterSelfBegin, SelfRegisterBeginRequest{
		Email:       "user@acme.com",
		DisplayName: "Alice",
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRegisterSelfBegin_MissingEmail(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: true,
	})
	defer cleanup()

	w := postJSON(t, handler.RegisterSelfBegin, SelfRegisterBeginRequest{
		TenantName:  "Acme",
		DisplayName: "Alice",
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRegisterSelfBegin_MissingDisplayName(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: true,
	})
	defer cleanup()

	w := postJSON(t, handler.RegisterSelfBegin, SelfRegisterBeginRequest{
		TenantName: "Acme",
		Email:      "user@acme.com",
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRegisterSelfBegin_InvalidIsolationModeRejected(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled:               true,
		AllowedIsolationModes: []string{"keyspace"},
		DefaultIsolationMode:  "keyspace",
	})
	defer cleanup()

	w := postJSON(t, handler.RegisterSelfBegin, SelfRegisterBeginRequest{
		TenantName:    "Acme",
		Email:         "user@acme.com",
		DisplayName:   "Alice",
		IsolationMode: "barrier",
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, ErrIsolationModeNotAllowed, body["error"])
}

func TestRegisterSelfBegin_DefaultIsolationModeApplied(t *testing.T) {
	// When the request omits isolation_mode and AllowedIsolationModes is
	// keyspace only, the default should be accepted (no 400).
	// The flow will fail at WebAuthn because the mock service doesn't expose
	// GetWebAuthnManager — but the gate validation passes.
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled:               true,
		AllowedIsolationModes: []string{"keyspace"},
		DefaultIsolationMode:  "keyspace",
	})
	defer cleanup()

	w := postJSON(t, handler.RegisterSelfBegin, SelfRegisterBeginRequest{
		TenantName:  "Acme Corp",
		Email:       "user@acme.com",
		DisplayName: "Alice",
		// IsolationMode intentionally omitted — default applies.
	})

	// Expected: passes gate, fails at WebAuthn (no manager) → 500.
	// Any status other than 400/403 means the gate passed.
	assert.NotEqual(t, http.StatusForbidden, w.Code)
	assert.NotEqual(t, http.StatusBadRequest, w.Code)
}

func TestRegisterSelfBegin_InvalidJSON(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: true,
	})
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{not json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.RegisterSelfBegin(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// --------------------------------------------------------------------------
// RegisterSelfFinish — gate + session checks
// --------------------------------------------------------------------------

func TestRegisterSelfFinish_DisabledReturns403(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: false,
	})
	defer cleanup()

	w := postJSON(t, handler.RegisterSelfFinish, SelfRegisterFinishRequest{
		SessionID:  "some-session",
		Credential: map[string]interface{}{"id": "abc"},
	})

	assert.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, ErrSelfRegistrationDisabled, body["error"])
}

func TestRegisterSelfFinish_MissingSessionID(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: true,
	})
	defer cleanup()

	w := postJSON(t, handler.RegisterSelfFinish, SelfRegisterFinishRequest{
		Credential: map[string]interface{}{"id": "abc"},
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRegisterSelfFinish_MissingCredential(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: true,
	})
	defer cleanup()

	w := postJSON(t, handler.RegisterSelfFinish, SelfRegisterFinishRequest{
		SessionID: "some-session",
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRegisterSelfFinish_ExpiredSession(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: true,
	})
	defer cleanup()

	// No session was stored → get returns not-ok.
	w := postJSON(t, handler.RegisterSelfFinish, SelfRegisterFinishRequest{
		SessionID:  "nonexistent-session-id",
		Credential: map[string]interface{}{"id": "abc"},
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, ErrRegistrationSessionExpired, body["error"])
}

func TestRegisterSelfFinish_InvalidJSON(t *testing.T) {
	handler, cleanup := buildHandlerWithRegEnabled(t, config.IAMSelfServiceRegistrationConfig{
		Enabled: true,
	})
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("not-json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.RegisterSelfFinish(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// --------------------------------------------------------------------------
// ApproveUser
// --------------------------------------------------------------------------

func TestApproveUser_MissingUserID(t *testing.T) {
	_, _, _, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/iam/users//approve", nil)
	w := httptest.NewRecorder()
	handler.ApproveUser(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestApproveUser_MissingTenantID(t *testing.T) {
	_, _, _, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/iam/users/user-1/approve", nil)
	req = withChiParams(req, map[string]string{"user_id": "10001"})
	w := httptest.NewRecorder()
	handler.ApproveUser(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestApproveUser_UnknownUserReturnsError(t *testing.T) {
	server, mockService, _, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()
	_ = server
	_ = mockService

	req := httptest.NewRequest(http.MethodPost, "/api/v1/iam/users/nonexistent/approve?tenant_id=acme", nil)
	req = withChiParams(req, map[string]string{"user_id": "nonexistent"})
	w := httptest.NewRecorder()
	handler.ApproveUser(w, req)
	// Identity store returns not-found → any non-2xx is acceptable.
	assert.NotEqual(t, http.StatusOK, w.Code)
}

// --------------------------------------------------------------------------
// RejectUser
// --------------------------------------------------------------------------

func TestRejectUser_MissingUserID(t *testing.T) {
	_, _, _, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/iam/users//reject", nil)
	w := httptest.NewRecorder()
	handler.RejectUser(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRejectUser_MissingTenantID(t *testing.T) {
	_, _, _, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/iam/users/user-1/reject", nil)
	req = withChiParams(req, map[string]string{"user_id": "10001"})
	w := httptest.NewRecorder()
	handler.RejectUser(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRejectUser_UnknownUserReturnsError(t *testing.T) {
	_, _, _, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/iam/users/nonexistent/reject?tenant_id=acme", nil)
	req = withChiParams(req, map[string]string{"user_id": "nonexistent"})
	w := httptest.NewRecorder()
	handler.RejectUser(w, req)
	assert.NotEqual(t, http.StatusOK, w.Code)
}

// --------------------------------------------------------------------------
// stringInSlice
// --------------------------------------------------------------------------

func TestStringInSlice_Found(t *testing.T) {
	assert.True(t, stringInSlice("keyspace", []string{"keyspace", "barrier"}))
}

func TestStringInSlice_NotFound(t *testing.T) {
	assert.False(t, stringInSlice("other", []string{"keyspace", "barrier"}))
}

func TestStringInSlice_EmptyList(t *testing.T) {
	assert.False(t, stringInSlice("keyspace", []string{}))
}

// --------------------------------------------------------------------------
// selfRegConfig
// --------------------------------------------------------------------------

func TestSelfRegConfig_NilServer(t *testing.T) {
	h := &IAMHandler{}
	cfg := h.selfRegConfig()
	assert.False(t, cfg.Enabled, "nil server should return zero config (disabled)")
}

func TestSelfRegConfig_ReadsFromServerConfig(t *testing.T) {
	server, _, _, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()

	server.config.IAMSelfServiceRegistration = config.IAMSelfServiceRegistrationConfig{
		Enabled:     true,
		DefaultRole: "Operator",
	}

	cfg := handler.selfRegConfig()
	assert.True(t, cfg.Enabled)
	assert.Equal(t, "Operator", cfg.DefaultRole)
}

// --------------------------------------------------------------------------
// Registration completes only the account its own begin created
// --------------------------------------------------------------------------

// stubCredentialLister reports the given WebAuthn credential ids for any
// account.
type stubCredentialLister []string

func (s stubCredentialLister) ListCredentials(_ context.Context, _, _ string) ([]iam.WebAuthnCredentialSummary, error) {
	out := make([]iam.WebAuthnCredentialSummary, 0, len(s))
	for _, id := range s {
		out = append(out, iam.WebAuthnCredentialSummary{ID: id})
	}
	return out, nil
}

// ceremonyCreds is a listCreds stub reporting exactly the given credentials.
func ceremonyCreds(ids ...string) func(context.Context) ([]iam.WebAuthnCredentialSummary, error) {
	return func(ctx context.Context) ([]iam.WebAuthnCredentialSummary, error) {
		return stubCredentialLister(ids).ListCredentials(ctx, "", "")
	}
}

// (d, unit) Only an already-exists result is turned into the conflict
// refusal; any other create error is passed through unchanged.
func TestRefuseExistingTenant(t *testing.T) {
	exists := &dberrors.QBError{Code: dberrors.ErrAlreadyExists, Op: "iam.CreateTenant",
		Err: &iam.IAMMessageError{Message: "tenant already exists: acme"}}
	assert.ErrorIs(t, refuseExistingTenant(exists), errRegistrationConflict)
	other := &dberrors.QBError{Code: dberrors.ErrStorage, Op: "iam.CreateTenant"}
	assert.Equal(t, error(other), refuseExistingTenant(other))
	assert.NoError(t, refuseExistingTenant(nil))
}

// ListCredentials reports what go-xkms holds for the account its ceremony
// made: exactly the one credential the finish enrolled, which selfRegFinish
// sends as "abc".
func (f *accountCreatingWebAuthnManager) ListCredentials(ctx context.Context, tenantID, email string) ([]iam.WebAuthnCredentialSummary, error) {
	return stubCredentialLister{"abc"}.ListCredentials(ctx, tenantID, email)
}

// ceremonyWebAuthnManager is the finish double that also lists the
// credentials enrolled to an account.
type ceremonyWebAuthnManager struct {
	fakeWebAuthnManager
	stubCredentialLister
}

// hookTenantManager wraps the test tenant manager: createErr makes the create
// fail, and afterCreate runs once the tenant exists.
type hookTenantManager struct {
	*testTenantManager
	createErr   error
	afterCreate func(ctx context.Context, tenantID string)
}

func (m *hookTenantManager) CreateTenant(ctx context.Context, opts iam.CreateTenantOptions) (*iam.Tenant, error) {
	if m.createErr != nil {
		return nil, m.createErr
	}
	tenant, err := m.testTenantManager.CreateTenant(ctx, opts)
	if err == nil && m.afterCreate != nil {
		m.afterCreate(ctx, tenant.ID)
	}
	return tenant, err
}

// selfRegHookService serves the hook tenant manager in place of the plain one.
type selfRegHookService struct {
	*selfRegService
	hooked *hookTenantManager
}

func (s *selfRegHookService) GetTenantManager(_ context.Context) (TenantManager, error) {
	return s.hooked, nil
}

const (
	adoptionTenant = "acme-inc"
	adoptionEmail  = "alice@acme.example"
)

// adoptionFixture wires a self-registration handler whose WebAuthn manager
// lists credIDs for the registrant, and whose tenant create either fails with
// createErr or runs seed once the tenant exists.
func adoptionFixture(t *testing.T, credIDs []string, createErr error,
	seed func(ctx context.Context, store *iam.IdentityStore, tenantID string),
) (*IAMHandler, *iam.IdentityStore) {
	t.Helper()
	handler := setupSelfRegHandler(t, config.IAMSelfServiceRegistrationConfig{
		Enabled:               true,
		AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
		DefaultIsolationMode:  config.TenantIsolationKeyspace,
	})
	base := handler.server.service.(*selfRegService)
	base.mgr = &ceremonyWebAuthnManager{stubCredentialLister: credIDs}
	hooked := &hookTenantManager{testTenantManager: base.tenants, createErr: createErr}
	if seed != nil {
		hooked.afterCreate = func(ctx context.Context, tenantID string) { seed(ctx, base.store, tenantID) }
	}
	handler.server.service = &selfRegHookService{selfRegService: base, hooked: hooked}
	return handler, base.store
}

// seedAccount creates the registrant's account in the tenant with attrs and,
// when withRole, the tenant's built-in roles.
func seedAccount(t *testing.T, attrs map[string]string, withRole bool) func(context.Context, *iam.IdentityStore, string) {
	return func(ctx context.Context, store *iam.IdentityStore, tenantID string) {
		u, err := store.CreateUser(ctx, tenantID, iam.CreateUserOptions{
			Email:      adoptionEmail,
			Username:   deriveHandle(adoptionEmail),
			Name:       "Existing",
			Lifecycle:  iam.LifecycleActive,
			Attributes: attrs,
		})
		require.NoError(t, err)
		if withRole {
			role, err := store.GetRoleByName(ctx, tenantID, builtInRoleName("Admin"))
			require.NoError(t, err)
			require.NoError(t, store.AssignRole(ctx, tenantID, u.ID, role.ID))
		}
	}
}

// requireRefusedFinish asserts the finish was refused as a conflict and
// carries no tokens.
func requireRefusedFinish(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	require.Equal(t, http.StatusConflict, w.Code, "finish body: %s", w.Body.String())
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, ErrRegistrationConflict, body["error"])
	assert.NotContains(t, body, "access_token")
	assert.NotContains(t, body, "refresh_token")
}

// selfRegBeginRaw posts a registration begin and returns the response
// unchecked, for the cases begin refuses.
func selfRegBeginRaw(t *testing.T, handler *IAMHandler, tenantName, email string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(SelfRegisterBeginRequest{
		TenantName: tenantName, Email: email, DisplayName: "User",
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register/begin", bytes.NewReader(body))
	w := httptest.NewRecorder()
	handler.RegisterSelfBegin(w, req)
	return w
}

// requireRefusedBegin asserts a begin was refused with status and, when msg
// is set, that error, and opened no session and minted no token.
func requireRefusedBegin(t *testing.T, w *httptest.ResponseRecorder, status int, msg string) {
	t.Helper()
	require.Equal(t, status, w.Code, "begin body: %s", w.Body.String())
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	if msg != "" {
		assert.Equal(t, msg, body["error"])
	}
	assert.NotContains(t, body, "session_id")
	assert.NotContains(t, body, "access_token")
	assert.NotContains(t, body, "refresh_token")
}

func storedRegistrant(t *testing.T, store *iam.IdentityStore) (*iam.User, []*iam.Role) {
	t.Helper()
	ctx := context.Background()
	u, err := store.GetUserByEmail(ctx, adoptionTenant, adoptionEmail)
	require.NoError(t, err)
	roles, err := store.GetUserRoles(ctx, adoptionTenant, u.ID)
	require.NoError(t, err)
	return u, roles
}

// (a) An account that already holds a role binding is not this ceremony's:
// begin, which creates the registrant's account, refuses its email.
func TestRegisterSelfBegin_RefusesAccountHoldingRoles(t *testing.T) {
	handler, store := adoptionFixture(t, []string{"abc"}, nil, seedAccount(t, nil, true))

	w := selfRegBeginRaw(t, handler, "Acme Inc", adoptionEmail)
	requireRefusedBegin(t, w, http.StatusConflict, "email already exists")

	// The seeded bindings are all it holds: the registration granted nothing more.
	u, roles := storedRegistrant(t, store)
	assert.Len(t, roles, 1, "no role granted")
	assert.Equal(t, "Existing", u.Name, "account not adopted")
	assert.NotContains(t, u.Attributes, "self_registered")
}

// (b) An account whose credentials are not exactly the one this ceremony
// enrolled is not this ceremony's: begin refuses its email before any
// ceremony runs, whatever credentials it holds.
func TestRegisterSelfBegin_RefusesAccountWithForeignCredential(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []string
	}{
		{"other credential", []string{"other"}},
		{"more than one", []string{"abc", "other"}},
		{"none", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, store := adoptionFixture(t, tc.ids, nil, seedAccount(t, nil, false))

			w := selfRegBeginRaw(t, handler, "Acme Inc", adoptionEmail)
			requireRefusedBegin(t, w, http.StatusConflict, "email already exists")

			u, roles := storedRegistrant(t, store)
			assert.Empty(t, roles, "no role granted")
			assert.Equal(t, "Existing", u.Name, "account not adopted")
		})
	}
}

// (c) An account already marked self-registered belongs to an earlier
// registration and is not taken over: begin refuses its email, and a finish
// replayed after a completed registration is refused.
func TestRegisterSelfBegin_RefusesAlreadySelfRegisteredAccount(t *testing.T) {
	t.Run("seeded account", func(t *testing.T) {
		handler, store := adoptionFixture(t, []string{"abc"}, nil,
			seedAccount(t, map[string]string{"self_registered": "true"}, false))

		w := selfRegBeginRaw(t, handler, "Acme Inc", adoptionEmail)
		requireRefusedBegin(t, w, http.StatusConflict, "email already exists")

		u, roles := storedRegistrant(t, store)
		assert.Empty(t, roles, "no role granted")
		assert.Equal(t, "Existing", u.Name, "account not adopted")
	})

	// A registration that has finished cannot be finished again: the session
	// is spent, so a replay takes over nothing and mints nothing.
	t.Run("replayed finish", func(t *testing.T) {
		handler, store := adoptionFixture(t, []string{"abc"}, nil, nil)
		sessionID := selfRegBegin(t, handler, "Acme Inc", adoptionEmail)

		w := selfRegFinish(t, handler, sessionID)
		require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())
		before, rolesBefore := storedRegistrant(t, store)

		w = selfRegFinish(t, handler, sessionID)
		require.Equal(t, http.StatusBadRequest, w.Code, "replayed finish body: %s", w.Body.String())
		var body map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, ErrRegistrationSessionExpired, body["error"])
		assert.NotContains(t, body, "access_token")
		assert.NotContains(t, body, "refresh_token")

		after, rolesAfter := storedRegistrant(t, store)
		assert.Equal(t, before.ID, after.ID, "the account is unchanged")
		assert.Len(t, rolesAfter, len(rolesBefore), "the replay granted nothing")
	})
}

// (d) A registrant whose tenant create reports the tenant already exists did
// not create the tenant and is refused at begin, before any account is
// touched.
func TestRegisterSelfBegin_SecondFinisherRefused(t *testing.T) {
	exists := &dberrors.QBError{
		Code: dberrors.ErrAlreadyExists,
		Op:   "iam.CreateTenant",
		Err:  &iam.IAMMessageError{Message: "tenant already exists: " + adoptionTenant},
	}
	handler, store := adoptionFixture(t, []string{"abc"}, exists, nil)

	// Begin creates the tenant, so a second registrant for a tenant that
	// already exists is refused there, before any account is touched.
	w := selfRegBeginRaw(t, handler, "Acme Inc", adoptionEmail)
	requireRefusedBegin(t, w, http.StatusConflict, "")

	_, err := store.GetUserByEmail(context.Background(), adoptionTenant, adoptionEmail)
	assert.Error(t, err, "no account adopted or created")
}

// (e) The account begin created for this ceremony is activated by finish and
// holds Admin.
func TestRegisterSelfFinish_AdoptsOwnCeremonyAccount(t *testing.T) {
	handler, store := adoptionFixture(t, []string{"abc"}, nil, nil)
	sessionID := selfRegBegin(t, handler, "Acme Inc", adoptionEmail)

	w := selfRegFinish(t, handler, sessionID)
	require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())
	var resp SelfRegisterFinishResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.AccessToken)

	u, roles := storedRegistrant(t, store)
	assert.Equal(t, resp.UserID, u.ID)
	assert.Equal(t, "true", u.Attributes["self_registered"])
	require.NotEmpty(t, roles, "Admin granted")
	names := make([]string, 0, len(roles))
	for _, role := range roles {
		names = append(names, role.Name)
	}
	assert.Contains(t, names, builtInRoleName("Admin"), "Admin granted")
}
