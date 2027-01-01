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

package iam

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
	platformtoken "github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// fakeOIDCSettings is an in-memory TenantOIDCSettingsProvider for resolver tests.
type fakeOIDCSettings struct {
	dedicated map[string]bool
	err       error
}

func (f *fakeOIDCSettings) OIDCSettingsFor(_ context.Context, tenantID string) (*TenantOIDCConfig, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.dedicated[tenantID] {
		return &TenantOIDCConfig{DedicatedSigningKey: true}, nil
	}
	return nil, nil
}

func (f *fakeOIDCSettings) DedicatedSigningTenants(_ context.Context) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	var ids []string
	for id, on := range f.dedicated {
		if on {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// newResolverWithGlobal builds a resolver over a real xkms-backed global key.
func newResolverWithGlobal(t *testing.T, settings TenantOIDCSettingsProvider) (*TenantSigningKeyResolver, *SigningKeyManager) {
	t.Helper()
	global, err := NewSigningKeyManagerFromXKMS(OIDCSigningKeyCN, "")
	if err != nil {
		t.Fatalf("global signing key manager: %v", err)
	}
	r, err := NewTenantSigningKeyResolver(global, settings)
	if err != nil {
		t.Fatalf("resolver: %v", err)
	}
	return r, global
}

// TestResolver_NonDedicatedTenantUsesGlobalKey verifies scenario (d): a tenant
// that has not opted in uses the global key/kid.
func TestResolver_NonDedicatedTenantUsesGlobalKey(t *testing.T) {
	setupTestXKMS(t)
	settings := &fakeOIDCSettings{dedicated: map[string]bool{}}
	r, global := newResolverWithGlobal(t, settings)

	mgr, err := r.ManagerFor(context.Background(), "ordinary-tenant")
	if err != nil {
		t.Fatalf("ManagerFor: %v", err)
	}
	if mgr != global {
		t.Fatalf("non-dedicated tenant must use the global manager")
	}
	gkid, _, _ := global.Current()
	rkid, _, _ := mgr.Current()
	if rkid != gkid {
		t.Fatalf("non-dedicated tenant kid %q != global kid %q", rkid, gkid)
	}
}

// TestResolver_DedicatedTenantGetsOwnKid verifies a dedicated tenant resolves
// to a DIFFERENT manager with a DIFFERENT kid than the global key, and that the
// per-tenant manager is cached (same instance on the second call).
func TestResolver_DedicatedTenantGetsOwnKid(t *testing.T) {
	setupTestXKMS(t)
	settings := &fakeOIDCSettings{dedicated: map[string]bool{"iso-tenant": true}}
	r, global := newResolverWithGlobal(t, settings)

	mgr, err := r.ManagerFor(context.Background(), "iso-tenant")
	if err != nil {
		t.Fatalf("ManagerFor: %v", err)
	}
	if mgr == global {
		t.Fatalf("dedicated tenant must NOT use the global manager")
	}
	gkid, _, _ := global.Current()
	tkid, _, _ := mgr.Current()
	if tkid == "" || tkid == gkid {
		t.Fatalf("dedicated tenant kid %q must differ from global kid %q", tkid, gkid)
	}

	again, err := r.ManagerFor(context.Background(), "iso-tenant")
	if err != nil {
		t.Fatalf("ManagerFor (cached): %v", err)
	}
	if again != mgr {
		t.Fatalf("dedicated tenant manager must be cached")
	}
}

// TestResolver_JWKSPublishesBothKids verifies the aggregated JWKS includes the
// global kid AND every active dedicated tenant kid.
func TestResolver_JWKSPublishesBothKids(t *testing.T) {
	setupTestXKMS(t)
	settings := &fakeOIDCSettings{dedicated: map[string]bool{"iso-tenant": true}}
	r, global := newResolverWithGlobal(t, settings)

	// Force the dedicated manager to exist so we know both kids.
	dedicated, err := r.ManagerFor(context.Background(), "iso-tenant")
	if err != nil {
		t.Fatalf("ManagerFor: %v", err)
	}
	gkid, _, _ := global.Current()
	tkid, _, _ := dedicated.Current()

	jwks := r.JWKS(context.Background())
	have := map[string]bool{}
	for _, k := range jwks.Keys {
		have[k.KeyID] = true
	}
	if !have[gkid] {
		t.Fatalf("JWKS missing global kid %q", gkid)
	}
	if !have[tkid] {
		t.Fatalf("JWKS missing dedicated tenant kid %q", tkid)
	}
}

// TestResolver_DedicatedTenantFailsClosed verifies scenario (e): a dedicated
// tenant whose key cannot be built (e.g. sealed) fails closed — ManagerFor
// returns a TenantSigningKeyUnavailableError instead of the global key.
func TestResolver_DedicatedTenantFailsClosed(t *testing.T) {
	setupTestXKMS(t)
	settings := &fakeOIDCSettings{dedicated: map[string]bool{"sealed-tenant": true}}
	r, global := newResolverWithGlobal(t, settings)

	// Inject a builder that fails for the sealed tenant (models a sealed
	// per-tenant keystore that cannot produce a signer).
	sealErr := errors.New("tenant keystore sealed")
	r.build = func(tenantID string) (*SigningKeyManager, error) {
		return nil, sealErr
	}

	_, err := r.ManagerFor(context.Background(), "sealed-tenant")
	if err == nil {
		t.Fatalf("dedicated tenant with unbuildable key must fail closed, got nil error")
	}
	var unavailable *TenantSigningKeyUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("expected *TenantSigningKeyUnavailableError, got %T: %v", err, err)
	}
	if unavailable.TenantID != "sealed-tenant" {
		t.Fatalf("error tenant id = %q, want sealed-tenant", unavailable.TenantID)
	}
	if !errors.Is(err, sealErr) {
		t.Fatalf("error must wrap the build cause")
	}

	// A non-dedicated tenant still uses the global key normally even though the
	// builder would fail (the builder is never invoked for it).
	mgr, err := r.ManagerFor(context.Background(), "ordinary-tenant")
	if err != nil {
		t.Fatalf("non-dedicated tenant must not fail closed: %v", err)
	}
	if mgr != global {
		t.Fatalf("non-dedicated tenant must use the global manager")
	}
}

// TestResolver_OnSettingsChangeEvictsCache verifies the resolver rebuilds a
// tenant's manager after its settings change (cache invalidation).
func TestResolver_OnSettingsChangeEvictsCache(t *testing.T) {
	setupTestXKMS(t)
	settings := &fakeOIDCSettings{dedicated: map[string]bool{"iso-tenant": true}}
	r, _ := newResolverWithGlobal(t, settings)

	first, err := r.ManagerFor(context.Background(), "iso-tenant")
	if err != nil {
		t.Fatalf("ManagerFor: %v", err)
	}

	r.OnTenantSettingsChanged("iso-tenant")

	second, err := r.ManagerFor(context.Background(), "iso-tenant")
	if err != nil {
		t.Fatalf("ManagerFor after eviction: %v", err)
	}
	if first == second {
		t.Fatalf("manager must be rebuilt after a settings change")
	}
}

// TestProvider_DedicatedAndGlobalTokensValidateViaPlatformToken is the
// end-to-end scenario (c)+(d): a dedicated tenant's access token is signed by a
// DIFFERENT kid than a global (non-dedicated) tenant's token, the provider JWKS
// publishes BOTH kids, and the single-anchor platformtoken validator verifies
// BOTH against that one JWKS + one issuer.
// newSplitSigningNode is a node whose global signing key is stored on
// globalBackend and whose dedicated tenant "dedicated-tenant" has its key on
// tenantBackend, so the reads of one can fail alone. It returns the tenant's
// manager too.
func newSplitSigningNode(t *testing.T, globalBackend, tenantBackend string) (*sharedSigningNode, *SigningKeyManager) {
	t.Helper()
	const tenantID = "dedicated-tenant"
	n := newSigningNodeOn(t, tenantID, globalBackend)
	n.resolver.build = func(id string) (*SigningKeyManager, error) {
		return NewSigningKeyManagerFromXKMSBackend(OIDCSigningKeyCN, id, tenantBackend)
	}
	return n, n.manager(t, tenantID)
}

// TestResolver_DedicatedKeyIsFoundWhileGlobalKeyIsUnreadable proves a token a
// peer signed with a dedicated tenant's rotated key verifies on a node that
// cannot read the global key.
func TestResolver_DedicatedKeyIsFoundWhileGlobalKeyIsUnreadable(t *testing.T) {
	keys := setupRereadBackend(t)
	fakeRefreshClock(t)
	a, tenantA := newSplitSigningNode(t, rereadSigningBackend, sharedSigningBackend)
	b, _ := newSplitSigningNode(t, rereadSigningBackend, sharedSigningBackend)
	if err := tenantA.Rotate(); err != nil {
		t.Fatalf("A rotate: %v", err)
	}
	tok := a.mint(t, "dedicated-tenant")
	kid, _ := xkms.JWTExtractKID(tok)

	keys.down.Store(true)
	if _, err := b.global.PublicForKID(context.Background(), kid); !errors.As(err, new(*UnknownKIDRefreshError)) {
		t.Fatalf("B's global key while its store is down: %v, want UnknownKIDRefreshError", err)
	}
	if err := verifyOn(b, tok); err != nil {
		t.Fatalf("B verifying the dedicated tenant's token: %v", err)
	}
}

// TestResolver_UnheldKIDReportsFirstReadError proves a kid no manager holds is
// unknown only when every manager read its stored keys; otherwise the answer
// is the error of the first manager that could not.
func TestResolver_UnheldKIDReportsFirstReadError(t *testing.T) {
	for name, tc := range map[string]struct {
		globalBackend, tenantBackend string
		down                         bool
		failed                       func(global, tenant *SigningKeyManager) *SigningKeyManager
	}{
		"global key unreadable": {
			globalBackend: rereadSigningBackend, tenantBackend: sharedSigningBackend, down: true,
			failed: func(global, _ *SigningKeyManager) *SigningKeyManager { return global },
		},
		"dedicated key unreadable": {
			globalBackend: sharedSigningBackend, tenantBackend: rereadSigningBackend, down: true,
			failed: func(_, tenant *SigningKeyManager) *SigningKeyManager { return tenant },
		},
		"both unreadable": {
			globalBackend: rereadSigningBackend, tenantBackend: rereadSigningBackend, down: true,
			failed: func(global, _ *SigningKeyManager) *SigningKeyManager { return global },
		},
		"both read": {globalBackend: rereadSigningBackend, tenantBackend: rereadSigningBackend},
	} {
		t.Run(name, func(t *testing.T) {
			keys := setupRereadBackend(t)
			fakeRefreshClock(t)
			n, tenant := newSplitSigningNode(t, tc.globalBackend, tc.tenantBackend)
			keys.down.Store(tc.down)

			_, err := n.resolver.PublicForKID(context.Background(), "never-issued-kid")
			if n.global.lastUnknownKIDRefresh.Load() == 0 || tenant.lastUnknownKIDRefresh.Load() == 0 {
				t.Fatal("a manager was not asked to read its stored keys")
			}
			if tc.failed == nil {
				var unknown *UnknownKeyIDError
				if !errors.As(err, &unknown) || unknown.KID != "never-issued-kid" {
					t.Fatalf("got %v, want UnknownKeyIDError for the kid", err)
				}
				return
			}
			var unreadable, want *UnknownKIDRefreshError
			if !errors.As(err, &unreadable) || !errors.Is(err, errRereadStorage) {
				t.Fatalf("got %v, want UnknownKIDRefreshError with its cause", err)
			}
			if !errors.As(tc.failed(n.global, tenant).unknownKIDErr, &want) || unreadable != want {
				t.Fatalf("got %v of another manager than the first that failed", err)
			}
		})
	}
}

// TestResolver_EndedContextEndsLookup proves a lookup whose context has ended
// returns the context's error and asks no further manager, also when the
// global manager answers without waiting because it has just read its keys.
func TestResolver_EndedContextEndsLookup(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	for name, tc := range map[string]struct {
		ctx      context.Context
		want     error
		justRead bool
	}{
		"canceled":                  {ctx: canceled, want: context.Canceled},
		"expired":                   {ctx: expired, want: context.DeadlineExceeded},
		"canceled after a key read": {ctx: canceled, want: context.Canceled, justRead: true},
	} {
		t.Run(name, func(t *testing.T) {
			setupRereadBackend(t)
			fakeRefreshClock(t)
			n, tenant := newSplitSigningNode(t, rereadSigningBackend, sharedSigningBackend)
			if tc.justRead {
				// An hour ahead keeps the read from being due during the test.
				n.global.lastUnknownKIDRefresh.Store(time.Now().Add(time.Hour).UnixNano())
			}
			_, err := n.resolver.PublicForKID(tc.ctx, "never-issued-kid")
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tenant.lastUnknownKIDRefresh.Load() != 0 {
				t.Fatal("the dedicated manager was asked after the context ended")
			}
			// Wait for the global refresh the lookup left running.
			if _, err := n.global.PublicForKID(context.Background(), "never-issued-kid"); !errors.As(err, new(*UnknownKeyIDError)) {
				t.Fatalf("global lookup: %v, want UnknownKeyIDError", err)
			}
		})
	}
}

func TestProvider_DedicatedAndGlobalTokensValidateViaPlatformToken(t *testing.T) {
	setupTestXKMS(t)

	const issuer = "https://broker.example.com"
	settings := &fakeOIDCSettings{dedicated: map[string]bool{"dedicated-tenant": true}}
	resolver, global := newResolverWithGlobal(t, settings)

	memStorage := NewMemoryStorage()
	identityStore := NewIdentityStore(IdentityStoreOptions{
		UserStorage: memStorage,
		RoleStorage: memStorage,
	})
	provider, err := NewOIDCProvider(&OIDCConfig{
		Issuer:            issuer,
		SigningAlgorithm:  SigningAlgorithmES256,
		SigningKeyManager: global,
		TenantSigningKeys: resolver,
		AccessTokenTTL:    time.Hour,
		RefreshTokenTTL:   time.Hour,
		IDTokenTTL:        time.Hour,
		AuthCodeTTL:       10 * time.Minute,
		PKCERequired:      true,
		AllowedMethods:    []string{CodeChallengeMethodS256},
	}, OIDCDependencies{
		IdentityStore: identityStore,
		AppStorage:    newMockAppStorage(),
		TokenStorage:  newMockTokenStorage(),
	})
	if err != nil {
		t.Fatalf("NewOIDCProvider: %v", err)
	}

	mint := func(tenantID string) string {
		t.Helper()
		now := time.Now()
		claims := &Claims{
			Issuer:    issuer,
			Subject:   "user-" + tenantID,
			Audience:  []string{issuer},
			ExpiresAt: NewUnixTime(now.Add(time.Hour)),
			IssuedAt:  NewUnixTime(now),
			NotBefore: NewUnixTime(now),
			JTI:       mustGenerateJTI(t),
			TenantID:  tenantID,
		}
		tok, err := provider.tokenService.GenerateAccessToken(context.Background(), claims)
		if err != nil {
			t.Fatalf("GenerateAccessToken(%s): %v", tenantID, err)
		}
		return tok
	}

	dedicatedTok := mint("dedicated-tenant")
	globalTok := mint("ordinary-tenant")

	dedKID, _ := xkms.JWTExtractKID(dedicatedTok)
	globKID, _ := xkms.JWTExtractKID(globalTok)
	if dedKID == "" || globKID == "" {
		t.Fatalf("both tokens must carry a kid (ded=%q glob=%q)", dedKID, globKID)
	}
	if dedKID == globKID {
		t.Fatalf("dedicated tenant token kid must differ from the global tenant token kid")
	}

	// The provider's published JWKS must contain both kids (single anchor).
	jwks := provider.GetJWKS()
	have := map[string]bool{}
	for _, k := range jwks.Keys {
		have[k.KeyID] = true
	}
	if !have[dedKID] || !have[globKID] {
		t.Fatalf("JWKS must publish both kids: have=%v ded=%q glob=%q", have, dedKID, globKID)
	}

	// Single-anchor validator: one issuer, one JWKS (multi-kid). It must verify
	// BOTH tokens by kid.
	validator, err := platformtoken.NewValidator(platformtoken.Options{
		Issuer:   issuer,
		Audience: issuer,
		JWKS:     jwks,
	})
	if err != nil {
		t.Fatalf("NewValidator: %v", err)
	}

	if _, err := validator.ValidatePlatformToken(context.Background(), dedicatedTok); err != nil {
		t.Fatalf("validator rejected dedicated-tenant token: %v", err)
	}
	if _, err := validator.ValidatePlatformToken(context.Background(), globalTok); err != nil {
		t.Fatalf("validator rejected global-tenant token: %v", err)
	}
}
