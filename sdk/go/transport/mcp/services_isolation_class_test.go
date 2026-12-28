//go:build mcp

// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	qrdbmcp "github.com/jeremyhahn/go-qrdb/pkg/api/mcp"
	qrdbapimodule "github.com/jeremyhahn/go-qrdb/pkg/apimodule"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/apimodule"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// servicesOverMCP drives the SDK's MCP transport against the tools go-qrdb's
// MCP server derives from this repository's module, registered as a node
// registers it, over a real service plane. Every call is one of tenant acme.
func servicesOverMCP(t *testing.T) (func(method string, req interface{}) (interface{}, error), *serviceplanetest.Runtime) {
	t.Helper()
	rt := serviceplanetest.NewRuntime(t)
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	services := service.NewServicesService(rt.Resolver(t))
	facade := mocks.NewMockQuicBaaS()
	facade.ServicesServiceFunc = func() service.ServicesService { return services }
	backend := mcpapi.NewServer(facade, mcpapi.DefaultConfig(), log)
	module, err := apimodule.NewModule(func() service.QuicBaaS { return facade }, log,
		apimodule.WithMCPServer(func() *mcpapi.Server { return backend }))
	if err != nil {
		t.Fatal(err)
	}
	node := qrdbmcp.NewServer(nil, nil, "", qrdbmcp.WithServiceModules([]qrdbapimodule.ServiceModule{module}))
	httpSrv := servertest.NewTestStreamableHTTPServer(node.MCPServer(),
		mcpserver.WithHTTPContextFunc(func(ctx context.Context, _ *http.Request) context.Context {
			return tenantctx.WithTenant(ctx, "acme")
		}))
	t.Cleanup(httpSrv.Close)
	tr, err := mcptransport.New(&transport.Config{Address: httpSrv.URL, Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return func(method string, req interface{}) (interface{}, error) {
		return tr.Request(context.Background(), servicesclient.ServiceName, method, req)
	}, rt
}

// TestServices_DeployIsolationClass: a manifest without a class deploys as it
// did before the field existed, an alias is refused as a failed precondition
// by a launcher that does not enforce its class and arrives as it was signed at
// one that does, and an unknown class is refused with the typed error of an
// invalid input.
func TestServices_DeployIsolationClass(t *testing.T) {
	call, rt := servicesOverMCP(t)
	deploy := func(t *testing.T, name string, class serviceplane.IsolationClass) (*servicesclient.Record, error) {
		t.Helper()
		sm := rt.SignIsolationClass(t, "acme", name, class)
		out, err := call("Deploy", &servicesclient.DeployRequest{Manifest: &servicesclient.SignedManifest{Payload: sm.Payload, KeyID: sm.KeyID, Signature: sm.Signature}})
		if err != nil {
			return nil, err
		}
		return out.(*servicesclient.Record), nil
	}

	t.Run("default", func(t *testing.T) {
		rec, err := deploy(t, "plain", "")
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(rec.Manifest, &doc); err != nil {
			t.Fatalf("manifest %s: %v", rec.Manifest, err)
		}
		if string(doc["name"]) != `"plain"` {
			t.Fatalf("manifest %s is not the one deployed", rec.Manifest)
		}
		if class, ok := doc["isolationClass"]; ok {
			t.Fatalf("a manifest without a class came back with isolationClass %s", class)
		}
	})
	t.Run("alias the launcher does not enforce", func(t *testing.T) {
		rec, err := deploy(t, "unsealed", "kata-qemu-snp")
		if err == nil {
			t.Fatalf("a confidential-vm unit deployed on a launcher that does not enforce the class: %+v", rec)
		}
		if !strings.Contains(err.Error(), "does not enforce class") {
			t.Errorf("error %q does not name the class not enforced", err)
		}
		if sdkerrors.Code(err) != sdkerrors.CodePreconditionFailed {
			t.Errorf("error %v is not a failed precondition", err)
		}
		if got := rt.Launcher.Launched(); slices.Contains(got, "acme/unsealed") {
			t.Errorf("a refused unit was launched: %v", got)
		}
	})
	t.Run("alias", func(t *testing.T) {
		rt.Launcher.Enforce(serviceplane.IsolationConfidentialVM)
		rec, err := deploy(t, "sealed", "kata-qemu-snp")
		if err != nil {
			t.Fatal(err)
		}
		var m serviceplane.Manifest
		if err := json.Unmarshal(rec.Manifest, &m); err != nil {
			t.Fatalf("manifest %s: %v", rec.Manifest, err)
		}
		if m.IsolationClass != "kata-qemu-snp" {
			t.Fatalf("isolation class = %q, want kata-qemu-snp as signed", m.IsolationClass)
		}
		if class, err := serviceplane.ResolveIsolationClass(m.IsolationClass); err != nil || class != serviceplane.IsolationConfidentialVM {
			t.Fatalf("resolved class = %q, %v, want %q", class, err, serviceplane.IsolationConfidentialVM)
		}
	})
	t.Run("unknown", func(t *testing.T) {
		rec, err := deploy(t, "odd", "vm")
		if err == nil {
			t.Fatalf("an unknown isolation class deployed: %+v", rec)
		}
		if !strings.Contains(err.Error(), "isolationClass") {
			t.Errorf("error %q does not name isolationClass", err)
		}
		if !sdkerrors.IsInvalidInput(err) {
			t.Errorf("error %v is not an invalid input", err)
		}
	})
}
