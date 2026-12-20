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
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// stubLinkAdminResolver answers IsAdministrativeAccount with a set answer or
// error.
// stubLinkDirectory answers the guard's account and role reads: users by
// email, roles by identifier, and the owner system role by name.
type stubLinkDirectory struct {
	users   map[string]*User
	roles   map[string]*Role
	ownerID string
	userErr error
	roleErr error
}

func (d stubLinkDirectory) GetUserByEmail(_ context.Context, _, email string) (*User, error) {
	if d.userErr != nil {
		return nil, d.userErr
	}
	u, ok := d.users[email]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (d stubLinkDirectory) GetRoleByName(_ context.Context, tenantID, name string) (*qrdbsdk.Role, error) {
	id := d.ownerID
	if id == "" {
		id = "owner-role"
	}
	return &qrdbsdk.Role{ID: id, Name: name, TenantID: tenantID, System: true}, nil
}

func (d stubLinkDirectory) GetRole(_ context.Context, _, roleID string) (*Role, error) {
	if d.roleErr != nil {
		return nil, d.roleErr
	}
	r, ok := d.roles[roleID]
	if !ok {
		return nil, ErrRoleNotFound
	}
	return r, nil
}

// plainLinkDirectory holds one account, with the given roles, and the roles.
func plainLinkDirectory(u *User, roles ...*Role) stubLinkDirectory {
	d := stubLinkDirectory{users: map[string]*User{}, roles: map[string]*Role{}}
	if u != nil {
		cp := *u
		// A stored account always has a state; one the test left unset is
		// stored active, the only state a link target may be in.
		if cp.Lifecycle == "" {
			cp.Lifecycle = LifecycleActive
		}
		for _, r := range roles {
			cp.Roles = append(cp.Roles, r.ID)
			d.roles[r.ID] = r
		}
		d.users[u.Email] = &cp
	}
	return d
}

// adminLinkDirectory holds the account with a custom-named role that carries
// an administrative permission.
func adminLinkDirectory(t *testing.T, u *User) stubLinkDirectory {
	t.Helper()
	return plainLinkDirectory(u, &Role{ID: "role-custom", Name: "helpdesk", Permissions: []string{anyAdministrativePermission(t)}})
}

func anyAdministrativePermission(t *testing.T) string {
	t.Helper()
	const p = "orchestrator:broadcast"
	requireWildcardOnlyAdminPermission(t, p)
	return p
}

// requireWildcardOnlyAdminPermission fails the test unless p is a registered
// permission the built-in User role is not granted: the tests use it as a
// concrete permission Admin holds only through a wildcard grant.
func requireWildcardOnlyAdminPermission(t *testing.T, p string) {
	t.Helper()
	if !qrdbsdk.IsPermissionRegistered(qrdbsdk.Permission(p)) {
		t.Fatalf("%s is not a registered permission", p)
	}
	if qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleUser, qrdbsdk.Permission(p)) {
		t.Fatalf("the built-in User role is granted %s", p)
	}
}

func TestAdministrativePermissions_CoversWildcardAndOwnerMembers(t *testing.T) {
	const broadcast = "orchestrator:broadcast"
	requireWildcardOnlyAdminPermission(t, broadcast)
	admin := administrativePermissions()
	if !isAdministrativePermission(admin, broadcast) {
		t.Errorf("%s is not administrative, want administrative", broadcast)
	}
	mismatches := 0
	for _, p := range qrdbsdk.AllPermissions() {
		if qrdbsdk.PermissionResource(p) == "*" || qrdbsdk.PermissionAction(p) == "*" {
			continue
		}
		userGranted := qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleUser, p)
		if got := isAdministrativePermission(admin, string(p)); got == userGranted {
			t.Errorf("%s: administrative = %v, User granted = %v", p, got, userGranted)
			mismatches++
			if mismatches >= 10 {
				t.Fatal("stopping after 10 mismatches")
			}
		}
	}
}

func testLinkGuard(d stubLinkDirectory, mfa MFAStorage, lister WebAuthnCredentialLister) LinkTargetGuard {
	empty := &stubFactorChecker{}
	return testLinkGuardWithFactors(d, mfa, lister, func() qrdbsdk.ActiveFactorChecker { return empty })
}

// testLinkGuardWithFactors is testLinkGuard with an explicit user-factor
// store resolver.
func testLinkGuardWithFactors(d stubLinkDirectory, mfa MFAStorage, lister WebAuthnCredentialLister, factors func() qrdbsdk.ActiveFactorChecker) LinkTargetGuard {
	return NewLinkTargetGuard(LinkTargetGuardConfig{Users: d, RoleNames: d, Roles: d, MFA: mfa, WebAuthn: lister, Factors: factors, Admins: stubAdminLister{}})
}

// stubFactorChecker stands in for qrdb's user-factor store: active lists the
// users owning an active factor, err fails every read. (pkg/testutil imports
// this package, so its memory store cannot be used here.)
type stubFactorChecker struct {
	active map[uint64]bool
	err    error
}

func (s *stubFactorChecker) HasActiveFactor(_ context.Context, userID uint64) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	return s.active[userID], nil
}

// accountLinkGuard runs the production guard over a directory holding the
// account it is asked about, with the given roles. It serves harnesses that
// create the account after the guard.
type accountLinkGuard struct {
	roles  []*Role
	mfa    MFAStorage
	lister WebAuthnCredentialLister
}

func (g accountLinkGuard) CheckLinkTarget(ctx context.Context, tenantID string, user *User) error {
	return testLinkGuard(plainLinkDirectory(user, g.roles...), g.mfa, g.lister).CheckLinkTarget(ctx, tenantID, user)
}

func adminAccountLinkGuard(t *testing.T) accountLinkGuard {
	t.Helper()
	return accountLinkGuard{
		roles:  []*Role{{ID: "role-custom", Name: "helpdesk", Permissions: []string{anyAdministrativePermission(t)}}},
		mfa:    NewMemoryMFAStorage(),
		lister: stubLinkLister{},
	}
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
	plain := plainLinkDirectory(user)
	ordinary := qrdbsdk.PermissionsForRole(qrdbsdk.PermissionRoleUser)
	if len(ordinary) == 0 {
		t.Fatal("the built-in User role has no permissions")
	}
	ordinaryPerm := string(ordinary[0])
	owner := plainLinkDirectory(user, &Role{ID: "owner-role", Name: "team", Permissions: []string{ordinaryPerm}})
	adminNamed := plainLinkDirectory(user, &Role{ID: "role-admin-like", Name: "admin", Permissions: []string{ordinaryPerm}})
	wildcard := plainLinkDirectory(user, &Role{ID: "role-wild", Name: "ops", Permissions: []string{"kv:*"}})
	wildcardMember := plainLinkDirectory(user, &Role{ID: "role-broadcast", Name: "notify", Permissions: []string{"orchestrator:broadcast"}})
	roleErr := plainLinkDirectory(user, &Role{ID: "role-x", Name: "x"})
	roleErr.roleErr = errors.New("role store down")
	dangling := plainLinkDirectory(user)
	dangling.users[user.Email].Roles = []string{"role-gone"}
	userErr := plainLinkDirectory(user)
	userErr.userErr = errors.New("lookup failed")
	otherID := plainLinkDirectory(&User{ID: 7, TenantID: tenant, Email: user.Email})
	lister := stubLinkLister{}

	cases := []struct {
		name     string
		guard    LinkTargetGuard
		user     *User
		eligible bool
	}{
		{"plain user is eligible", testLinkGuard(plain, NewMemoryMFAStorage(), lister), user, true},
		{"custom-named role with an administrative permission is refused", testLinkGuard(adminLinkDirectory(t, user), NewMemoryMFAStorage(), lister), user, false},
		{"admin-named role without an administrative permission is eligible", testLinkGuard(adminNamed, NewMemoryMFAStorage(), lister), user, true},
		{"wildcard permission is refused", testLinkGuard(wildcard, NewMemoryMFAStorage(), lister), user, false},
		{"role with a concrete permission Admin holds through a wildcard is refused", testLinkGuard(wildcardMember, NewMemoryMFAStorage(), lister), user, false},
		{"tenant owner is refused", testLinkGuard(owner, NewMemoryMFAStorage(), lister), user, false},
		{"role read error is refused", testLinkGuard(roleErr, NewMemoryMFAStorage(), lister), user, false},
		{"unreadable role is refused", testLinkGuard(dangling, NewMemoryMFAStorage(), lister), user, false},
		{"user lookup error is refused", testLinkGuard(userErr, NewMemoryMFAStorage(), lister), user, false},
		{"stored account with another id is refused", testLinkGuard(otherID, NewMemoryMFAStorage(), lister), user, false},
		{"verified TOTP secret is refused", testLinkGuard(plain, mfaWithSecret(t, 42, tenant, true), lister), user, false},
		{"unverified TOTP secret is eligible", testLinkGuard(plain, mfaWithSecret(t, 42, tenant, false), lister), user, true},
		{"GetSecret error is refused", testLinkGuard(plain, failingSecretMFAStorage{MemoryMFAStorage: NewMemoryMFAStorage(), err: errors.New("storage down")}, lister), user, false},
		{"GetSecret not-enrolled is eligible", testLinkGuard(plain, failingSecretMFAStorage{MemoryMFAStorage: NewMemoryMFAStorage(), err: ErrMFANotEnrolled}, lister), user, true},
		{"WebAuthn credential is refused", testLinkGuard(plain, NewMemoryMFAStorage(), stubLinkLister{creds: []WebAuthnCredentialSummary{{ID: "cred-1"}}}), user, false},
		{"lister error is refused", testLinkGuard(plain, NewMemoryMFAStorage(), stubLinkLister{err: errors.New("list failed")}), user, false},
		{"nil lister fails closed", testLinkGuard(plain, NewMemoryMFAStorage(), nil), user, false},
		{"user without email is refused", testLinkGuard(plain, NewMemoryMFAStorage(), lister), &User{ID: 42, TenantID: tenant}, false},
		{"nil user is refused", testLinkGuard(plain, NewMemoryMFAStorage(), lister), nil, false},
		{"nil role reader fails closed", NewLinkTargetGuard(LinkTargetGuardConfig{Users: plain, RoleNames: plain, MFA: NewMemoryMFAStorage(), WebAuthn: lister, Admins: stubAdminLister{}}), user, false},
		{"nil user resolver fails closed", NewLinkTargetGuard(LinkTargetGuardConfig{RoleNames: plain, Roles: plain, MFA: NewMemoryMFAStorage(), WebAuthn: lister, Admins: stubAdminLister{}}), user, false},
		{"nil MFA storage fails closed", testLinkGuard(plain, nil, lister), user, false},
		{"nil admin lister fails closed", withAdminLister(testLinkGuard(plain, NewMemoryMFAStorage(), lister), nil), user, false},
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

type failingBackupMFAStorage struct {
	*MemoryMFAStorage
	err error
}

func (s failingBackupMFAStorage) GetBackupCodes(context.Context, uint64, string) (*BackupCodeSet, error) {
	return nil, s.err
}

func TestLinkTargetGuard_SecondFactors(t *testing.T) {
	ctx := context.Background()
	const tenant = "tenant-acme"
	base := User{ID: 42, TenantID: tenant, Email: "alice@acme.com"}

	withCodes := NewMemoryMFAStorage()
	if err := withCodes.SaveBackupCodes(ctx, &BackupCodeSet{ID: "set-1", UserID: 42, TenantID: tenant, Codes: []BackupCode{{Code: "hashed"}}}); err != nil {
		t.Fatalf("SaveBackupCodes: %v", err)
	}
	piv := base
	piv.CertBindings = []qrdbsdk.CertBinding{{Thumbprint: "ab12"}}
	pivMethod := base
	pivMethod.AuthMethods = []string{AuthMethodPIV}
	mtlsMethod := base
	mtlsMethod.AuthMethods = []string{AuthMethodMTLS}
	webauthnMethod := base
	webauthnMethod.AuthMethods = []string{AuthMethodWebAuthn}

	cases := []struct {
		name   string
		user   User
		mfa    MFAStorage
		lister WebAuthnCredentialLister
		reason string
	}{
		{"certificate binding is refused", piv, NewMemoryMFAStorage(), stubLinkLister{}, linkRefusalCertificate},
		{"PIV login method is refused", pivMethod, NewMemoryMFAStorage(), stubLinkLister{}, linkRefusalCertificate},
		{"mTLS login method is refused", mtlsMethod, NewMemoryMFAStorage(), stubLinkLister{}, linkRefusalCertificate},
		{"recovery codes are refused", base, withCodes, stubLinkLister{}, linkRefusalRecoveryCodes},
		{"recovery code read error is refused", base, failingBackupMFAStorage{MemoryMFAStorage: NewMemoryMFAStorage(), err: errors.New("storage down")}, stubLinkLister{}, linkRefusalRecoveryCodes},
		{"no WebAuthn manager is refused", base, NewMemoryMFAStorage(), nil, linkRefusalWebAuthn},
		{"WebAuthn allowed but not enrolled is eligible", webauthnMethod, NewMemoryMFAStorage(), stubLinkLister{}, ""},
		{"recovery codes not enrolled is eligible", base, failingBackupMFAStorage{MemoryMFAStorage: NewMemoryMFAStorage(), err: ErrMFANotEnrolled}, stubLinkLister{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := tc.user
			err := testLinkGuard(plainLinkDirectory(&u), tc.mfa, tc.lister).CheckLinkTarget(ctx, tenant, &base)
			if tc.reason == "" {
				if err != nil {
					t.Fatalf("CheckLinkTarget = %v, want eligible", err)
				}
				return
			}
			var refusal *linkTargetRefusalError
			if !errors.As(err, &refusal) {
				t.Fatalf("CheckLinkTarget = %v, want a link refusal", err)
			}
			if refusal.Reason != tc.reason {
				t.Fatalf("refusal reason = %q, want %q", refusal.Reason, tc.reason)
			}
		})
	}
}

// TestLinkTargetGuard_UserFactorStore covers factors that live only in qrdb's
// user-factor store (added through the SDK's auth-factor service): an active
// one refuses the link, and a store the guard cannot read refuses it too.
func TestLinkTargetGuard_UserFactorStore(t *testing.T) {
	ctx := context.Background()
	const tenant = "tenant-acme"
	base := User{ID: 42, TenantID: tenant, Email: "alice@acme.com"}

	withFactor := &stubFactorChecker{active: map[uint64]bool{42: true}}
	otherUser := &stubFactorChecker{active: map[uint64]bool{7: true}}
	failing := &stubFactorChecker{err: errors.New("factor store down")}

	cases := []struct {
		name    string
		factors func() qrdbsdk.ActiveFactorChecker
		reason  string
		cause   bool
	}{
		{"active factor in the store is refused", func() qrdbsdk.ActiveFactorChecker { return withFactor }, linkRefusalAuthFactor, false},
		{"factor read error is refused", func() qrdbsdk.ActiveFactorChecker { return failing }, linkRefusalAuthFactor, true},
		{"no factor store resolver is refused", nil, linkRefusalAuthFactor, false},
		{"unresolved factor store is refused", func() qrdbsdk.ActiveFactorChecker { return nil }, linkRefusalAuthFactor, false},
		{"another user's factor is eligible", func() qrdbsdk.ActiveFactorChecker { return otherUser }, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := base
			err := testLinkGuardWithFactors(plainLinkDirectory(&u), NewMemoryMFAStorage(), stubLinkLister{}, tc.factors).CheckLinkTarget(ctx, tenant, &base)
			if tc.reason == "" {
				if err != nil {
					t.Fatalf("CheckLinkTarget = %v, want eligible", err)
				}
				return
			}
			var refusal *linkTargetRefusalError
			if !errors.As(err, &refusal) {
				t.Fatalf("CheckLinkTarget = %v, want a link refusal", err)
			}
			if refusal.Reason != tc.reason {
				t.Fatalf("refusal reason = %q, want %q", refusal.Reason, tc.reason)
			}
			if tc.cause && refusal.Cause == nil {
				t.Fatalf("refusal has no cause, want the read error")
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
		Lifecycle: LifecycleActive,
		ID:        "alice",
		Email:     "alice@acme.com",
		Username:  "alice",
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
		h, user := newLinkByEmailHarness(t, accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}})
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
		{"admin is refused", func(t *testing.T, _ *User) LinkTargetGuard {
			return adminAccountLinkGuard(t)
		}},
		{"TOTP user is refused", func(t *testing.T, u *User) LinkTargetGuard {
			return accountLinkGuard{mfa: mfaWithSecret(t, u.ID, u.TenantID, true), lister: stubLinkLister{}}
		}},
		{"WebAuthn user is refused", func(*testing.T, *User) LinkTargetGuard {
			return accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{creds: []WebAuthnCredentialSummary{{ID: "cred-1"}}}}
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
		h, _ := newLinkByEmailHarness(t, accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}})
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
		Lifecycle: LifecycleActive,
		ID:        "user-guard",
		Email:     "u@example.com",
		Username:  "uguard",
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
		m.linkGuard = adminAccountLinkGuard(t)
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

	t.Run("verified email of another address is refused", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, `{"sub":"ext-guard","email":"other@example.com","email_verified":true}`, []string{"example.com"})
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		if !isLinkTargetIneligible(err) {
			t.Fatalf("LinkAccount err = %v, want ErrLinkTargetIneligible", err)
		}
		assertNoLinkAccount(t, m, u)
	})

	t.Run("local part differing only in case is refused", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, `{"sub":"ext-guard","email":"U@example.com","email_verified":true}`, []string{"example.com"})
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		if !isLinkTargetIneligible(err) {
			t.Fatalf("LinkAccount err = %v, want ErrLinkTargetIneligible", err)
		}
		assertNoLinkAccount(t, m, u)
	})

	t.Run("same address with a differently cased domain is linked", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, `{"sub":"ext-guard","email":"u@EXAMPLE.com","email_verified":true}`, []string{"example.com"})
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err != nil {
			t.Fatalf("LinkAccount: %v", err)
		}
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

func TestSameLinkEmail(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"u@example.com", "u@example.com", true},
		{"u@example.com", "u@EXAMPLE.COM", true},
		{"u@bücher.example", "u@xn--bcher-kva.example", true},
		{"u@BÜCHER.example", "u@xn--bcher-kva.example", true},
		{"u@example.com", "U@example.com", false},
		{"u@example.com", "v@example.com", false},
		{"u@example.com", "u@sub.example.com", false},
		{"u@example.com", "u@", false},
		{"@example.com", "@example.com", false},
		{"", "", false},
	}
	for _, tc := range cases {
		if got := sameLinkEmail(tc.a, tc.b); got != tc.want {
			t.Errorf("sameLinkEmail(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestEmailDomainAllowed_Normalised(t *testing.T) {
	cases := []struct {
		name    string
		allowed []string
		email   string
		want    bool
	}{
		{"exact", []string{"example.com"}, "u@example.com", true},
		{"case", []string{"Example.COM"}, "u@eXample.com", true},
		{"unicode list, punycode email", []string{"bücher.example"}, "u@xn--bcher-kva.example", true},
		{"punycode list, unicode email", []string{"xn--bcher-kva.example"}, "u@bücher.example", true},
		{"unicode case", []string{"BÜCHER.example"}, "u@bücher.example", true},
		{"padded entry", []string{"  example.com "}, "u@example.com", true},
		{"sub-domain is not allowed", []string{"example.com"}, "u@sub.example.com", false},
		{"parent is not allowed", []string{"sub.example.com"}, "u@example.com", false},
		{"suffix lookalike", []string{"example.com"}, "u@badexample.com", false},
		{"no domain", []string{"example.com"}, "u", false},
		{"blank entry matches nothing", []string{" "}, "u@example.com", false},
		{"empty email domain", []string{"example.com"}, "u@", false},
		{"invalid email domain", []string{"example.com"}, "u@exa mple.com", false},
		{"invalid list entry matches nothing", []string{"exa mple.com"}, "u@example.com", false},
	}
	if got := asciiLower("MiXed.Example-1"); got != "mixed.example-1" {
		t.Errorf("asciiLower = %q, want %q", got, "mixed.example-1")
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := emailDomainAllowed(tc.allowed, tc.email); got != tc.want {
				t.Fatalf("emailDomainAllowed(%q, %q) = %v, want %v", tc.allowed, tc.email, got, tc.want)
			}
		})
	}
}

// captureLinkAudit replaces the manager's audit logger with one the test reads.
func captureLinkAudit(m *DefaultFederationManager) *federationTestAuditLogger {
	l := newFederationTestAuditLogger()
	m.auditLogger = l
	return l
}

// linkEvents returns the federation_link events written so far.
func linkEvents(l *federationTestAuditLogger) []*AuditEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []*AuditEvent
	for _, e := range l.events {
		if e.Action == "federation_link" {
			out = append(out, e)
		}
	}
	return out
}

// assertOneLinkEvent checks exactly one link event was written, with the
// outcome, refusal reason (empty for a success), account and subject given.
func assertOneLinkEvent(t *testing.T, l *federationTestAuditLogger, outcome AuditOutcome, reason string, user *User, subject string) {
	t.Helper()
	events := linkEvents(l)
	if len(events) != 1 {
		t.Fatalf("link audit events = %d, want 1", len(events))
	}
	e := events[0]
	if e.Outcome != outcome {
		t.Fatalf("outcome = %v, want %v", e.Outcome, outcome)
	}
	if reason != "" && e.Details["reason"] != reason {
		t.Fatalf("reason = %v, want %q", e.Details["reason"], reason)
	}
	if e.Actor == nil || e.Actor.UserID != strconv.FormatUint(user.ID, 10) {
		t.Fatalf("actor = %+v, want user %d", e.Actor, user.ID)
	}
	if e.Details["external_subject"] != subject {
		t.Fatalf("external_subject = %v, want %q", e.Details["external_subject"], subject)
	}
}

// TestLinkAccount_PreResolutionRefusalAudited: a link refused because the user
// or the provider cannot be resolved is still audited, naming the requested
// IDs and never the external token.
func TestLinkAccount_PreResolutionRefusalAudited(t *testing.T) {
	ctx := context.Background()
	const token = "secret-external-token-xyz"

	assertNoToken := func(t *testing.T, e *AuditEvent) {
		t.Helper()
		for k, v := range e.Details {
			if strings.Contains(fmt.Sprint(v), token) {
				t.Fatalf("audit detail %q carries the external token", k)
			}
		}
	}
	oneFailure := func(t *testing.T, l *federationTestAuditLogger, reason string) *AuditEvent {
		t.Helper()
		events := linkEvents(l)
		if len(events) != 1 {
			t.Fatalf("link audit events = %d, want 1", len(events))
		}
		e := events[0]
		if e.Outcome != AuditOutcomeFailure {
			t.Fatalf("outcome = %v, want failure", e.Outcome)
		}
		if e.Details["reason"] != reason {
			t.Fatalf("reason = %v, want %q", e.Details["reason"], reason)
		}
		assertNoToken(t, e)
		return e
	}

	t.Run("unknown user", func(t *testing.T) {
		m, p, _ := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		l := captureLinkAudit(m)
		err := m.LinkAccount(ctx, 987654321, "tenant1", p.ID, token)
		if !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("error = %v, want ErrUserNotFound", err)
		}
		e := oneFailure(t, l, linkRefusalUserNotFound)
		if e.Details["requested_user_id"] != "987654321" {
			t.Fatalf("requested_user_id = %v", e.Details["requested_user_id"])
		}
		if e.Actor != nil {
			t.Fatalf("actor = %+v, want none for an unresolved user", e.Actor)
		}
	})

	t.Run("unknown provider", func(t *testing.T) {
		m, _, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		l := captureLinkAudit(m)
		err := m.LinkAccount(ctx, u.ID, "tenant1", "no-such-provider", token)
		if !errors.Is(err, ErrProviderNotFound) {
			t.Fatalf("error = %v, want ErrProviderNotFound", err)
		}
		e := oneFailure(t, l, linkRefusalProviderUnavailable)
		if e.Details["provider_id"] != "no-such-provider" {
			t.Fatalf("provider_id = %v", e.Details["provider_id"])
		}
		if e.Actor == nil || e.Actor.UserID != strconv.FormatUint(u.ID, 10) {
			t.Fatalf("actor = %+v, want user %d", e.Actor, u.ID)
		}
	})
}

// allowOnceLinkGuard allows its first CheckLinkTarget call and refuses every
// later one, as if the account became administrative after the first check.
type allowOnceLinkGuard struct {
	mu    sync.Mutex
	calls int
}

func (g *allowOnceLinkGuard) CheckLinkTarget(context.Context, string, *User) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	if g.calls == 1 {
		return nil
	}
	return &linkTargetRefusalError{Reason: linkRefusalAdministrator}
}

// failingDeleteLinkStorage fails every DeleteLink.
type failingDeleteLinkStorage struct{ FederationStorage }

func (failingDeleteLinkStorage) DeleteLink(context.Context, string) error {
	return errors.New("link store down")
}

// TestLink_EligibilityChangedAfterGuardRollsBack: an account that becomes
// ineligible between the guard check and the link write is not left linked.
func TestLink_EligibilityChangedAfterGuardRollsBack(t *testing.T) {
	ctx := context.Background()

	assertRefusedOnly := func(t *testing.T, l *federationTestAuditLogger) {
		t.Helper()
		events := linkEvents(l)
		if len(events) != 1 {
			t.Fatalf("link audit events = %d, want 1", len(events))
		}
		if events[0].Outcome != AuditOutcomeFailure {
			t.Fatalf("outcome = %v, want failure", events[0].Outcome)
		}
		if events[0].Details["reason"] != linkRefusalAdministrator {
			t.Fatalf("reason = %v, want %q", events[0].Details["reason"], linkRefusalAdministrator)
		}
	}

	t.Run("LinkAccount", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		m.linkGuard = &allowOnceLinkGuard{}
		l := captureLinkAudit(m)
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		if !errors.Is(err, ErrLinkTargetIneligible) {
			t.Fatalf("error = %v, want ErrLinkTargetIneligible", err)
		}
		assertNoLinkAccount(t, m, u)
		assertRefusedOnly(t, l)
	})

	t.Run("callback", func(t *testing.T) {
		h, user := newLinkByEmailHarness(t, &allowOnceLinkGuard{})
		l := captureLinkAudit(h.manager)
		res, err := runLinkByEmailLogin(t, h)
		if !errors.Is(err, ErrLinkTargetIneligible) {
			t.Fatalf("error = %v, want ErrLinkTargetIneligible", err)
		}
		assertNoLinkByEmail(t, h, user, res)
		assertRefusedOnly(t, l)
	})

	t.Run("failed delete is named", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		m.linkGuard = &allowOnceLinkGuard{}
		m.linkStorage = failingDeleteLinkStorage{m.linkStorage}
		l := captureLinkAudit(m)
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		if !errors.Is(err, ErrLinkTargetIneligible) {
			t.Fatalf("error = %v, want ErrLinkTargetIneligible", err)
		}
		if !strings.Contains(err.Error(), "failed to delete identity link") {
			t.Fatalf("error %q does not name the failed delete", err)
		}
		assertRefusedOnly(t, l)
	})
}

func TestLinkAudit_LinkAccount(t *testing.T) {
	ctx := context.Background()

	t.Run("success names the account and subject", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		l := captureLinkAudit(m)
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err != nil {
			t.Fatalf("LinkAccount: %v", err)
		}
		assertOneLinkEvent(t, l, AuditOutcomeSuccess, "", u, "ext-guard")
	})

	t.Run("linking disabled records the reason", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		p.AllowLinking = false
		if err := m.providerStorage.UpdateProvider(ctx, p); err != nil {
			t.Fatalf("UpdateProvider: %v", err)
		}
		l := captureLinkAudit(m)
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err == nil {
			t.Fatal("LinkAccount = nil, want refusal")
		}
		assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalDisabled, u, "")
	})

	claimRefusals := []struct {
		name   string
		claims string
		reason string
	}{
		{"unreadable claims", `not json`, linkRefusalClaims},
		{"missing subject", `{"email":"u@example.com","email_verified":true}`, linkRefusalMissingSubject},
	}
	for _, tc := range claimRefusals {
		t.Run(tc.name+" records the reason", func(t *testing.T) {
			m, p, u := newLinkAccountFixture(t, tc.claims, []string{"example.com"})
			l := captureLinkAudit(m)
			if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err == nil {
				t.Fatal("LinkAccount = nil, want refusal")
			}
			assertOneLinkEvent(t, l, AuditOutcomeFailure, tc.reason, u, "")
		})
	}

	refusals := []struct {
		name   string
		claims string
		domain string
		admin  bool
		reason string
	}{
		{"unverified email", `{"sub":"ext-guard","email":"u@example.com","email_verified":false}`, "example.com", false, linkRefusalUnverified},
		{"missing email", `{"sub":"ext-guard"}`, "example.com", false, linkRefusalMissingEmail},
		{"email mismatch", `{"sub":"ext-guard","email":"v@example.com","email_verified":true}`, "example.com", false, linkRefusalEmailMismatch},
		{"domain not allowed", verifiedLinkClaims, "corp.example", false, linkRefusalDomain},
		{"administrative account", verifiedLinkClaims, "example.com", true, linkRefusalAdministrator},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			m, p, u := newLinkAccountFixture(t, tc.claims, []string{tc.domain})
			if tc.admin {
				m.linkGuard = adminAccountLinkGuard(t)
			}
			l := captureLinkAudit(m)
			if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err == nil {
				t.Fatal("LinkAccount = nil, want refusal")
			}
			assertOneLinkEvent(t, l, AuditOutcomeFailure, tc.reason, u, "ext-guard")
		})
	}
}

// failingCreateLinkStorage is a federation store whose link writes fail.
type failingCreateLinkStorage struct{ FederationStorage }

func (failingCreateLinkStorage) CreateLink(context.Context, *FederatedIdentity) error {
	return errors.New("link store down")
}

// storedProviderStorage serves one fixed provider record, as read from a
// store that holds it unvalidated.
type storedProviderStorage struct {
	ProviderStorage
	provider *ExternalProvider
}

func (s storedProviderStorage) GetProvider(context.Context, string, string) (*ExternalProvider, error) {
	return s.provider, nil
}

func TestLinkAudit_LinkAccountStoredStateRefusals(t *testing.T) {
	ctx := context.Background()

	t.Run("stored provider without domains records the reason", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		// A record stored before the domain list was required.
		p.AllowedEmailDomains = nil
		m.providerStorage = storedProviderStorage{ProviderStorage: m.providerStorage, provider: p}
		l := captureLinkAudit(m)
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); !isEmailDomainNotAllowed(err) {
			t.Fatalf("LinkAccount err = %v, want ErrEmailDomainNotAllowed", err)
		}
		assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalDomain, u, "")
		assertNoLinkAccount(t, m, u)
	})

	t.Run("subject already linked to the account records the reason", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err != nil {
			t.Fatalf("first LinkAccount: %v", err)
		}
		l := captureLinkAudit(m)
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); !errors.Is(err, ErrFederatedIdentityAlreadyLinked) {
			t.Fatalf("LinkAccount err = %v, want ErrFederatedIdentityAlreadyLinked", err)
		}
		assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalAlreadyLinked, u, "ext-guard")
	})

	t.Run("account already linked to the provider records the reason", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		now := time.Now()
		if err := m.linkStorage.CreateLink(ctx, &FederatedIdentity{
			ID: "link-other", UserID: u.ID, TenantID: "tenant1", ProviderID: p.ID,
			ExternalID: "ext-other", Created: now, Updated: now, LastLogin: now,
		}); err != nil {
			t.Fatalf("CreateLink: %v", err)
		}
		l := captureLinkAudit(m)
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); !errors.Is(err, ErrFederatedIdentityAlreadyLinked) {
			t.Fatalf("LinkAccount err = %v, want ErrFederatedIdentityAlreadyLinked", err)
		}
		assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalAlreadyLinked, u, "ext-guard")
	})

	t.Run("failed link write records the reason", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t, verifiedLinkClaims, []string{"example.com"})
		m.linkStorage = failingCreateLinkStorage{m.linkStorage}
		l := captureLinkAudit(m)
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err == nil {
			t.Fatal("LinkAccount = nil, want refusal")
		}
		assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalLinkWrite, u, "ext-guard")
	})
}

func TestLinkAudit_LoginLink(t *testing.T) {
	t.Run("success names the account and subject", func(t *testing.T) {
		h, user := newLinkByEmailHarness(t, accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}})
		l := captureLinkAudit(h.manager)
		if _, err := runLinkByEmailLogin(t, h); err != nil {
			t.Fatalf("HandleCallback: %v", err)
		}
		assertOneLinkEvent(t, l, AuditOutcomeSuccess, "", user, "idp|user-1")
	})
	t.Run("refusal records the reason", func(t *testing.T) {
		h, user := newLinkByEmailHarness(t, nil)
		h.manager.linkGuard = accountLinkGuard{mfa: mfaWithSecret(t, user.ID, user.TenantID, true), lister: stubLinkLister{}}
		l := captureLinkAudit(h.manager)
		if _, err := runLinkByEmailLogin(t, h); err == nil {
			t.Fatal("HandleCallback = nil, want refusal")
		}
		assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalTOTP, user, "idp|user-1")
	})

	// Refusals before a link target is resolved name no account.
	assertAnonymousRefusal := func(t *testing.T, l *federationTestAuditLogger, reason string) {
		t.Helper()
		events := linkEvents(l)
		if len(events) != 1 {
			t.Fatalf("link audit events = %d, want 1", len(events))
		}
		e := events[0]
		if e.Outcome != AuditOutcomeFailure {
			t.Fatalf("outcome = %v, want failure", e.Outcome)
		}
		if e.Details["reason"] != reason {
			t.Fatalf("reason = %v, want %q", e.Details["reason"], reason)
		}
		if e.Details["external_subject"] != "idp|user-1" {
			t.Fatalf("external_subject = %v, want idp|user-1", e.Details["external_subject"])
		}
		if e.Actor != nil {
			t.Fatalf("actor = %+v, want none", e.Actor)
		}
	}
	t.Run("disallowed domain records the reason", func(t *testing.T) {
		h, _ := newLinkByEmailHarness(t, accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}})
		h.provider.AllowedEmailDomains = []string{"other.example"}
		mustUpdateProvider(t, h)
		l := captureLinkAudit(h.manager)
		if _, err := runLinkByEmailLogin(t, h); err == nil {
			t.Fatal("HandleCallback = nil, want refusal")
		}
		assertAnonymousRefusal(t, l, linkRefusalDomain)
	})
	t.Run("unverified email records the reason", func(t *testing.T) {
		h, _ := newLinkByEmailHarness(t, accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}})
		l := captureLinkAudit(h.manager)
		stateToken, nonce := h.begin(t)
		h.idp.idTokenFn = func(issuer string) string {
			return h.idp.signedIDToken(issuer, nonce, func(c jwt.MapClaims) { c["email_verified"] = false })
		}
		if _, err := h.manager.HandleCallback(h.ctx, stateToken, "auth-code"); err == nil {
			t.Fatal("HandleCallback = nil, want refusal")
		}
		assertAnonymousRefusal(t, l, linkRefusalUnverified)
	})
}

func TestLinkAudit_LoginLinkWriteAndProvisionOnly(t *testing.T) {
	t.Run("failed link write records the reason", func(t *testing.T) {
		h, user := newLinkByEmailHarness(t, accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}})
		h.manager.linkStorage = failingCreateLinkStorage{h.manager.linkStorage}
		l := captureLinkAudit(h.manager)
		rolesBefore := userRoleIDList(t, h, user)
		if _, err := runLinkByEmailLogin(t, h); err == nil {
			t.Fatal("HandleCallback = nil, want refusal")
		}
		assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalLinkWrite, user, "idp|user-1")
		if got := userRoleIDList(t, h, user); strings.Join(got, ",") != strings.Join(rolesBefore, ",") {
			t.Fatalf("roles after a refused link = %v, want %v", got, rolesBefore)
		}
	})
	t.Run("provision-only provider refuses an unverified email without a link event", func(t *testing.T) {
		h, _ := newLinkByEmailHarness(t, accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}})
		h.provider.AllowLinking = false
		h.provider.AutoProvision = true
		mustUpdateProvider(t, h)
		l := captureLinkAudit(h.manager)
		stateToken, nonce := h.begin(t)
		h.idp.idTokenFn = func(issuer string) string {
			return h.idp.signedIDToken(issuer, nonce, func(c jwt.MapClaims) { c["email_verified"] = false })
		}
		_, err := h.manager.HandleCallback(h.ctx, stateToken, "auth-code")
		var e *EmailNotVerifiedError
		if !errors.As(err, &e) {
			t.Fatalf("HandleCallback err = %v, want ErrEmailNotVerified", err)
		}
		if events := linkEvents(l); len(events) != 0 {
			t.Fatalf("link audit events = %d, want 0", len(events))
		}
	})
}

// userRoleIDList returns the user's role IDs, sorted.
func userRoleIDList(t *testing.T, h *callbackHarness, user *User) []string {
	t.Helper()
	ids, err := h.manager.userRoleIDs(h.ctx, h.provider.TenantID, user.ID)
	if err != nil {
		t.Fatalf("read roles: %v", err)
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// failNthUpdateUserStorage fails only the failOn-th UpdateUser call.
type failNthUpdateUserStorage struct {
	UserStorage
	mu     sync.Mutex
	calls  int
	failOn int
}

func (s *failNthUpdateUserStorage) UpdateUser(ctx context.Context, user *User) error {
	s.mu.Lock()
	s.calls++
	fail := s.calls == s.failOn
	s.mu.Unlock()
	if fail {
		return errors.New("user store down")
	}
	return s.UserStorage.UpdateUser(ctx, user)
}

// TestCallback_RoleSyncFailureRestoresRoles: a claim-mapped sync that fails
// part-way leaves the account with its roles from before the login and
// without the link.
func TestCallback_RoleSyncFailureRestoresRoles(t *testing.T) {
	h := newCallbackHarness(t, []GroupRoleMapping{{Group: "engineers", RoleID: "role-b"}}, nil)
	roleA, err := h.identityStore.CreateRole(h.ctx, h.provider.TenantID, CreateRoleOptions{ID: "role-a", Name: "role-a"})
	if err != nil {
		t.Fatalf("create role-a: %v", err)
	}
	h.manager.linkGuard = accountLinkGuard{roles: []*Role{roleA}, mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}}
	user, err := h.identityStore.CreateUser(h.ctx, h.provider.TenantID, CreateUserOptions{
		Lifecycle: LifecycleActive,
		ID:        "alice",
		Email:     "alice@acme.com",
		Username:  "alice",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := h.identityStore.AssignRole(h.ctx, h.provider.TenantID, user.ID, "role-a"); err != nil {
		t.Fatalf("assign role-a: %v", err)
	}
	l := captureLinkAudit(h.manager)

	// Revoking role-a succeeds; assigning role-b fails.
	h.identityStore.userStorage = &failNthUpdateUserStorage{UserStorage: h.identityStore.userStorage, failOn: 2}

	stateToken, nonce := h.begin(t)
	h.idp.idTokenFn = func(issuer string) string {
		return h.idp.signedIDToken(issuer, nonce, func(c jwt.MapClaims) { c["groups"] = []string{"engineers"} })
	}
	res, err := h.manager.HandleCallback(h.ctx, stateToken, "auth-code")
	if err == nil {
		t.Fatal("HandleCallback = nil, want the role sync error")
	}
	assertNoLinkByEmail(t, h, user, res)
	if got := userRoleIDList(t, h, user); strings.Join(got, ",") != "role-a" {
		t.Fatalf("roles after a failed sync = %v, want [role-a]", got)
	}
	assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalRoleSync, user, "idp|user-1")
}

func TestLoginLink_RoleSyncCannotGrantAdministrativePermission(t *testing.T) {
	h := newCallbackHarness(t, nil, []string{"role-escalate"})
	perms := []string{anyAdministrativePermission(t)}
	if _, err := h.identityStore.UpdateRole(h.ctx, h.provider.TenantID, "role-escalate", UpdateRoleOptions{Permissions: &perms}); err != nil {
		t.Fatalf("UpdateRole: %v", err)
	}
	h.manager.linkGuard = accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}}
	user, err := h.identityStore.CreateUser(h.ctx, h.provider.TenantID, CreateUserOptions{
		Lifecycle: LifecycleActive,
		ID:        "alice",
		Email:     "alice@acme.com",
		Username:  "alice",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	l := captureLinkAudit(h.manager)

	res, err := runLinkByEmailLogin(t, h)
	if !isLinkTargetIneligible(err) {
		t.Fatalf("HandleCallback err = %v, want ErrLinkTargetIneligible", err)
	}
	assertNoLinkByEmail(t, h, user, res)
	roles, err := h.identityStore.GetUserRoles(h.ctx, h.provider.TenantID, user.ID)
	if err != nil {
		t.Fatalf("GetUserRoles: %v", err)
	}
	for _, r := range roles {
		if r.ID == "role-escalate" {
			t.Fatal("the refused login still assigned the administrative role")
		}
	}
	assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalAdminRoleGrant, user, "idp|user-1")
}

// failingRoleNames is a role-name resolver whose every lookup fails.
type failingRoleNames struct{ err error }

func (f failingRoleNames) GetRoleByName(context.Context, string, string) (*qrdbsdk.Role, error) {
	return nil, f.err
}

func TestLinkTargetRefusalError_ReasonAndCause(t *testing.T) {
	cause := errors.New("role store down")
	err := &linkTargetRefusalError{Reason: linkRefusalOwner, Cause: cause}
	if got := err.Error(); got != "iam: account linking denied: "+linkRefusalOwner {
		t.Errorf("Error() = %q", got)
	}
	if !errors.Is(err, cause) {
		t.Error("the refusal does not unwrap to its cause")
	}
}

func TestLinkTargetGuard_PrivilegeLookupFailures(t *testing.T) {
	ctx := context.Background()
	const tenant = "tenant-acme"
	user := &User{ID: 42, TenantID: tenant, Email: "alice@acme.com", Roles: []string{"role-nil"}}
	nilRole := plainLinkDirectory(user)
	nilRole.roles["role-nil"] = nil
	// The stored account holds a role: the owner-role lookup only runs for an
	// account that holds one, since an account with no roles cannot be the owner.
	plain := plainLinkDirectory(&User{ID: 42, TenantID: tenant, Email: user.Email}, &Role{ID: "role-member", TenantID: tenant})
	empty := &stubFactorChecker{}
	factors := func() qrdbsdk.ActiveFactorChecker { return empty }

	cases := []struct {
		name  string
		guard LinkTargetGuard
	}{
		{"a role read as nil is refused", testLinkGuard(nilRole, NewMemoryMFAStorage(), stubLinkLister{})},
		{"an owner-role lookup error is refused", NewLinkTargetGuard(LinkTargetGuardConfig{
			Users: plain, RoleNames: failingRoleNames{err: errors.New("lookup failed")}, Roles: plain,
			MFA: NewMemoryMFAStorage(), WebAuthn: stubLinkLister{}, Factors: factors, Admins: stubAdminLister{},
		})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.guard.CheckLinkTarget(ctx, tenant, user)
			if err == nil {
				t.Fatal("CheckLinkTarget = nil, want refusal")
			}
			if !isLinkRefusal(err) {
				t.Fatalf("CheckLinkTarget = %T, want a link refusal", err)
			}
		})
	}
}

func TestExpandPermissionGrant(t *testing.T) {
	registered := []qrdbsdk.Permission{"kv:get", "kv:put", "keys:get", "kv:*"}
	cases := []struct {
		grant string
		want  []string
	}{
		{"kv:get", []string{"kv:get"}},
		{"kv:*", []string{"kv:get", "kv:put"}},
		{"*:get", []string{"kv:get", "keys:get"}},
		{"*:*", []string{"kv:get", "kv:put", "keys:get"}},
		{"nope:*", nil},
	}
	for _, tc := range cases {
		got := expandPermissionGrant(tc.grant, registered)
		if fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("expandPermissionGrant(%q) = %v, want %v", tc.grant, got, tc.want)
		}
	}
}

func TestCheckLinkRoleSync_RefusesUnreadableRoles(t *testing.T) {
	h := newCallbackHarness(t, nil, nil)
	user := &User{ID: 42, TenantID: h.provider.TenantID, Email: "alice@acme.com"}
	missing := &RoleResolution{RoleIDs: []string{"role-missing"}}

	if err := h.manager.checkLinkRoleSync(h.ctx, h.provider, h.provider.TenantID, "idp|user-1", user, nil, "test"); err != nil {
		t.Fatalf("no role resolution: err = %v, want nil", err)
	}
	if err := h.manager.checkLinkRoleSync(h.ctx, h.provider, h.provider.TenantID, "idp|user-1", user, missing, "test"); !isLinkTargetIneligible(err) {
		t.Fatalf("missing role: err = %v, want ErrLinkTargetIneligible", err)
	}
	h.manager.identityStore = nil
	if err := h.manager.checkLinkRoleSync(h.ctx, h.provider, h.provider.TenantID, "idp|user-1", user, missing, "test"); !isLinkTargetIneligible(err) {
		t.Fatalf("no identity store: err = %v, want ErrLinkTargetIneligible", err)
	}
}

// TestFederationCache_SameProviderIDTwoTenants proves the OAuth config and ID
// token validator caches are tenant-scoped: two tenants each own a provider
// with ID "okta" backed by different IdPs, and neither tenant's cached entry
// can serve the other.
func TestFederationCache_SameProviderIDTwoTenants(t *testing.T) {
	now := time.Now()
	clientID := "acme-client"
	idpA := newOIDCMockIdP(t, clientID, now)
	idpB := newOIDCMockIdP(t, clientID, now)

	manager, providerStorage, _, _, _, _ := setupTestFederationManager(t)
	manager.httpClient = idpA.srv.Client()
	manager.now = func() time.Time { return now }
	ctx := context.Background()

	newProvider := func(tenantID string, idp *oidcMockIdP) *ExternalProvider {
		p := &ExternalProvider{
			ID:           "okta",
			TenantID:     tenantID,
			Name:         "okta",
			Type:         ProviderTypeOIDC,
			Enabled:      true,
			ClientID:     clientID,
			ClientSecret: "secret",
			IssuerURL:    idp.issuer(),
			AuthURL:      idp.issuer() + "/authorize",
			TokenURL:     idp.issuer() + "/token",
			JWKSURL:      idp.issuer() + "/jwks",
			Scopes:       []string{"openid", "email"},
			ClaimMappings: &ClaimMappings{
				Subject: "sub",
				Email:   "email",
			},
		}
		p.ApplyDefaults()
		if err := providerStorage.CreateProvider(ctx, p); err != nil {
			t.Fatalf("create provider %s: %v", tenantID, err)
		}
		return p
	}
	provA := newProvider("tenant-a", idpA)
	provB := newProvider("tenant-b", idpB)

	// Tenant A's entries are cached first.
	cfgA, err := manager.getOAuthConfig(ctx, provA)
	if err != nil {
		t.Fatalf("config A: %v", err)
	}
	validatorA, err := manager.idTokenValidator(ctx, provA)
	if err != nil {
		t.Fatalf("validator A: %v", err)
	}
	if _, err := validatorA.Validate(ctx, idpA.signedIDToken(idpA.issuer(), "n", nil)); err != nil {
		t.Fatalf("A's validator must accept A's token: %v", err)
	}

	// Tenant B resolves its own issuer, not tenant A's cached one.
	cfgB, err := manager.getOAuthConfig(ctx, provB)
	if err != nil {
		t.Fatalf("config B: %v", err)
	}
	if cfgB.Endpoint.AuthURL != idpB.issuer()+"/authorize" || cfgB == cfgA {
		t.Fatalf("tenant B got tenant A's OAuth config: %q", cfgB.Endpoint.AuthURL)
	}
	validatorB, err := manager.idTokenValidator(ctx, provB)
	if err != nil {
		t.Fatalf("validator B: %v", err)
	}
	if validatorB == validatorA {
		t.Fatal("tenant B got tenant A's ID token validator")
	}
	if _, err := validatorB.Validate(ctx, idpA.signedIDToken(idpA.issuer(), "n", nil)); err == nil {
		t.Fatal("tenant B's validator accepted a token from tenant A's IdP")
	}
	if _, err := validatorB.Validate(ctx, idpB.signedIDToken(idpB.issuer(), "n", nil)); err != nil {
		t.Fatalf("B's validator must accept B's token: %v", err)
	}

	// Updating tenant A's provider drops only tenant A's entries.
	updated := *provA
	updated.Scopes = []string{"openid", "email", "profile"}
	if err := manager.UpdateProvider(ctx, withReadVersion(t, manager, &updated)); err != nil {
		t.Fatalf("update A: %v", err)
	}
	cachedA, validatorCachedA := cachedForProvider(manager, "tenant-a", "okta")
	keyB := providerCacheKey(provB)
	manager.clientCacheMu.RLock()
	_, cachedB := manager.clientCache[keyB]
	manager.clientCacheMu.RUnlock()
	manager.idTokenValidatorsMu.RLock()
	keptB := manager.idTokenValidators[keyB]
	manager.idTokenValidatorsMu.RUnlock()
	if cachedA || validatorCachedA {
		t.Fatal("updating tenant A's provider must drop tenant A's cache entries")
	}
	if !cachedB || keptB == nil || keptB.validator != validatorB {
		t.Fatal("updating tenant A's provider dropped tenant B's cache entries")
	}
}

// TestIDTokenValidator_RebuildsOnTrustChange covers a provider whose issuer
// changed on another node: the cached validator must not keep trusting the
// old issuer's keys.
func TestIDTokenValidator_RebuildsOnTrustChange(t *testing.T) {
	now := time.Now()
	clientID := "acme-client"
	idpA := newOIDCMockIdP(t, clientID, now)
	idpB := newOIDCMockIdP(t, clientID, now)

	manager, _, _, _, _, _ := setupTestFederationManager(t)
	manager.httpClient = idpA.srv.Client()
	manager.now = func() time.Time { return now }
	ctx := context.Background()

	withIdP := func(idp *oidcMockIdP) *ExternalProvider {
		p := &ExternalProvider{
			ID:           "okta",
			TenantID:     "tenant-a",
			Name:         "okta",
			Type:         ProviderTypeOIDC,
			Enabled:      true,
			ClientID:     clientID,
			ClientSecret: "secret",
			IssuerURL:    idp.issuer(),
			AuthURL:      idp.issuer() + "/authorize",
			TokenURL:     idp.issuer() + "/token",
			JWKSURL:      idp.issuer() + "/jwks",
			Scopes:       []string{"openid", "email"},
		}
		p.ApplyDefaults()
		return p
	}

	validatorA, err := manager.idTokenValidator(ctx, withIdP(idpA))
	if err != nil {
		t.Fatalf("validator A: %v", err)
	}
	if _, err := validatorA.Validate(ctx, idpA.signedIDToken(idpA.issuer(), "n", nil)); err != nil {
		t.Fatalf("A's validator must accept A's token: %v", err)
	}

	// Same tenant and provider ID, new issuer, no invalidation.
	provB := withIdP(idpB)
	validatorB, err := manager.idTokenValidator(ctx, provB)
	if err != nil {
		t.Fatalf("validator B: %v", err)
	}
	if validatorB == validatorA {
		t.Fatal("the validator was not rebuilt after the issuer changed")
	}
	if _, err := validatorB.Validate(ctx, idpB.signedIDToken(idpB.issuer(), "n", nil)); err != nil {
		t.Fatalf("rebuilt validator must accept B's token: %v", err)
	}
	if _, err := validatorB.Validate(ctx, idpA.signedIDToken(idpA.issuer(), "n", nil)); err == nil {
		t.Fatal("rebuilt validator accepted a token from the old issuer")
	}

	again, err := manager.idTokenValidator(ctx, withIdP(idpB))
	if err != nil {
		t.Fatalf("validator B again: %v", err)
	}
	if again != validatorB {
		t.Fatal("validator was rebuilt although the trust configuration did not change")
	}
}

// TestLink_MappedEmailMustMatchVerifiedEmail proves email_verified, which
// vouches only for the standard email claim, never vouches for a different
// address the provider maps as the link email.
func TestLink_MappedEmailMustMatchVerifiedEmail(t *testing.T) {
	ctx := context.Background()
	mapUPN := func(t *testing.T, m *DefaultFederationManager, p *ExternalProvider) {
		t.Helper()
		p.ClaimMappings.Email = "upn"
		if err := m.providerStorage.UpdateProvider(ctx, p); err != nil {
			t.Fatalf("UpdateProvider: %v", err)
		}
	}

	t.Run("LinkAccount refuses a mapped address the IdP did not verify", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t,
			`{"sub":"ext-guard","upn":"u@example.com","email":"bob@example.com","email_verified":true}`,
			[]string{"example.com"})
		mapUPN(t, m, p)
		l := captureLinkAudit(m)
		err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token")
		var e *EmailNotVerifiedError
		if !errors.As(err, &e) {
			t.Fatalf("LinkAccount err = %v, want ErrEmailNotVerified", err)
		}
		assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalUnverified, u, "ext-guard")
		assertNoLinkAccount(t, m, u)
	})

	t.Run("LinkAccount links when the mapped address is the verified one", func(t *testing.T) {
		m, p, u := newLinkAccountFixture(t,
			`{"sub":"ext-guard","upn":"u@example.com","email":"u@example.com","email_verified":true}`,
			[]string{"example.com"})
		mapUPN(t, m, p)
		if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err != nil {
			t.Fatalf("LinkAccount: %v", err)
		}
	})

	login := func(t *testing.T, verified string) (*callbackHarness, *User, *FederationResult, error) {
		t.Helper()
		h, user := newLinkByEmailHarness(t, accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}})
		h.provider.ClaimMappings.Email = "upn"
		mustUpdateProvider(t, h)
		stateToken, nonce := h.begin(t)
		h.idp.idTokenFn = func(issuer string) string {
			return h.idp.signedIDToken(issuer, nonce, func(c jwt.MapClaims) {
				c["upn"] = "alice@acme.com"
				c["email"] = verified
			})
		}
		res, err := h.manager.HandleCallback(h.ctx, stateToken, "auth-code")
		return h, user, res, err
	}

	t.Run("callback does not link a mapped address the IdP did not verify", func(t *testing.T) {
		h, user, res, err := login(t, "bob@acme.com")
		var e *EmailNotVerifiedError
		if !errors.As(err, &e) {
			t.Fatalf("HandleCallback err = %v, want ErrEmailNotVerified", err)
		}
		assertNoLinkByEmail(t, h, user, res)
	})

	t.Run("callback links when the mapped address is the verified one", func(t *testing.T) {
		_, user, res, err := login(t, "alice@acme.com")
		if err != nil {
			t.Fatalf("HandleCallback: %v", err)
		}
		if res == nil || res.User == nil || res.User.ID != user.ID || res.Provisioned {
			t.Fatalf("result = %+v, want a link to user %d", res, user.ID)
		}
	})
}

// failingEmailLookup fails every lookup by email with an error that is not a
// not-found.
type failingEmailLookup struct {
	UserStorage
}

func (failingEmailLookup) GetUserByEmail(context.Context, string, string) (*User, error) {
	return nil, errors.New("user store unavailable")
}

// loginWithEmail runs a callback whose verified email is the given address.
func loginWithEmail(t *testing.T, h *callbackHarness, email string) (*FederationResult, error) {
	t.Helper()
	stateToken, nonce := h.begin(t)
	h.idp.idTokenFn = func(issuer string) string {
		return h.idp.signedIDToken(issuer, nonce, func(c jwt.MapClaims) {
			c["email"] = email
		})
	}
	return h.manager.HandleCallback(h.ctx, stateToken, "auth-code")
}

func TestCallback_LocalPartCaseDoesNotSelectAnotherMailbox(t *testing.T) {
	h, user := newLinkByEmailHarness(t, accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}})
	l := captureLinkAudit(h.manager)

	res, err := loginWithEmail(t, h, "Alice@acme.com")
	if !isLinkTargetIneligible(err) {
		t.Fatalf("HandleCallback err = %v, want ErrLinkTargetIneligible", err)
	}
	assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalEmailMismatch, user, "idp|user-1")
	assertNoLinkByEmail(t, h, user, res)
}

func TestCallback_IDNALookupLinksPunycodeUser(t *testing.T) {
	h := newCallbackHarness(t, nil, []string{"role-default"})
	h.provider.AllowedEmailDomains = []string{"xn--bcher-kva.example"}
	mustUpdateProvider(t, h)
	h.manager.linkGuard = accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}}
	user, err := h.identityStore.CreateUser(h.ctx, h.provider.TenantID, CreateUserOptions{
		Lifecycle: LifecycleActive,
		ID:        "alice",
		Email:     "alice@xn--bcher-kva.example",
		Username:  "alice",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	res, err := loginWithEmail(t, h, "alice@bücher.example")
	if err != nil {
		t.Fatalf("HandleCallback: %v", err)
	}
	if res == nil || res.User == nil || res.User.ID != user.ID || res.Provisioned {
		t.Fatalf("result = %+v, want a link to user %d", res, user.ID)
	}
}

func TestCallback_LinkLookupFailureEndsLogin(t *testing.T) {
	h := newCallbackHarness(t, nil, []string{"role-default"})
	h.manager.linkGuard = accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}}
	real := h.identityStore.userStorage
	h.identityStore.userStorage = failingEmailLookup{UserStorage: real}
	l := captureLinkAudit(h.manager)

	res, err := loginWithEmail(t, h, "alice@acme.com")
	if err == nil || res != nil {
		t.Fatalf("HandleCallback = %+v, %v; want an error and no result", res, err)
	}
	events := linkEvents(l)
	if len(events) != 1 || events[0].Details["reason"] != linkRefusalLookup {
		t.Fatalf("link events = %+v, want one %q refusal", events, linkRefusalLookup)
	}
	h.identityStore.userStorage = real
	if _, err := h.identityStore.GetUserByEmail(h.ctx, h.provider.TenantID, "alice@acme.com"); err == nil {
		t.Fatal("a failed lookup must provision no user")
	}
}

// stubAdminLister returns fixed delegated admin assignments, honouring
// ActiveOnly the way AdminManager does.
type stubAdminLister struct {
	assignments []*AdminAssignment
	err         error
}

func (s stubAdminLister) ListAssignments(_ context.Context, opts ListAdminAssignmentsOptions) ([]*AdminAssignment, error) {
	if s.err != nil {
		return nil, s.err
	}
	var out []*AdminAssignment
	for _, a := range s.assignments {
		if a.UserID != opts.UserID {
			continue
		}
		if opts.ActiveOnly && (!a.Active || (a.ExpiresAt != nil && a.ExpiresAt.Before(time.Now()))) {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// withAdminLister replaces the admin lister of a guard built by NewLinkTargetGuard.
func withAdminLister(g LinkTargetGuard, admins LinkTargetAdminLister) LinkTargetGuard {
	lg := g.(*linkTargetGuard)
	lg.cfg.Admins = admins
	return lg
}

func TestLinkGuard_DelegatedAdminAssignmentRefused(t *testing.T) {
	ctx := context.Background()
	const tenant = "tenant-acme"
	user := &User{ID: 42, TenantID: tenant, Email: "alice@acme.com"}
	plain := plainLinkDirectory(user)
	expired := time.Now().Add(-time.Hour)
	cases := []struct {
		name    string
		admins  stubAdminLister
		allowed bool
	}{
		{"no assignment is allowed", stubAdminLister{}, true},
		{"an active assignment is refused", stubAdminLister{assignments: []*AdminAssignment{
			{ID: "a1", UserID: user.ID, AdminRole: AdminRole("tenant_admin"), TenantIDs: []string{"other"}, Active: true},
		}}, false},
		{"a lister error is refused", stubAdminLister{err: errors.New("admin store unavailable")}, false},
		{"an expired assignment filtered by ActiveOnly is allowed", stubAdminLister{assignments: []*AdminAssignment{
			{ID: "a2", UserID: user.ID, AdminRole: AdminRole("tenant_admin"), Active: true, ExpiresAt: &expired},
		}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := withAdminLister(testLinkGuard(plain, NewMemoryMFAStorage(), stubLinkLister{}), tc.admins)
			err := g.CheckLinkTarget(ctx, tenant, user)
			if tc.allowed {
				if err != nil {
					t.Fatalf("CheckLinkTarget = %v, want allowed", err)
				}
				return
			}
			var refusal *linkTargetRefusalError
			if !errors.As(err, &refusal) || refusal.Reason != linkRefusalAdministrator {
				t.Fatalf("CheckLinkTarget = %v, want %q refusal", err, linkRefusalAdministrator)
			}
		})
	}
}

// failingLinkLookupStorage fails one of the duplicate-link lookups and
// records whether CreateLink was reached.
type failingLinkLookupStorage struct {
	FederationStorage
	failByUser bool
	created    *bool
}

func (s failingLinkLookupStorage) GetLinksByUser(ctx context.Context, userID uint64) ([]*FederatedIdentity, error) {
	if s.failByUser {
		return nil, errors.New("link store unavailable")
	}
	return s.FederationStorage.GetLinksByUser(ctx, userID)
}

func (s failingLinkLookupStorage) GetLinkByExternal(ctx context.Context, providerID, externalID string) (*FederatedIdentity, error) {
	if !s.failByUser {
		return nil, errors.New("link store unavailable")
	}
	return s.FederationStorage.GetLinkByExternal(ctx, providerID, externalID)
}

func (s failingLinkLookupStorage) CreateLink(ctx context.Context, identity *FederatedIdentity) error {
	*s.created = true
	return s.FederationStorage.CreateLink(ctx, identity)
}

func TestLinkAccount_LinkLookupFailureRefuses(t *testing.T) {
	ctx := context.Background()
	for _, byUser := range []bool{true, false} {
		name := "GetLinkByExternal"
		if byUser {
			name = "GetLinksByUser"
		}
		t.Run(name, func(t *testing.T) {
			m, p, u := newLinkAccountFixture(t,
				`{"sub":"ext-guard","email":"u@example.com","email_verified":true}`,
				[]string{"example.com"})
			created := false
			m.linkStorage = failingLinkLookupStorage{FederationStorage: m.linkStorage, failByUser: byUser, created: &created}
			l := captureLinkAudit(m)
			if err := m.LinkAccount(ctx, u.ID, "tenant1", p.ID, "ext-token"); err == nil {
				t.Fatal("LinkAccount succeeded, want a refusal")
			}
			if created {
				t.Fatal("CreateLink must not be called after a failed lookup")
			}
			assertOneLinkEvent(t, l, AuditOutcomeFailure, linkRefusalLookup, u, "ext-guard")
		})
	}
}
