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
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	apirest "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/appcredstest"
)

// appCredentialsService is a service that serves only its application manager.
type appCredentialsService struct {
	service.QuicBaaS
	apps *iam.AppManager
}

func (s *appCredentialsService) GetAppManager(context.Context) (*iam.AppManager, error) {
	return s.apps, nil
}

// appCredentialsServer serves the server's own rotate and check handlers to a
// caller of the fixture's tenant.
func appCredentialsServer(t *testing.T, apps *iam.AppManager) http.Handler {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	server, err := apirest.NewServer(&appCredentialsService{apps: apps}, apirest.DefaultConfig(), log)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	handler := apirest.NewIAMHandler(apirest.IAMHandlerDependencies{Server: server})
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(tenantctx.WithTenant(req.Context(), appcredstest.Tenant)))
		})
	})
	r.Post("/api/v1/tenants/{tenant_id}/apps/{client_id}/rotate-secret", handler.RotateSecret)
	r.Post("/api/v1/iam/validate-client", handler.ValidateClient)
	return r
}

// TestTransport_ValidateAppCredentials runs the shared scenario against the
// server's own REST handlers, so the error code the transport reads as "not
// valid" is the code the server writes.
func TestTransport_ValidateAppCredentials(t *testing.T) {
	fixture := appcredstest.New(t)
	srv := httptest.NewServer(appCredentialsServer(t, fixture.Apps))
	defer srv.Close()
	fixture.Check(context.Background(), t, iamsdk.NewAppClient(newTestTransport(t, srv)))
}

// TestTransport_ValidateAppCredentials_OtherAnswersAreErrors proves only the
// check's own refusal is a verdict: a 401 for the caller's own login, and
// every other failure, is an error of its own kind.
func TestTransport_ValidateAppCredentials_OtherAnswersAreErrors(t *testing.T) {
	const secret = "sk_do_not_repeat"
	tests := []struct {
		name   string
		status int
		body   string
		want   func(error) bool
	}{
		{"caller not authenticated", http.StatusUnauthorized, `{"error":"unauthorized","error_description":"user not authenticated"}`, errors.IsUnauthorized},
		{"caller's token refused", http.StatusUnauthorized, `{"error":"Unauthorized","message":"invalid token"}`, errors.IsUnauthorized},
		{"caller's login refused", http.StatusUnauthorized, `{"error":"invalid credentials"}`, errors.IsUnauthorized},
		{"401 with the code alone", http.StatusUnauthorized, `{"error":"unauthorized"}`, errors.IsUnauthorized},
		{"401 with the text alone", http.StatusUnauthorized, `{"error":"invalid client credentials"}`, errors.IsUnauthorized},
		{"401 with a longer text", http.StatusUnauthorized, `{"error":"unauthorized","error_description":"invalid client credentials for this login"}`, errors.IsUnauthorized},
		{"401 without a body", http.StatusUnauthorized, ``, func(error) bool { return true }},
		{"the check's text under the code every refused caller gets", http.StatusUnauthorized, `{"error":"unauthorized","error_description":"invalid client credentials"}`, errors.IsUnauthorized},
		{"a code that only begins like the check's", http.StatusUnauthorized, `{"error":"invalid_client_metadata","error_description":"invalid client credentials"}`, errors.IsUnauthorized},
		{"the check's code on another status", http.StatusForbidden, `{"error":"invalid_client","error_description":"invalid client credentials"}`, func(err error) bool { return !errors.IsUnauthorized(err) }},
		{"the check's text on another status", http.StatusForbidden, `{"error":"unauthorized","error_description":"invalid client credentials"}`, func(err error) bool { return !errors.IsUnauthorized(err) }},
		{"the check's code as the message alone", http.StatusUnauthorized, `{"message":"invalid_client"}`, errors.IsUnauthorized},
		{"the check's code as the message beside another code", http.StatusUnauthorized, `{"error":"unauthorized","message":"invalid_client"}`, errors.IsUnauthorized},
		{"the check's code with text in the code field", http.StatusUnauthorized, `{"error":"invalid_client: x"}`, errors.IsUnauthorized},
		{"the check's code as the description alone", http.StatusUnauthorized, `{"error_description":"invalid_client"}`, errors.IsUnauthorized},
		{"server error", http.StatusInternalServerError, `{"error":"internal error"}`, func(err error) bool { return !errors.IsUnauthorized(err) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			valid, err := iamsdk.NewAppClient(newTestTransport(t, srv)).ValidateCredentials(context.Background(), "acme", "c1", secret)
			if valid || err == nil || !tt.want(err) {
				t.Fatalf("got %v, %v, want false and an error of the answer's kind", valid, err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Error("the error text repeats the client secret")
			}
		})
	}
}

// TestTransport_ValidateAppCredentials_TheCodeIsTheVerdict proves the check's
// refusal is read from the code of the reply, with a description or without.
func TestTransport_ValidateAppCredentials_TheCodeIsTheVerdict(t *testing.T) {
	for name, body := range map[string]string{
		"code alone":                 `{"error":"invalid_client"}`,
		"code and description":       `{"error":"invalid_client","error_description":"invalid client credentials"}`,
		"code and empty description": `{"error":"invalid_client","error_description":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			valid, err := iamsdk.NewAppClient(newTestTransport(t, srv)).ValidateCredentials(context.Background(), "acme", "c1", "sk_guess")
			if valid || err != nil {
				t.Fatalf("got %v, %v, want false, nil", valid, err)
			}
		})
	}
}
