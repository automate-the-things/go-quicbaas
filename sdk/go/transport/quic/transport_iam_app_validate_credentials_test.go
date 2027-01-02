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

package quic

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	apirest "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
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

// TestTransport_ValidateAppCredentialsOverHTTP3 runs the shared scenario over
// HTTP/3 against the server's own handlers.
func TestTransport_ValidateAppCredentialsOverHTTP3(t *testing.T) {
	fixture := appcredstest.New(t)
	addr, shutdown := startTestHTTP3Server(t, appCredentialsServer(t, fixture.Apps))
	defer shutdown()

	// The server hashes the presented secret, which is slow on a loaded host.
	cfg := testTransportConfig(t, addr)
	cfg.Timeout = 60 * time.Second
	tr, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer tr.Close()
	fixture.Check(context.Background(), t, iamsdk.NewAppClient(tr))
}
