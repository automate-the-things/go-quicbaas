//go:build rest

package rest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

const (
	passkeyExchangeTenantA = "tenant-a"
	passkeyExchangeTenantB = "tenant-b"
	passkeyExchangeRoute   = "/api/v1/iam/{tenant_id}/webauthn/login/finish"
)

// passkeyExchangeService adds the identity store the exchange resolves the
// ceremony's account in to the introspect fixture's service.
type passkeyExchangeService struct {
	*introspectMockService
	store *iam.IdentityStore
}

func (m *passkeyExchangeService) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return m.store, nil
}

// newPasskeyExchangeFixture returns the introspect fixture with an identity
// store on its service, and a user of each of tenants A and B.
func newPasskeyExchangeFixture(t *testing.T) (*introspectFixture, *iam.User, *iam.User) {
	t.Helper()
	f := newIntrospectFixture(t)
	t.Cleanup(f.cleanup)
	inner, ok := f.handler.server.service.(*introspectMockService)
	require.True(t, ok)
	f.handler.server.service = &passkeyExchangeService{introspectMockService: inner, store: f.identityStore}

	create := func(tenantID, name string) *iam.User {
		user, err := f.identityStore.CreateUser(context.Background(), tenantID, iam.CreateUserOptions{
			Username:  name,
			Email:     name + "@" + tenantID + ".example.com",
			Name:      name,
			Lifecycle: iam.LifecycleActive,
		})
		require.NoError(t, err)
		return user
	}
	return f, create(passkeyExchangeTenantA, "passkey-a"), create(passkeyExchangeTenantB, "passkey-b")
}

// passkeyCeremonyAnswer is the tenant relying party's 200 answer for user:
// with no token generator, go-xkms answers the user handle as token and
// user_id.
func passkeyCeremonyAnswer(user *iam.User) http.HandlerFunc {
	handle := make([]byte, 8)
	binary.BigEndian.PutUint64(handle, user.ID)
	encoded := base64.RawURLEncoding.EncodeToString(handle)
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"token": encoded, "user_id": encoded})
	}
}

// passkeyExchangeCredential is the credential id the test assertions name.
var passkeyExchangeCredential = []byte("passkey-exchange-credential")

// passkeyFactorCheck is a login factor check that records what it was asked
// and answers err.
type passkeyFactorCheck struct {
	err          error
	tenantID     string
	userID       uint64
	credentialID []byte
}

func (c *passkeyFactorCheck) CheckActiveLoginFactor(_ context.Context, tenantID string, userID uint64, credentialID []byte) error {
	c.tenantID, c.userID, c.credentialID = tenantID, userID, append([]byte(nil), credentialID...)
	return c.err
}

// postTenantPasskeyFinish posts the tenant-scoped finish for tenantID through
// the exchange wrapped around next, with every login factor active.
func postTenantPasskeyFinish(f *introspectFixture, tenantID string, next http.HandlerFunc) *httptest.ResponseRecorder {
	return postTenantPasskeyFinishWith(f, tenantID, &passkeyFactorCheck{}, next)
}

// postTenantPasskeyFinishWith posts an assertion naming
// passkeyExchangeCredential through the exchange, checking factors.
func postTenantPasskeyFinishWith(f *introspectFixture, tenantID string, factors tenantPasskeyLoginFactors, next http.HandlerFunc) *httptest.ResponseRecorder {
	router := chi.NewRouter()
	router.Post(passkeyExchangeRoute, func(w http.ResponseWriter, r *http.Request) {
		if !isTenantPasskeyLoginFinish(r) {
			next(w, r)
			return
		}
		f.handler.tenantPasskeyLoginExchange(factors, next)(w, r)
	})
	encoded := base64.RawURLEncoding.EncodeToString(passkeyExchangeCredential)
	body, _ := json.Marshal(map[string]string{"id": encoded, "rawId": encoded, "type": "public-key"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/iam/"+tenantID+"/webauthn/login/finish", bytes.NewReader(body))
	router.ServeHTTP(rec, req)
	return rec
}

// TestTenantPasskeyLoginExchange_RevokedFactorRefused proves a passkey whose
// fido2 login factor was revoked gets 401 and no token, though the ceremony
// verified it (the credential is still readable) and the account is active,
// and that the check is asked about the asserted credential of the
// authenticated account in the URL's tenant.
func TestTenantPasskeyLoginExchange_RevokedFactorRefused(t *testing.T) {
	f, userA, _ := newPasskeyExchangeFixture(t)
	check := &passkeyFactorCheck{err: &iam.WebAuthnLoginFactorInactiveError{TenantID: passkeyExchangeTenantA, UserID: userA.ID}}

	rec := postTenantPasskeyFinishWith(f, passkeyExchangeTenantA, check, passkeyCeremonyAnswer(userA))
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "token")
	assert.Equal(t, passkeyExchangeTenantA, check.tenantID)
	assert.Equal(t, userA.ID, check.userID)
	assert.Equal(t, passkeyExchangeCredential, check.credentialID)
}

// TestTenantPasskeyLoginExchange_UnreadableFactorStoreIsUnavailable proves an
// unreadable factor store answers 503 with no token, never a login.
func TestTenantPasskeyLoginExchange_UnreadableFactorStoreIsUnavailable(t *testing.T) {
	f, userA, _ := newPasskeyExchangeFixture(t)
	check := &passkeyFactorCheck{err: &iam.WebAuthnLoginFactorCheckError{TenantID: passkeyExchangeTenantA, Cause: errors.New("qrdb down")}}

	rec := postTenantPasskeyFinishWith(f, passkeyExchangeTenantA, check, passkeyCeremonyAnswer(userA))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "token")

	rec = postTenantPasskeyFinishWith(f, passkeyExchangeTenantA, nil, passkeyCeremonyAnswer(userA))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "no factor check configured")
}

// TestTenantPasskeyAssertedCredential reads the assertion's rawId and refuses
// a body whose id and rawId disagree.
func TestTenantPasskeyAssertedCredential(t *testing.T) {
	a := base64.RawURLEncoding.EncodeToString([]byte("cred-a"))
	b := base64.RawURLEncoding.EncodeToString([]byte("cred-b"))
	assert.Equal(t, []byte("cred-a"), tenantPasskeyAssertedCredential([]byte(`{"id":"`+a+`","rawId":"`+a+`"}`)))
	assert.Nil(t, tenantPasskeyAssertedCredential([]byte(`{"id":"`+b+`","rawId":"`+a+`"}`)))
	assert.Nil(t, tenantPasskeyAssertedCredential([]byte(`{"id":"`+a+`"}`)))
	assert.Nil(t, tenantPasskeyAssertedCredential([]byte(`not json`)))
}

// TestTenantPasskeyLoginExchange_IssuesTenantBoundTokens proves a successful
// tenant-scoped passkey login answers with provider-issued tokens bound to the
// URL's tenant, and that the relying party's own token never reaches the
// client.
func TestTenantPasskeyLoginExchange_IssuesTenantBoundTokens(t *testing.T) {
	f, userA, _ := newPasskeyExchangeFixture(t)

	rec := postTenantPasskeyFinish(f, passkeyExchangeTenantA, passkeyCeremonyAnswer(userA))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var answer map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	access, _ := answer["access_token"].(string)
	require.NotEmpty(t, access)
	assert.Equal(t, access, answer["token"], "the login's token is its access_token")
	assert.NotEmpty(t, answer["refresh_token"])

	claims, err := f.provider.ValidateAccessToken(context.Background(), access)
	require.NoError(t, err)
	assert.Equal(t, passkeyExchangeTenantA, claims.TenantID)
	assert.Equal(t, userA.ID, claims.UserID)
}

// TestTenantPasskeyLoginExchange_OtherTenantUserRefused proves a passkey whose
// account is a user of tenant B is refused at tenant A's URL with no token.
func TestTenantPasskeyLoginExchange_OtherTenantUserRefused(t *testing.T) {
	f, _, userB := newPasskeyExchangeFixture(t)

	rec := postTenantPasskeyFinish(f, passkeyExchangeTenantA, passkeyCeremonyAnswer(userB))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.NotContains(t, rec.Body.String(), "token")
}

// TestTenantPasskeyLoginExchange_CeremonyFailurePassesThrough proves a refused
// ceremony reaches the client unchanged and carries no token.
func TestTenantPasskeyLoginExchange_CeremonyFailurePassesThrough(t *testing.T) {
	f, _, _ := newPasskeyExchangeFixture(t)

	rec := postTenantPasskeyFinish(f, passkeyExchangeTenantA, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "invalid assertion", http.StatusUnauthorized)
	})
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid assertion")
}

// TestTenantPasskeyLoginExchange_OnlyTheTenantFinish proves the exchange
// applies to the tenant-scoped finish and no other path.
func TestTenantPasskeyLoginExchange_OnlyTheTenantFinish(t *testing.T) {
	match := func(method, target string) bool {
		var got bool
		router := chi.NewRouter()
		router.HandleFunc("/api/v1/iam/{tenant_id}/webauthn/*", func(_ http.ResponseWriter, r *http.Request) {
			got = isTenantPasskeyLoginFinish(r)
		})
		router.HandleFunc("/api/v1/webauthn/*", func(_ http.ResponseWriter, r *http.Request) {
			got = isTenantPasskeyLoginFinish(r)
		})
		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, target, nil))
		return got
	}
	assert.True(t, match(http.MethodPost, "/api/v1/iam/tenant-a/webauthn/login/finish"))
	assert.False(t, match(http.MethodPost, "/api/v1/iam/tenant-a/webauthn/login/begin"))
	assert.False(t, match(http.MethodPost, "/api/v1/iam/tenant-a/webauthn/registration/finish"))
	assert.False(t, match(http.MethodGet, "/api/v1/iam/tenant-a/webauthn/login/finish"))
	assert.False(t, match(http.MethodPost, "/api/v1/webauthn/login/finish"))
}
