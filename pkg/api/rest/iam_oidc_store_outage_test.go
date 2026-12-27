//go:build rest

package rest

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// outageKV is a KV store whose every read fails with a storage fault, so
// the OIDC provider's client lookup returns the iam package's clientStoreUnavailableError.
type outageKV struct{ *introspectMemKV }

func (outageKV) Get(context.Context, string) ([]byte, error) {
	return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "outage.get"}
}

func setupStoreOutageHandler(t *testing.T) *IAMHandler {
	t.Helper()
	backend := iam.NewBackendStorage(outageKV{newIntrospectMemKV()})
	privateKey, err := rsa.GenerateKey(cryptorand.Reader, 2048)
	require.NoError(t, err)
	provider, err := iam.NewOIDCProvider(&iam.OIDCConfig{
		Issuer:            "https://broker.example.com",
		SigningAlgorithm:  "RS256",
		SigningKeyManager: testOIDCKeyManager(t, privateKey),
		AccessTokenTTL:    15 * time.Minute,
		RefreshTokenTTL:   24 * time.Hour,
		IDTokenTTL:        15 * time.Minute,
		AuthCodeTTL:       10 * time.Minute,
	}, iam.OIDCDependencies{
		IdentityStore: iam.NewIdentityStore(iam.IdentityStoreOptions{
			UserStorage: iam.NewMemoryStorage(),
			RoleStorage: iam.NewMemoryStorage(),
		}),
		AppStorage:   backend,
		TokenStorage: backend,
	})
	require.NoError(t, err)

	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	mockSvc := &authorizeService{MockQuicBaaS: testutil.NewMockQuicBaaS(), provider: provider}
	cfg := DefaultConfig()
	cfg.Address = ":0"
	server, err := NewServer(mockSvc.MockQuicBaaS, cfg, log)
	require.NoError(t, err)
	server.service = mockSvc
	return NewIAMHandler(IAMHandlerDependencies{Server: server})
}

func assertServerErrorUnavailable(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, ErrServerError, body["error"])
	assert.Empty(t, w.Header().Get("WWW-Authenticate"),
		"a store outage is not a client-credential failure")
}

// TestToken_ClientStoreOutageIsServiceUnavailable: a client-store outage
// during client authentication answers 503 server_error, not 400 or 401.
func TestToken_ClientStoreOutageIsServiceUnavailable(t *testing.T) {
	handler := setupStoreOutageHandler(t)

	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", "app_tenant-auth_web")
	form.Set("client_secret", "sk_any")
	req := httptest.NewRequest(http.MethodPost, "/oauth2/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()

	handler.Token(w, req)

	assertServerErrorUnavailable(t, w)
}

// TestRevoke_ClientStoreOutageIsServiceUnavailable: the revocation endpoint
// maps the same outage to 503 server_error.
func TestRevoke_ClientStoreOutageIsServiceUnavailable(t *testing.T) {
	handler := setupStoreOutageHandler(t)

	form := url.Values{}
	form.Set("token", "some-token")
	form.Set("client_id", "app_tenant-auth_web")
	form.Set("client_secret", "sk_any")
	req := httptest.NewRequest(http.MethodPost, "/oauth2/revoke", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()

	handler.Revoke(w, req)

	assertServerErrorUnavailable(t, w)
}
