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

package iam

import (
	"context"
	"errors"
	"testing"
	"time"
)

// stubLinkAdminResolver answers IsAdministrativeAccount with a set answer or
// error.
type stubLinkAdminResolver struct {
	admin bool
	err   error
}

func (s stubLinkAdminResolver) IsAdministrativeAccount(context.Context, string, string) (bool, error) {
	return s.admin, s.err
}

// stubLinkLister answers ListCredentials with a set list or error.
type stubLinkLister struct {
	creds []WebAuthnCredentialSummary
	err   error
}

func (s stubLinkLister) ListCredentials(context.Context, string, string) ([]WebAuthnCredentialSummary, error) {
	return s.creds, s.err
}

// failingSecretMFAStorage returns a set error from GetSecret.
type failingSecretMFAStorage struct {
	*MemoryMFAStorage
	err error
}

func (s failingSecretMFAStorage) GetSecret(context.Context, uint64, string) (*MFASecret, error) {
	return nil, s.err
}

func mfaWithSecret(t *testing.T, userID uint64, tenantID string, verified bool) *MemoryMFAStorage {
	t.Helper()
	store := NewMemoryMFAStorage()
	err := store.SaveSecret(context.Background(), &MFASecret{
		ID:          "secret-1",
		UserID:      userID,
		TenantID:    tenantID,
		Secret:      "JBSWY3DPEHPK3PXP",
		Algorithm:   MFAAlgorithmSHA1,
		Digits:      6,
		Period:      30,
		Issuer:      "quicbaas",
		AccountName: "alice@acme.com",
		Verified:    verified,
		Created:     time.Now(),
	})
	if err != nil {
		t.Fatalf("save secret: %v", err)
	}
	return store
}

func isLinkRefusal(err error) bool {
	var r *linkTargetRefusalError
	return errors.As(err, &r)
}

func TestLinkTargetGuard_Rules(t *testing.T) {
	ctx := context.Background()
	const tenant = "tenant-acme"
	user := &User{ID: 42, TenantID: tenant, Email: "alice@acme.com"}

	cases := []struct {
		name     string
		guard    LinkTargetGuard
		user     *User
		eligible bool
	}{
		{"plain user is eligible", NewLinkTargetGuard(stubLinkAdminResolver{}, NewMemoryMFAStorage(), stubLinkLister{}), user, true},
		{"admin is refused", NewLinkTargetGuard(stubLinkAdminResolver{admin: true}, NewMemoryMFAStorage(), nil), user, false},
		{"resolver error is refused", NewLinkTargetGuard(stubLinkAdminResolver{err: errors.New("lookup failed")}, NewMemoryMFAStorage(), nil), user, false},
		{"verified TOTP secret is refused", NewLinkTargetGuard(stubLinkAdminResolver{}, mfaWithSecret(t, 42, tenant, true), nil), user, false},
		{"unverified TOTP secret is eligible", NewLinkTargetGuard(stubLinkAdminResolver{}, mfaWithSecret(t, 42, tenant, false), nil), user, true},
		{"GetSecret error is refused", NewLinkTargetGuard(stubLinkAdminResolver{}, failingSecretMFAStorage{MemoryMFAStorage: NewMemoryMFAStorage(), err: errors.New("storage down")}, nil), user, false},
		{"GetSecret not-enrolled is eligible", NewLinkTargetGuard(stubLinkAdminResolver{}, failingSecretMFAStorage{MemoryMFAStorage: NewMemoryMFAStorage(), err: ErrMFANotEnrolled}, nil), user, true},
		{"WebAuthn credential is refused", NewLinkTargetGuard(stubLinkAdminResolver{}, NewMemoryMFAStorage(), stubLinkLister{creds: []WebAuthnCredentialSummary{{ID: "cred-1"}}}), user, false},
		{"lister error is refused", NewLinkTargetGuard(stubLinkAdminResolver{}, NewMemoryMFAStorage(), stubLinkLister{err: errors.New("list failed")}), user, false},
		{"nil lister means WebAuthn not configured", NewLinkTargetGuard(stubLinkAdminResolver{}, NewMemoryMFAStorage(), nil), user, true},
		{"user without email is refused", NewLinkTargetGuard(stubLinkAdminResolver{}, NewMemoryMFAStorage(), stubLinkLister{}), &User{ID: 42, TenantID: tenant}, false},
		{"nil user is refused", NewLinkTargetGuard(stubLinkAdminResolver{}, NewMemoryMFAStorage(), nil), nil, false},
		{"nil resolver fails closed", NewLinkTargetGuard(nil, NewMemoryMFAStorage(), nil), user, false},
		{"nil MFA storage fails closed", NewLinkTargetGuard(stubLinkAdminResolver{}, nil, nil), user, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.guard.CheckLinkTarget(ctx, tenant, tc.user)
			if tc.eligible && err != nil {
				t.Fatalf("CheckLinkTarget = %v, want eligible", err)
			}
			if !tc.eligible {
				if err == nil {
					t.Fatal("CheckLinkTarget = nil, want refusal")
				}
				if !isLinkRefusal(err) {
					t.Fatalf("CheckLinkTarget = %T, want a link refusal", err)
				}
			}
		})
	}
}

func isLinkTargetIneligible(err error) bool {
	var e *LinkTargetIneligibleError
	return errors.As(err, &e) && errors.Is(err, ErrLinkTargetIneligible)
}

func isEmailDomainNotAllowed(err error) bool {
	var e *EmailDomainNotAllowedError
	return errors.As(err, &e) && errors.Is(err, ErrEmailDomainNotAllowed)
}

// newLinkByEmailHarness returns a callback harness whose IdP email matches an
// existing local user, with AllowedEmailDomains set to the email's domain.
func newLinkByEmailHarness(t *testing.T, guard LinkTargetGuard) (*callbackHarness, *User) {
	t.Helper()
	h := newCallbackHarness(t, nil, []string{"role-default"})
	h.provider.AllowedEmailDomains = []string{"acme.com"}
	mustUpdateProvider(t, h)
	h.manager.linkGuard = guard
	user, err := h.identityStore.CreateUser(h.ctx, h.provider.TenantID, CreateUserOptions{
		ID:       "alice",
		Email:    "alice@acme.com",
		Username: "alice",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return h, user
}

func runLinkByEmailLogin(t *testing.T, h *callbackHarness) (*FederationResult, error) {
	t.Helper()
	stateToken, nonce := h.begin(t)
	h.idp.idTokenFn = func(issuer string) string {
		return h.idp.signedIDToken(issuer, nonce, nil) // email alice@acme.com
	}
	return h.manager.HandleCallback(h.ctx, stateToken, "auth-code")
}

func assertNoLinkByEmail(t *testing.T, h *callbackHarness, user *User, res *FederationResult) {
	t.Helper()
	if res != nil {
		t.Fatal("a refused link must return no tokens")
	}
	links, _ := h.manager.linkStorage.GetLinksByUser(h.ctx, user.ID)
	if len(links) != 0 {
		t.Fatalf("a refused link must create no link, got %d", len(links))
	}
	if _, err := h.manager.linkStorage.GetLinkByExternal(h.ctx, h.provider.ID, "idp|user-1"); err == nil {
		t.Fatal("a refused link must create no link for the external identity")
	}
	got, err := h.identityStore.GetUserByEmail(h.ctx, h.provider.TenantID, "alice@acme.com")
	if err != nil || got.ID != user.ID {
		t.Fatalf("a refused link must provision no new user: got %v, %v", got, err)
	}
}

func TestHandleCallback_LinkTargetGuard(t *testing.T) {
	t.Run("plain user is linked and gets tokens", func(t *testing.T) {
		h, user := newLinkByEmailHarness(t, NewLinkTargetGuard(stubLinkAdminResolver{}, NewMemoryMFAStorage(), stubLinkLister{}))
		res, err := runLinkByEmailLogin(t, h)
		if err != nil {
			t.Fatalf("HandleCallback: %v", err)
		}
		if res == nil || res.Provisioned {
			t.Fatalf("expected a link to the existing user, got %+v", res)
		}
		link, err := h.manager.linkStorage.GetLinkByExternal(h.ctx, h.provider.ID, "idp|user-1")
		if err != nil || link.UserID != user.ID {
			t.Fatalf("expected link to user %d, got %v, %v", user.ID, link, err)
		}
	})

	refusals := []struct {
		name  string
		guard func(t *testing.T, user *User) LinkTargetGuard
	}{
		{"admin is refused", func(*testing.T, *User) LinkTargetGuard {
			return NewLinkTargetGuard(stubLinkAdminResolver{admin: true}, NewMemoryMFAStorage(), nil)
		}},
		{"TOTP user is refused", func(t *testing.T, u *User) LinkTargetGuard {
			return NewLinkTargetGuard(stubLinkAdminResolver{}, mfaWithSecret(t, u.ID, u.TenantID, true), nil)
		}},
		{"WebAuthn user is refused", func(*testing.T, *User) LinkTargetGuard {
			return NewLinkTargetGuard(stubLinkAdminResolver{}, NewMemoryMFAStorage(), stubLinkLister{creds: []WebAuthnCredentialSummary{{ID: "cred-1"}}})
		}},
		{"manager without guard refuses", func(*testing.T, *User) LinkTargetGuard { return nil }},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			h, user := newLinkByEmailHarness(t, nil)
			h.manager.linkGuard = tc.guard(t, user)
			res, err := runLinkByEmailLogin(t, h)
			if !isLinkTargetIneligible(err) {
				t.Fatalf("HandleCallback err = %v, want ErrLinkTargetIneligible", err)
			}
			assertNoLinkByEmail(t, h, user, res)
		})
	}

	t.Run("empty domain list is refused at configuration", func(t *testing.T) {
		h, _ := newLinkByEmailHarness(t, NewLinkTargetGuard(stubLinkAdminResolver{}, NewMemoryMFAStorage(), nil))
		cleared := *h.provider
		cleared.AllowedEmailDomains = nil
		if err := h.manager.UpdateProvider(h.ctx, &cleared); !errors.Is(err, ErrProviderInvalid) {
			t.Fatalf("UpdateProvider err = %v, want a validation refusal", err)
		}
		cleared.AllowedEmailDomains = []string{" "}
		if err := h.manager.UpdateProvider(h.ctx, &cleared); !errors.Is(err, ErrProviderInvalid) {
			t.Fatalf("UpdateProvider with a blank domain err = %v, want a validation refusal", err)
		}
	})
}

// newLinkAccountFixture creates a provider with linking enabled whose
// userinfo returns claims, and a local user u@example.com.
func newLinkAccountFixture(t *testing.T, claims string, domains []string) (*DefaultFederationManager, *ExternalProvider, *User) {
	t.Helper()
	manager, providerStorage, _, _, identityStore, _ := setupTestFederationManager(t)
	ctx := context.Background()
	srv := userInfoServer(t, claims)
	provider := createTestProvider("tenant1", "okta")
	provider.ID = "provider-guard"
	provider.UserInfoURL = srv.URL
	provider.AllowedEmailDomains = domains
	provider.ApplyDefaults()
	if err := providerStorage.CreateProvider(ctx, provider); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	user, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{
		ID:       "user-guard",
		Email:    "u@example.com",
		Username: "uguard",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return manager, provider, user
}

const verifiedLinkClaims = `{"sub":"ext-guard","email":"u@example.com","email_verified":true,"name":"U"}`

func assertNoLinkAccount(t *testing.T, m *DefaultFederationManager, user *User) {
	t.Helper()
	links, _ := m.linkStorage.GetLinksByUser(context.Background(), user.ID)
	if len(links) != 0 {
		t.Fatalf("a refused link must create no link, got %d", len(links))
	}
}

func TestLinkAccount_LinkTargetRules(t *testing.T) {
	ctx := context.Background()

	t.Run("empty domain list is refused at configuration", func(t *testing.T) {
		m, _, _, _, _, _ := setupTestFederationManager(t)
		p := createTestProvider("tenant1", "nodomains")
		p.AllowedEmailDomains = nil
		if err := m.RegisterProvider(ctx, p); !errors.Is(err, ErrProviderInvalid) {
			t.Fatalf("RegisterProvider err = %v, want a validation refusal", err)
		}
		p.AllowLinking = false
		if err := m.RegisterProvider(ctx, p); err != nil {
			t.Fatalf("RegisterProvider without linking: %v", err)
		}
	})

	t.Run("email outside the list is refused", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"corp.example"})
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		if !isEmailDomainNotAllowed(err) {
			t.Fatalf("LinkAccount err = %v, want ErrEmailDomainNotAllowed", err)
		}
		assertNoLinkAccount(t, m, u)
	})

	t.Run("missing email is refused", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, `{"sub":"ext-guard","name":"U"}`, []string{"example.com"})
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		var e *MissingEmailClaimError
		if !errors.As(err, &e) {
			t.Fatalf("LinkAccount err = %v, want ErrMissingEmailClaim", err)
		}
		assertNoLinkAccount(t, m, u)
	})

	t.Run("unverified email is refused", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, `{"sub":"ext-guard","email":"u@example.com","email_verified":false}`, []string{"example.com"})
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		var e *EmailNotVerifiedError
		if !errors.As(err, &e) {
			t.Fatalf("LinkAccount err = %v, want ErrEmailNotVerified", err)
		}
		assertNoLinkAccount(t, m, u)
	})

	t.Run("ineligible user is refused", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		m.linkGuard = NewLinkTargetGuard(stubLinkAdminResolver{admin: true}, NewMemoryMFAStorage(), nil)
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		if !isLinkTargetIneligible(err) {
			t.Fatalf("LinkAccount err = %v, want ErrLinkTargetIneligible", err)
		}
		assertNoLinkAccount(t, m, u)
	})

	t.Run("manager without guard refuses", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		m.linkGuard = nil
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		if !isLinkTargetIneligible(err) {
			t.Fatalf("LinkAccount err = %v, want ErrLinkTargetIneligible", err)
		}
		assertNoLinkAccount(t, m, u)
	})

	t.Run("eligible user with allowed verified email is linked", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"Example.com"})
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err != nil {
			t.Fatalf("LinkAccount: %v", err)
		}
		links, err := m.GetUserLinks(ctx, u.ID, "tenant1")
		if err != nil || len(links) != 1 || links[0].ExternalID != "ext-guard" {
			t.Fatalf("GetUserLinks = %v, %v, want one link to ext-guard", links, err)
		}
	})
}
