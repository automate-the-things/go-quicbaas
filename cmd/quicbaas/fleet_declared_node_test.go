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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// fakeDeclaredNodeClient records the request of each declaration verb and
// fails each with err when it is set; the embedded nil OrchestratorClient
// panics if a command reaches past them.
type fakeDeclaredNodeClient struct {
	OrchestratorClient
	sent   []interface{}
	err    error
	closed bool
}

var declaredEdge = &orchestratorSDK.FleetNodeDeclaration{
	ID: "d1", TenantID: "acme", Name: "edge-1", DNSNames: []string{"edge-1.example.com", "edge.example.com"},
	CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
}

func (f *fakeDeclaredNodeClient) Close() error { f.closed = true; return nil }

func (f *fakeDeclaredNodeClient) DeclareFleetNode(_ context.Context, req *orchestratorSDK.DeclareFleetNodeRequest) (*orchestratorSDK.FleetNodeDeclaration, error) {
	f.sent = append(f.sent, req)
	return declaredEdge, f.err
}

func (f *fakeDeclaredNodeClient) GetFleetNodeDeclaration(_ context.Context, req *orchestratorSDK.GetFleetNodeDeclarationRequest) (*orchestratorSDK.FleetNodeDeclaration, error) {
	f.sent = append(f.sent, req)
	return declaredEdge, f.err
}

func (f *fakeDeclaredNodeClient) ListFleetNodeDeclarations(_ context.Context, req *orchestratorSDK.ListFleetNodeDeclarationsRequest) (*orchestratorSDK.ListFleetNodeDeclarationsResponse, error) {
	f.sent = append(f.sent, req)
	return &orchestratorSDK.ListFleetNodeDeclarationsResponse{Declarations: []*orchestratorSDK.FleetNodeDeclaration{declaredEdge}}, f.err
}

func (f *fakeDeclaredNodeClient) DeleteFleetNodeDeclaration(_ context.Context, req *orchestratorSDK.DeleteFleetNodeDeclarationRequest) (*orchestratorSDK.DeleteFleetNodeDeclarationResponse, error) {
	f.sent = append(f.sent, req)
	return &orchestratorSDK.DeleteFleetNodeDeclarationResponse{ID: req.ID, Deleted: true}, f.err
}

// The CLI's own client carries the verbs.
var _ fleetDeclaredNodeClient = (*sdkOrchestratorClient)(nil)

// The desktop build hands the shared mock to code that takes the whole SDK
// client; this check fails every build when the mock misses a verb.
var _ orchestratorSDK.Client = (*mockOrchestratorClient)(nil)

// errMockNoDeclaredNodes is the shared mock's answer to each declaration
// verb: the tests of the verbs use fakeDeclaredNodeClient.
var errMockNoDeclaredNodes = stderrors.New("mockOrchestratorClient serves no fleet node declarations")

func (m *mockOrchestratorClient) DeclareFleetNode(context.Context, *orchestratorSDK.DeclareFleetNodeRequest) (*orchestratorSDK.FleetNodeDeclaration, error) {
	return nil, errMockNoDeclaredNodes
}

func (m *mockOrchestratorClient) GetFleetNodeDeclaration(context.Context, *orchestratorSDK.GetFleetNodeDeclarationRequest) (*orchestratorSDK.FleetNodeDeclaration, error) {
	return nil, errMockNoDeclaredNodes
}

func (m *mockOrchestratorClient) ListFleetNodeDeclarations(context.Context, *orchestratorSDK.ListFleetNodeDeclarationsRequest) (*orchestratorSDK.ListFleetNodeDeclarationsResponse, error) {
	return nil, errMockNoDeclaredNodes
}

func (m *mockOrchestratorClient) DeleteFleetNodeDeclaration(context.Context, *orchestratorSDK.DeleteFleetNodeDeclarationRequest) (*orchestratorSDK.DeleteFleetNodeDeclarationResponse, error) {
	return nil, errMockNoDeclaredNodes
}

// runDeclaredNode runs `fleet declared-node <args>` on a fresh command tree,
// so no flag value leaks between cases.
func runDeclaredNode(t *testing.T, args ...string) error {
	t.Helper()
	declaredNodeDNSNames, declaredNodeName = nil, ""
	cmd := newFleetDeclaredNodeCommand()
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return cmd.Execute()
}

// Each verb sends the tenant and its arguments, and a client error comes back.
func TestFleetDeclaredNodeCommands(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want interface{}
	}{
		{"declare", []string{"declare", "edge-1", "--dns-name", "edge-1.example.com", "--dns-name", "edge.example.com"},
			&orchestratorSDK.DeclareFleetNodeRequest{TenantID: "acme", Name: "edge-1", DNSNames: []string{"edge-1.example.com", "edge.example.com"}}},
		{"declare with no dns name", []string{"declare", "edge-1"},
			&orchestratorSDK.DeclareFleetNodeRequest{TenantID: "acme", Name: "edge-1"}},
		{"list", []string{"list"}, &orchestratorSDK.ListFleetNodeDeclarationsRequest{TenantID: "acme"}},
		{"list by name", []string{"list", "--name", "edge-1"}, &orchestratorSDK.ListFleetNodeDeclarationsRequest{TenantID: "acme", Name: "edge-1"}},
		{"get", []string{"get", "d1"}, &orchestratorSDK.GetFleetNodeDeclarationRequest{TenantID: "acme", ID: "d1"}},
		{"delete", []string{"delete", "d1"}, &orchestratorSDK.DeleteFleetNodeDeclarationRequest{TenantID: "acme", ID: "d1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeDeclaredNodeClient{}
			withFakePlacement(t, fake)
			if err := runDeclaredNode(t, tc.args...); err != nil {
				t.Fatalf("%v: %v", tc.args, err)
			}
			if !reflect.DeepEqual(fake.sent, []interface{}{tc.want}) {
				t.Fatalf("%v sent %+v, want %+v", tc.args, fake.sent, tc.want)
			}
			if !fake.closed {
				t.Fatal("the client was not closed")
			}

			fake.err = stderrors.New("the server refused")
			if err := runDeclaredNode(t, tc.args...); !stderrors.Is(err, fake.err) {
				t.Fatalf("%v with a failing client: %v, want the client's error", tc.args, err)
			}
		})
	}
}

func TestFleetDeclaredNodeRefusesBeforeTheClient(t *testing.T) {
	fake := &fakeDeclaredNodeClient{}
	withFakePlacement(t, fake)
	for _, args := range [][]string{{"declare"}, {"get"}, {"delete"}, {"declare", "a", "b"}, {"list", "a"}} {
		if err := runDeclaredNode(t, args...); err == nil {
			t.Errorf("%v: want a usage error", args)
		}
	}
	if len(fake.sent) != 0 {
		t.Errorf("a refused command reached the client: %+v", fake.sent)
	}

	withFakePlacement(t, &closeOnlyClient{OrchestratorClient: fake})
	for _, args := range [][]string{{"declare", "edge-1"}, {"list"}, {"get", "d1"}, {"delete", "d1"}} {
		if err := runDeclaredNode(t, args...); err == nil || !strings.Contains(err.Error(), "declaration") {
			t.Errorf("%v on a client without the verbs: %v, want a configuration error", args, err)
		}
	}
}

// declaredNodeServer answers the four REST routes from the real declaration
// service as a caller of the tenant *caller; a caller who does not manage
// nodes is refused every write, as the server's authorizer does.
func declaredNodeServer(t *testing.T, caller *string, manages *bool) *httptest.Server {
	t.Helper()
	svc := service.NewFleetNodeDeclarationService()
	if err := svc.(service.FleetNodeDeclarationBinder).BindFleetNodeDeclarations(orchestration.NewMemoryTaskKV()); err != nil {
		t.Fatalf("BindFleetNodeDeclarations: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && !*manages {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ctx, tenantID := tenantctx.WithTenant(r.Context(), *caller), r.URL.Query().Get("tenant_id")
		id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v1/fleet/declared-nodes"), "/")
		var out interface{}
		var err error
		switch {
		case r.Method == http.MethodPost:
			var req service.DeclareFleetNodeRequest
			if err = json.NewDecoder(r.Body).Decode(&req); err == nil {
				out, err = svc.DeclareFleetNode(ctx, tenantID, &req)
			}
		case r.Method == http.MethodDelete:
			if err = svc.DeleteFleetNodeDeclaration(ctx, tenantID, id); err == nil {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		case id != "":
			out, err = svc.GetFleetNodeDeclaration(ctx, tenantID, id)
		default:
			var all []service.FleetNodeDeclaration
			all, err = svc.ListFleetNodeDeclarations(ctx, tenantID)
			out = map[string]interface{}{"declarations": all}
		}
		switch {
		case stderrors.Is(err, service.ErrFleetNodeDeclarationNotFound):
			w.WriteHeader(http.StatusNotFound)
		case err != nil:
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The commands work through the SDK's REST transport on the tenant's own
// nodes. A caller without the permission is refused, and another tenant's
// node is neither listed, shown nor deleted.
func TestFleetDeclaredNodeCommandsAgainstAServer(t *testing.T) {
	caller, manages := "acme", true
	srv := declaredNodeServer(t, &caller, &manages)
	withFakePlacement(t, nil)
	// A command closes its client, so each one opens its own.
	orchestratorClientFactory = func() (OrchestratorClient, error) { return newRESTOrchestratorClient(t, srv), nil }
	run := func(args ...string) (string, error) {
		t.Helper()
		var err error
		out := captureStdoutOutput(func() { err = runDeclaredNode(t, args...) })
		return out, err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}

	var node orchestratorSDK.FleetNodeDeclaration
	if err := json.Unmarshal([]byte(must("declare", "edge-1")), &node); err != nil || node.ID == "" || node.TenantID != "acme" {
		t.Fatalf("declare printed %+v, %v; want edge-1 of acme with an id", node, err)
	}

	manages = false
	for _, args := range [][]string{{"declare", "edge-2"}, {"delete", node.ID}} {
		if out, err := run(args...); !sdkerrors.IsForbidden(err) || out != "" {
			t.Errorf("%v without the permission: %v, printed %q; want forbidden and no output", args, err, out)
		}
	}
	manages = true

	caller, globalTenantID = "globex", "globex"
	if out := must("list"); strings.Contains(out, node.ID) || strings.Contains(out, "edge-1") {
		t.Errorf("list as another tenant shows the node: %s", out)
	}
	for _, args := range [][]string{{"get", node.ID}, {"delete", node.ID}} {
		if out, err := run(args...); !sdkerrors.IsNotFound(err) || out != "" {
			t.Errorf("%v as another tenant: %v, printed %q; want not found and no output", args, err, out)
		}
	}
	caller, globalTenantID = "acme", "acme"

	for _, args := range [][]string{{"get", node.ID}, {"list"}} {
		if out := must(args...); !strings.Contains(out, node.ID) {
			t.Errorf("%v does not show the tenant's own node: %s", args, out)
		}
	}
	must("delete", node.ID)
	if _, err := run("get", node.ID); !sdkerrors.IsNotFound(err) {
		t.Errorf("get after the delete: %v, want not found", err)
	}
}

func TestFormatFleetDeclaredNodes(t *testing.T) {
	list := &orchestratorSDK.ListFleetNodeDeclarationsResponse{Declarations: []*orchestratorSDK.FleetNodeDeclaration{declaredEdge}}
	deleted := &orchestratorSDK.DeleteFleetNodeDeclarationResponse{ID: "d1", Deleted: true}
	const table = "ID  NAME    DNS NAMES                            CREATED\n" +
		"d1  edge-1  edge-1.example.com,edge.example.com  2026-12-01T10:00:00Z\n"
	for _, tc := range []struct {
		name, format string
		in           interface{}
		want         string
	}{
		{"declaration table", "table", declaredEdge, table},
		{"list table", "table", list, table},
		{"delete table", "table", deleted, "Deleted:  d1\n"},
		{"delete json", "json", deleted, "{\n  \"id\": \"d1\",\n  \"deleted\": true\n}\n"},
		{"list json", "json", list, `{
  "declarations": [
    {
      "id": "d1",
      "tenant_id": "acme",
      "name": "edge-1",
      "dns_names": [
        "edge-1.example.com",
        "edge.example.com"
      ],
      "created_at": "2026-12-01T10:00:00Z"
    }
  ]
}
`},
		{"declaration yaml", "yaml", declaredEdge, `created_at: "2026-12-01T10:00:00Z"
dns_names:
    - edge-1.example.com
    - edge.example.com
id: d1
name: edge-1
tenant_id: acme
`},
	} {
		var out bytes.Buffer
		if err := formatFleetDeclaredNodes(tc.in, tc.format, &out); err != nil || out.String() != tc.want {
			t.Errorf("%s = %v\n%s\nwant\n%s", tc.name, err, out.String(), tc.want)
		}
	}
	if err := formatFleetDeclaredNodes(list, "nope", &bytes.Buffer{}); err == nil {
		t.Error("an unknown format: want an error")
	}
	if err := formatFleetDeclaredNodes("nope", "table", &bytes.Buffer{}); err == nil {
		t.Error("an unknown answer: want an error")
	}
}
