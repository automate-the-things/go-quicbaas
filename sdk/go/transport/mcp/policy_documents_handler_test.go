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

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"reflect"
	"strconv"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestPolicyDocumentsMCP_RoutesBothVerbs proves Put and Get reach their
// tools with the request's JSON names as arguments and decode the answer.
func TestPolicyDocumentsMCP_RoutesBothVerbs(t *testing.T) {
	result := map[string]interface{}{
		"tenant": "t1", "kind": "admission", "name": "n", "version": 2,
		"spec": map[string]interface{}{"intake": "open"}, "key_id": "k1",
	}
	cases := []struct {
		tool     string
		call     func(policydocuments.Client) (*policydocuments.Document, error)
		wantArgs map[string]interface{}
	}{
		{"quicbaas_policy_documents_put",
			func(c policydocuments.Client) (*policydocuments.Document, error) {
				return c.Put(context.Background(), &policydocuments.PutRequest{
					TenantID: "t1", Kind: "admission", Name: "n", Version: 2,
					Spec: json.RawMessage(`{"intake":"open"}`),
				})
			},
			map[string]interface{}{
				"tenant_id": "t1", "kind": "admission", "name": "n", "version": "2",
				"spec": `{"intake":"open"}`,
			}},
		{"quicbaas_policy_documents_get",
			func(c policydocuments.Client) (*policydocuments.Document, error) {
				return c.Get(context.Background(), &policydocuments.GetRequest{TenantID: "t1", Kind: "admission", Name: "n"})
			},
			map[string]interface{}{"tenant_id": "t1", "kind": "admission", "name": "n"}},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tc.tool,
				assertArgs: func(t *testing.T, args map[string]interface{}) {
					if !reflect.DeepEqual(args, tc.wantArgs) {
						t.Errorf("tool arguments = %v, want %v", args, tc.wantArgs)
					}
				},
				result: result,
			})
			defer cleanup()
			doc, err := tc.call(policydocuments.NewClient(tr))
			if err != nil {
				t.Fatalf("%s: %v", tc.tool, err)
			}
			if doc.Tenant != "t1" || doc.Kind != "admission" || doc.Name != "n" || doc.Version != 2 || doc.KeyID != "k1" {
				t.Errorf("document = %+v", doc)
			}
			var spec map[string]interface{}
			if err := json.Unmarshal(doc.Spec, &spec); err != nil || spec["intake"] != "open" {
				t.Errorf("spec = %s (%v)", doc.Spec, err)
			}
		})
	}
}

// TestPolicyDocumentsMCP_ExactNumbers proves a revision above 2^53 and
// MaxUint64 reach the tool as exact decimal strings, the spec as its JSON text
// unchanged, and that the answer's version and spec integers decode exactly.
func TestPolicyDocumentsMCP_ExactNumbers(t *testing.T) {
	const spec = `{"limit":9007199254740993,"max":18446744073709551615}`
	for _, version := range []uint64{9007199254740993, math.MaxUint64} {
		token := strconv.FormatUint(version, 10)
		t.Run(token, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: "quicbaas_policy_documents_put",
				assertArgs: func(t *testing.T, args map[string]interface{}) {
					if args["version"] != token || args["spec"] != spec {
						t.Errorf("tool arguments = %v, want version %s and spec %s", args, token, spec)
					}
				},
				result: map[string]interface{}{
					"tenant": "t1", "kind": "spend", "name": "cap", "version": json.Number(token),
					"spec": json.RawMessage(spec), "key_id": "k1",
				},
			})
			defer cleanup()
			doc, err := policydocuments.NewClient(tr).Put(context.Background(), &policydocuments.PutRequest{
				Kind: "spend", Name: "cap", Version: version, Spec: json.RawMessage(spec),
			})
			if err != nil {
				t.Fatalf("put: %v", err)
			}
			if doc.Version != version {
				t.Errorf("version = %d, want %d", doc.Version, version)
			}
			var buf bytes.Buffer
			if err := json.Compact(&buf, doc.Spec); err != nil || buf.String() != spec {
				t.Errorf("spec = %s (%v), want %s", doc.Spec, err, spec)
			}
		})
	}
}

// TestPolicyDocumentsMCP_RefusesBadRequests proves a wrong request type and
// an unknown method are refused before any tool is called.
func TestPolicyDocumentsMCP_RefusesBadRequests(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_policy_documents_get",
		assertArgs: func(t *testing.T, _ map[string]interface{}) {
			t.Error("a refused request must not reach the tool")
		},
	})
	defer cleanup()
	ctx := context.Background()
	for method := range policyDocumentVerbs {
		if _, err := tr.Request(ctx, policydocuments.ServiceName, method, "wrong"); !sdkerrors.IsInvalidInput(err) {
			t.Errorf("%s with a wrong request type: %v", method, err)
		}
	}
	if _, err := tr.Request(ctx, policydocuments.ServiceName, "Delete", &policydocuments.GetRequest{}); !sdkerrors.IsUnimplemented(err) {
		t.Errorf("unknown method: %v", err)
	}
}

// TestPolicyDocumentsMCP_CarriesEveryVerb proves every SDK verb has a tool,
// ToolName reports it, and the client accepts the MCP transport.
func TestPolicyDocumentsMCP_CarriesEveryVerb(t *testing.T) {
	iface := reflect.TypeOf((*policydocuments.Client)(nil)).Elem()
	for i := 0; i < iface.NumMethod(); i++ {
		verb := iface.Method(i).Name
		if _, ok := policyDocumentVerbs[verb]; !ok {
			t.Errorf("the MCP transport does not carry policydocuments.%s", verb)
		}
	}
	for method, verb := range policyDocumentVerbs {
		if got := ToolName(policydocuments.ServiceName, method); got != verb.tool {
			t.Errorf("ToolName(%q) = %q, want %q", method, got, verb.tool)
		}
	}
	if !isMCPPolicyDocumentsService(policydocuments.ServiceName) || isMCPPolicyDocumentsService("quicbaas.Prompts") {
		t.Error("isMCPPolicyDocumentsService misroutes")
	}
	var tr interface{} = &Transport{}
	capable, ok := tr.(policydocuments.CapableTransport)
	if !ok || !capable.SupportsPolicyDocuments() {
		t.Fatal("the MCP transport must declare the policy documents service")
	}
	// An empty kind is refused as invalid input, never as Unimplemented.
	_, err := policydocuments.NewClient(&Transport{}).Get(context.Background(), &policydocuments.GetRequest{Name: "n"})
	if sdkerrors.IsUnimplemented(err) || !sdkerrors.IsInvalidInput(err) {
		t.Errorf("client on the MCP transport: %v", err)
	}
}
