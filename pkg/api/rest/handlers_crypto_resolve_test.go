//go:build rest

package rest

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// facadeOnlyCryptoService mirrors the daemon's facade: it implements Encrypt
// and Decrypt itself and nothing else of the crypto surface; every other
// crypto operation lives, if anywhere, on its Crypto() sub-service. The
// embedded QuicBaaS is nil, so any method the handlers should not reach
// panics, which the test catches.
type facadeOnlyCryptoService struct {
	service.QuicBaaS
	crypto service.CryptoService
}

func (f *facadeOnlyCryptoService) Encrypt(_ context.Context, _ *service.EncryptRequest) (*service.EncryptResponse, error) {
	return &service.EncryptResponse{}, nil
}

func (f *facadeOnlyCryptoService) Decrypt(_ context.Context, _ *service.DecryptRequest) (*service.DecryptResponse, error) {
	return &service.DecryptResponse{}, nil
}

func (f *facadeOnlyCryptoService) Crypto() service.CryptoService {
	return f.crypto
}

// hashOnlyCryptoSubService is a Crypto() sub-service with Hash only; the
// embedded CryptoService is nil, so any other method panics if reached.
type hashOnlyCryptoSubService struct {
	service.CryptoService
	hashed int
}

func (h *hashOnlyCryptoSubService) Hash(_ context.Context, _ *service.HashRequest) (*service.HashResponse, error) {
	h.hashed++
	return &service.HashResponse{}, nil
}

// TestCryptoHandlersResolveOrRefuse pins go-quicbaas#3143: against a service
// shaped like the daemon's facade, every crypto route is either served (by
// the service or its Crypto() sub-service) or answered 501 not_implemented,
// and none panics.
func TestCryptoHandlersResolveOrRefuse(t *testing.T) {
	type route struct {
		name    string
		path    string
		body    string
		handler func(*Server) http.HandlerFunc
	}
	routes := map[string]route{
		"encrypt":       {"encrypt", "/v1/crypto/encrypt/k", `{"plaintext":"aGk="}`, func(s *Server) http.HandlerFunc { return s.HandleCryptoEncrypt }},
		"decrypt":       {"decrypt", "/v1/crypto/decrypt/k", `{"ciphertext":"aGk="}`, func(s *Server) http.HandlerFunc { return s.HandleCryptoDecrypt }},
		"rewrap":        {"rewrap", "/v1/crypto/rewrap/k", `{"ciphertext":"aGk="}`, func(s *Server) http.HandlerFunc { return s.HandleCryptoRewrap }},
		"sign":          {"sign", "/v1/crypto/sign/k", `{"message":"aGk="}`, func(s *Server) http.HandlerFunc { return s.HandleCryptoSign }},
		"verify":        {"verify", "/v1/crypto/verify/k", `{"message":"aGk=","signature":"aGk="}`, func(s *Server) http.HandlerFunc { return s.HandleCryptoVerify }},
		"hash":          {"hash", "/v1/crypto/hash", `{"data":"aGk="}`, func(s *Server) http.HandlerFunc { return s.HandleCryptoHash }},
		"random":        {"random", "/v1/crypto/random", `{"num_bytes":16}`, func(s *Server) http.HandlerFunc { return s.HandleCryptoRandom }},
		"batch-encrypt": {"batch-encrypt", "/v1/crypto/encrypt/k/batch", `{"items":[{"plaintext":"aGk="}]}`, func(s *Server) http.HandlerFunc { return s.HandleCryptoBatchEncrypt }},
		"batch-decrypt": {"batch-decrypt", "/v1/crypto/decrypt/k/batch", `{"items":[{"ciphertext":"aGk="}]}`, func(s *Server) http.HandlerFunc { return s.HandleCryptoBatchDecrypt }},
	}

	hashSub := &hashOnlyCryptoSubService{}
	tests := []struct {
		name       string
		crypto     service.CryptoService
		route      string
		wantStatus int
	}{
		// Facade without a crypto sub-service: only Encrypt/Decrypt serve.
		{"no sub-service/encrypt", nil, "encrypt", http.StatusOK},
		{"no sub-service/decrypt", nil, "decrypt", http.StatusOK},
		{"no sub-service/rewrap", nil, "rewrap", http.StatusNotImplemented},
		{"no sub-service/sign", nil, "sign", http.StatusServiceUnavailable}, // main #2684: Sign goes through Crypto(); none wired is 503
		{"no sub-service/verify", nil, "verify", http.StatusNotImplemented},
		{"no sub-service/hash", nil, "hash", http.StatusNotImplemented},
		{"no sub-service/random", nil, "random", http.StatusNotImplemented},
		{"no sub-service/batch-encrypt", nil, "batch-encrypt", http.StatusNotImplemented},
		{"no sub-service/batch-decrypt", nil, "batch-decrypt", http.StatusNotImplemented},
		// Facade whose Crypto() sub-service has Hash: Hash is routed there,
		// Encrypt/Decrypt stay on the facade.
		{"sub-service/encrypt", hashSub, "encrypt", http.StatusOK},
		{"sub-service/decrypt", hashSub, "decrypt", http.StatusOK},
		{"sub-service/hash", hashSub, "hash", http.StatusOK},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rt, ok := routes[tc.route]
			if !ok {
				t.Fatalf("unknown route %q", tc.route)
			}
			svc := &facadeOnlyCryptoService{crypto: tc.crypto}
			server := &Server{service: svc}

			req := httptest.NewRequest(http.MethodPost, rt.path, bytes.NewReader([]byte(rt.body)))
			req.Header.Set("Content-Type", "application/json")
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("name", "k")
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
			w := httptest.NewRecorder()

			assert.NotPanics(t, func() { rt.handler(server)(w, req) })
			assert.Equal(t, tc.wantStatus, w.Code, "body: %s", w.Body.String())
			if tc.wantStatus == http.StatusNotImplemented {
				assert.Contains(t, w.Body.String(), "not_implemented")
			}
		})
	}

	assert.Equal(t, 1, hashSub.hashed, "Hash is served through Crypto()")
}
