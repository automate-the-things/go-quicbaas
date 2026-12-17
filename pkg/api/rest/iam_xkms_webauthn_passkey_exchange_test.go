//go:build rest

package rest

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

// postTenantPasskeyFinish posts the tenant-scoped finish for tenantID through
// the exchange wrapped around next.
func postTenantPasskeyFinish(f *introspectFixture, tenantID string, next http.HandlerFunc) *httptest.ResponseRecorder {
	return postTenantPasskeyFinishWith(f, tenantID, &stubPasskeyFactors{active: true}, next)
}

// passkeyFinishBody is the assertion the exchange tests post: the browser
// ceremony's PublicKeyCredential JSON naming the credential cred-1.
const passkeyFinishBody = `{"id":"Y3JlZC0x","rawId":"Y3JlZC0x","type":"public-key"}`

// stubPasskeyFactors answers PasskeyLoginFactorActive with a fixed result and
// records what it was asked.
type stubPasskeyFactors struct {
	active  bool
	err     error
	gotUser uint64
	gotBody string
	calls   int
}

func (s *stubPasskeyFactors) PasskeyLoginFactorActive(_ context.Context, userID uint64, body []byte) (bool, error) {
	s.calls++
	s.gotUser = userID
	s.gotBody = string(body)
	return s.active, s.err
}

func postTenantPasskeyFinishWith(f *introspectFixture, tenantID string, factors passkeyLoginFactors, next http.HandlerFunc) *httptest.ResponseRecorder {
	router := chi.NewRouter()
	router.Post(passkeyExchangeRoute, func(w http.ResponseWriter, r *http.Request) {
		if !isTenantPasskeyLoginFinish(r) {
			next(w, r)
			return
		}
		f.handler.tenantPasskeyLoginExchange(factors, next)(w, r)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/iam/"+tenantID+"/webauthn/login/finish", strings.NewReader(passkeyFinishBody))
	router.ServeHTTP(rec, req)
	return rec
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

// TestTenantPasskeyLoginExchange_RevokedFactorRefused: a passkey whose login
// factor was revoked while its xkms credential is still stored passes the
// ceremony, but the exchange refuses it with 401 and no token. The factor
// check sees the account the ceremony named and the assertion it verified.
func TestTenantPasskeyLoginExchange_RevokedFactorRefused(t *testing.T) {
	f, userA, _ := newPasskeyExchangeFixture(t)
	factors := &stubPasskeyFactors{active: false}

	rec := postTenantPasskeyFinishWith(f, passkeyExchangeTenantA, factors, passkeyCeremonyAnswer(userA))
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "access_token")
	assert.NotContains(t, rec.Body.String(), "refresh_token")
	assert.Equal(t, 1, factors.calls)
	assert.Equal(t, userA.ID, factors.gotUser)
	assert.Equal(t, passkeyFinishBody, factors.gotBody, "the factor check reads the assertion the ceremony verified")
}

// TestTenantPasskeyLoginExchange_FactorStoreFailureUnavailable: a factor
// store that cannot answer is a 503 with no token, never an admission.
func TestTenantPasskeyLoginExchange_FactorStoreFailureUnavailable(t *testing.T) {
	f, userA, _ := newPasskeyExchangeFixture(t)

	rec := postTenantPasskeyFinishWith(f, passkeyExchangeTenantA,
		&stubPasskeyFactors{err: errors.New("factor store down")}, passkeyCeremonyAnswer(userA))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "access_token")

	rec = postTenantPasskeyFinishWith(f, passkeyExchangeTenantA, nil, passkeyCeremonyAnswer(userA))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "access_token")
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
