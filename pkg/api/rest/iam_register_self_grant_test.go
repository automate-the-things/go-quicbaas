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
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// requireHoldsBuiltInRoles asserts that user holds exactly the tenant's
// built-in roles with the given names, by the role IDs the tenant carries.
// A role NAME in User.Roles fails it: Roles holds IDs, and a name resolves to
// no role.
func requireHoldsBuiltInRoles(t *testing.T, store *iam.IdentityStore, tenantID string, user *iam.User, names ...string) {
	t.Helper()
	want := make([]string, 0, len(names))
	for _, name := range names {
		role, err := store.GetRoleByName(context.Background(), tenantID, name)
		require.NoError(t, err, "tenant %s carries no built-in role %q", tenantID, name)
		want = append(want, role.ID)
	}
	assert.ElementsMatch(t, want, user.Roles,
		"the registrant must hold the role IDs of %v, not their names", names)
}

// selfRegFixture returns the handler with the store and tenant manager behind
// it, so a test can inspect the registrant or change how tenants are seeded.
func selfRegFixture(t *testing.T, cfg config.IAMSelfServiceRegistrationConfig) (*IAMHandler, *selfRegService) {
	t.Helper()
	handler := setupSelfRegHandler(t, cfg)
	svc, ok := handler.server.service.(*selfRegService)
	require.True(t, ok, "expected selfRegService backing the handler")
	return handler, svc
}

func TestRegisterSelfFinish_GrantsAdminAndDefaultRoleIDs(t *testing.T) {
	for _, tc := range []struct {
		name        string
		defaultRole string
		want        []string
	}{
		{"configured default role", "Auditor", []string{qrdbsdk.RoleNameAdmin, "auditor"}},
		{"default role is Admin", "Admin", []string{qrdbsdk.RoleNameAdmin}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, svc := selfRegFixture(t, config.IAMSelfServiceRegistrationConfig{
				Enabled:               true,
				DefaultRole:           tc.defaultRole,
				AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
				DefaultIsolationMode:  config.TenantIsolationKeyspace,
			})

			sessionID := selfRegBegin(t, handler, "Grant Co", "grace@grant.example")
			w := selfRegFinish(t, handler, sessionID)
			require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())

			user, err := svc.store.GetUserByEmail(context.Background(), "grant-co", "grace@grant.example")
			require.NoError(t, err)
			requireHoldsBuiltInRoles(t, svc.store, "grant-co", user, tc.want...)
		})
	}
}

// TestRegisterSelfFinish_SessionTokenCarriesGrantedRoles checks that the
// registrant's session is minted after the role grant: the access token's
// Roles claim carries the tenant's admin role ID and the default role ID.
func TestRegisterSelfFinish_SessionTokenCarriesGrantedRoles(t *testing.T) {
	for _, tc := range []struct {
		name        string
		defaultRole string
		want        []string
	}{
		{"configured default role", "Auditor", []string{qrdbsdk.RoleNameAdmin, "auditor"}},
		{"default role is Admin", "Admin", []string{qrdbsdk.RoleNameAdmin}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, svc := selfRegFixture(t, config.IAMSelfServiceRegistrationConfig{
				Enabled:               true,
				DefaultRole:           tc.defaultRole,
				AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
				DefaultIsolationMode:  config.TenantIsolationKeyspace,
			})

			sessionID := selfRegBegin(t, handler, "Grant Co", "grace@grant.example")
			w := selfRegFinish(t, handler, sessionID)
			require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())

			var resp SelfRegisterFinishResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			require.NotEmpty(t, resp.AccessToken)

			claims, err := svc.provider.ValidateAccessToken(context.Background(), resp.AccessToken)
			require.NoError(t, err)

			want := make([]string, 0, len(tc.want))
			for _, name := range tc.want {
				role, err := svc.store.GetRoleByName(context.Background(), "grant-co", name)
				require.NoError(t, err, "tenant grant-co carries no built-in role %q", name)
				want = append(want, role.ID)
			}
			assert.ElementsMatch(t, want, claims.Roles,
				"the session token must carry the role IDs granted at registration")
		})
	}
}

func TestRegisterSelfBegin_RoleGrantFailureRefusesRegistration(t *testing.T) {
	handler, svc := selfRegFixture(t, config.IAMSelfServiceRegistrationConfig{
		Enabled:               true,
		AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
		DefaultIsolationMode:  config.TenantIsolationKeyspace,
	})
	// A tenant created without its built-in roles: the Admin role cannot be
	// resolved, so the grant fails.
	svc.tenants.roleSeeder = nil

	// The roles are granted at begin, before the ceremony opens, so begin is
	// where the registration is refused.
	w := postSelfRegBegin(handler, `{"tenant_name":"Bare Co","email":"bob@bare.example","display_name":"Bob"}`)

	require.Equal(t, http.StatusInternalServerError, w.Code, "begin body: %s", w.Body.String())
	assert.Empty(t, w.Header().Values("Set-Cookie"), "a refused registration must set no session cookie")

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.NotContains(t, body, "access_token", "a refused registration must mint no token")
	assert.NotContains(t, body, "refresh_token", "a refused registration must mint no token")

	_, err := svc.store.GetUserByEmail(context.Background(), "bare-co", "bob@bare.example")
	assert.True(t, iam.IsUserNotFound(err),
		"the account must be deleted when its roles cannot be granted, got %v", err)
}

// rereadFaultUserStorage fails the first user read after finish's final write:
// the write that activates an account already holding its roles. Begin grants
// the roles while the account is still pending, and the ceremony reads the
// account before finish activates it, so arming on the activating write is
// what makes the failed read RegisterSelfFinish's re-read on the ungated path.
// It records the context state of the cleanup's writes.
type rereadFaultUserStorage struct {
	iam.UserStorage
	mu             sync.Mutex
	armed, fired   bool
	cancel         context.CancelFunc
	cleanupCtxErrs []error
}

func (s *rereadFaultUserStorage) UpdateUser(ctx context.Context, user *iam.User) error {
	if err := s.UserStorage.UpdateUser(ctx, user); err != nil {
		return err
	}
	if len(user.Roles) > 0 && user.Lifecycle == iam.LifecycleActive {
		s.mu.Lock()
		s.armed = true
		s.mu.Unlock()
	}
	return nil
}

func (s *rereadFaultUserStorage) GetUser(ctx context.Context, tenantID string, userID uint64) (*iam.User, error) {
	s.mu.Lock()
	if s.armed {
		s.armed = false
		s.fired = true
		cancel := s.cancel
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil, errors.New("user store unavailable")
	}
	s.mu.Unlock()
	return s.UserStorage.GetUser(ctx, tenantID, userID)
}

func (s *rereadFaultUserStorage) MarkUserDeleting(ctx context.Context, tenantID string, userID uint64) error {
	s.mu.Lock()
	s.cleanupCtxErrs = append(s.cleanupCtxErrs, ctx.Err())
	s.mu.Unlock()
	return s.UserStorage.MarkUserDeleting(ctx, tenantID, userID)
}

func (s *rereadFaultUserStorage) DeleteUser(ctx context.Context, tenantID string, userID uint64) error {
	s.mu.Lock()
	s.cleanupCtxErrs = append(s.cleanupCtxErrs, ctx.Err())
	s.mu.Unlock()
	return s.UserStorage.DeleteUser(ctx, tenantID, userID)
}

func selfRegFixtureWithFault(t *testing.T, cfg config.IAMSelfServiceRegistrationConfig) (*IAMHandler, *selfRegService, *rereadFaultUserStorage) {
	t.Helper()
	fault := &rereadFaultUserStorage{}
	handler := setupSelfRegHandlerWithUserStorage(t, cfg, func(inner iam.UserStorage) iam.UserStorage {
		fault.UserStorage = inner
		return fault
	})
	svc, ok := handler.server.service.(*selfRegService)
	require.True(t, ok, "expected selfRegService backing the handler")
	return handler, svc, fault
}

// selfRegFinishCtx is selfRegFinish with the request bound to ctx.
func selfRegFinishCtx(t *testing.T, handler *IAMHandler, ctx context.Context, sessionID string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(SelfRegisterFinishRequest{
		SessionID:  sessionID,
		Credential: map[string]interface{}{"id": "abc", "response": map[string]interface{}{}},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register/finish", bytes.NewReader(body)).WithContext(ctx)
	w := httptest.NewRecorder()
	handler.RegisterSelfFinish(w, req)
	return w
}

func TestRegisterSelfFinish_RereadFailureRefusesRegistration(t *testing.T) {
	cases := []struct {
		name, tenant, slug, email string
		cancelled                 bool
	}{
		{name: "the re-read fails", tenant: "Reread Co", slug: "reread-co", email: "rita@reread.example"},
		{name: "the re-read fails after the client went away", tenant: "Reread Gone Co", slug: "reread-gone-co", email: "rita@reread.example", cancelled: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, svc, fault := selfRegFixtureWithFault(t, config.IAMSelfServiceRegistrationConfig{
				Enabled:               true,
				DefaultRole:           "Admin",
				AllowedIsolationModes: []string{config.TenantIsolationKeyspace},
				DefaultIsolationMode:  config.TenantIsolationKeyspace,
			})

			sessionID := selfRegBegin(t, handler, tc.tenant, tc.email)
			ctx := context.Background()
			if tc.cancelled {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
				fault.mu.Lock()
				fault.cancel = cancel
				fault.mu.Unlock()
			}
			w := selfRegFinishCtx(t, handler, ctx, sessionID)

			fault.mu.Lock()
			fired := fault.fired
			fault.mu.Unlock()
			require.True(t, fired, "the post-activation re-read must be reached")

			// A failed read is not proof the tenant is safe to remove: the
			// finish answers a retryable error and deletes nothing.
			require.Equal(t, http.StatusServiceUnavailable, w.Code, "finish body: %s", w.Body.String())
			assert.NotEmpty(t, w.Header().Get("Retry-After"))
			assert.Empty(t, w.Header().Values("Set-Cookie"), "an unread account must set no session cookie")

			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.NotContains(t, body, "access_token", "an unread account must mint no token")
			assert.NotContains(t, body, "refresh_token", "an unread account must mint no token")

			user, err := svc.store.GetUserByEmail(context.Background(), tc.slug, tc.email)
			require.NoError(t, err, "the activated account must be kept when it cannot be read back")
			assert.Equal(t, iam.LifecycleActive, user.Lifecycle)
			tenant, err := svc.tenants.GetTenant(context.Background(), tc.slug)
			require.NoError(t, err, "the tenant must be kept")
			assert.NotNil(t, tenant.SelfRegistration, "the record stays for the sweep to reconcile")
		})
	}
}

func TestGrantBuiltInRole(t *testing.T) {
	ctx := context.Background()
	_, svc := selfRegFixture(t, config.IAMSelfServiceRegistrationConfig{Enabled: true})

	const tenantID = "grant-tenant"
	_, err := svc.tenants.CreateTenant(ctx, iam.CreateTenantOptions{ID: tenantID, Name: "Grant Tenant"})
	require.NoError(t, err)
	user, err := svc.store.CreateUser(ctx, tenantID, iam.CreateUserOptions{
		Username: "grantee",
		Email:    "grantee@example.com",
		Name:     "Grantee",
	})
	require.NoError(t, err)

	t.Run("re-granting a held role is a no-op success", func(t *testing.T) {
		require.NoError(t, grantBuiltInRole(ctx, svc.store, tenantID, user.ID, qrdbsdk.RoleNameAdmin))
		require.NoError(t, grantBuiltInRole(ctx, svc.store, tenantID, user.ID, qrdbsdk.RoleNameAdmin))

		got, err := svc.store.GetUser(ctx, tenantID, user.ID)
		require.NoError(t, err)
		requireHoldsBuiltInRoles(t, svc.store, tenantID, got, qrdbsdk.RoleNameAdmin)
	})

	t.Run("a role the tenant does not carry is a typed error", func(t *testing.T) {
		err := grantBuiltInRole(ctx, svc.store, tenantID, user.ID, "no-such-role")

		var grantErr *SelfRegistrationRoleGrantError
		require.True(t, errors.As(err, &grantErr), "got %v", err)
		assert.Equal(t, "no-such-role", grantErr.Role)
		assert.Equal(t, tenantID, grantErr.TenantID)
		assert.True(t, iam.IsRoleNotFound(err), "the store's cause must stay readable, got %v", err)
	})

	t.Run("an unknown user is a typed error", func(t *testing.T) {
		err := grantBuiltInRole(ctx, svc.store, tenantID, 999999, qrdbsdk.RoleNameAdmin)

		var grantErr *SelfRegistrationRoleGrantError
		require.True(t, errors.As(err, &grantErr), "got %v", err)
		assert.Equal(t, qrdbsdk.RoleNameAdmin, grantErr.Role)
	})
}

func TestBuiltInRoleName(t *testing.T) {
	assert.Equal(t, qrdbsdk.RoleNameAdmin, builtInRoleName("Admin"))
	assert.Equal(t, "so", builtInRoleName("SO"))
	assert.Equal(t, "user", builtInRoleName("User"))
}
