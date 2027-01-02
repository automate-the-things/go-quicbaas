//go:build mcp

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

package mcp_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/appcredstest"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// appCredentialsIAM serves the two secret verbs of a real AppManager, scoped
// to the caller's tenant as the service does.
type appCredentialsIAM struct {
	service.IAMService
	apps *iam.AppManager
}

func (s *appCredentialsIAM) RotateAppSecret(ctx context.Context, req *service.RotateAppSecretRequest) (*service.RotateAppSecretResponse, error) {
	tenantID, err := tenantctx.Target(ctx, "iam.RotateAppSecret", "")
	if err != nil {
		return nil, err
	}
	app, err := s.apps.RotateSecretInTenant(ctx, tenantID, req.ClientID)
	if err != nil {
		return nil, err
	}
	return &service.RotateAppSecretResponse{ClientSecret: app.ClientSecret, Timestamp: time.Now()}, nil
}

func (s *appCredentialsIAM) ValidateAppCredentials(ctx context.Context, req *service.ValidateAppCredentialsRequest) (*service.ValidateAppCredentialsResponse, error) {
	tenantID, err := tenantctx.Target(ctx, "iam.ValidateAppCredentials", req.TenantID)
	if err != nil {
		return nil, err
	}
	valid, err := s.apps.ValidateClientCredentialsInTenant(ctx, tenantID, req.ClientID, req.ClientSecret)
	if err != nil {
		return nil, err
	}
	return &service.ValidateAppCredentialsResponse{Valid: valid}, nil
}

// appCredentialsBaaS adds the IAM service to the mock service.
type appCredentialsBaaS struct {
	*testutil.MockQuicBaaS
	iam service.IAMService
}

func (b *appCredentialsBaaS) IAM() service.IAMService { return b.iam }

// TestTransport_ValidateAppCredentials runs the shared scenario through a real
// MCP server into the server's own IAM tools.
func TestTransport_ValidateAppCredentials(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	fixture := appcredstest.New(t)
	registry := mcpapi.NewToolRegistry(&appCredentialsBaaS{
		MockQuicBaaS: testutil.NewMockQuicBaaS(),
		iam:          &appCredentialsIAM{apps: fixture.Apps},
	}, log)

	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	for _, method := range []string{"RotateSecret", "ValidateCredentials"} {
		srv.AddTool(mcpgo.NewTool(mcp.ToolName("quicbaas.IAM.App", method)),
			func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
				ctx = tenantctx.WithTenant(ctx, appcredstest.Tenant)
				result, err := registry.ExecuteTool(ctx, req.Params.Name, req.GetArguments())
				if err != nil {
					return mcpgo.NewToolResultError(err.Error()), nil
				}
				raw, err := json.Marshal(result)
				if err != nil {
					return mcpgo.NewToolResultError(err.Error()), nil
				}
				return mcpgo.NewToolResultText(string(raw)), nil
			})
	}
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	defer httpSrv.Close()

	// The server hashes the presented secret, which is slow on a loaded host.
	tr, err := mcp.New(&transport.Config{Address: httpSrv.URL, Timeout: 60 * time.Second}, mcp.WithInsecurePlaintextCredentials())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer tr.Close()
	fixture.Check(context.Background(), t, iamsdk.NewAppClient(tr))
}
