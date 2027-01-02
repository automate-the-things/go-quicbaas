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
	"context"
	"reflect"
	"strconv"
	"testing"
	"time"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	psclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/parameterstore"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

var psWhen = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

// psNanos is psWhen as the wire's Unix nanoseconds, in protojson's int64
// string form.
var psNanos = strconv.FormatInt(psWhen.UnixNano(), 10)

// psTool is the tool the node derives from a ParameterStore gRPC method.
func psTool(method string) string {
	return "quicbaas_parameterstore_v1_ParameterStore_" + method
}

// psResultParameter is one parameter in the protojson form the derived tool
// answers, with every field populated.
func psResultParameter() map[string]interface{} {
	return map[string]interface{}{
		"path":         "/app/db/host",
		"value":        "ZGItcHJpbWFyeQ==", // "db-primary"
		"type":         "PARAMETER_TYPE_STRING",
		"description":  "database host",
		"tags":         map[string]interface{}{"env": "prod"},
		"encrypted":    true,
		"kmsKeyId":     "key-1",
		"expiresAt":    psNanos,
		"auditEnabled": true,
		"createdAt":    psNanos,
		"updatedAt":    psNanos,
		"createdBy":    "alice",
		"updatedBy":    "bob",
	}
}

// assertPSParameter checks that every field of psResultParameter arrived.
func assertPSParameter(t *testing.T, p *psclient.ParameterValue) {
	t.Helper()
	if p == nil {
		t.Fatal("parameter is nil")
	}
	if p.Path != "/app/db/host" || string(p.Value) != "db-primary" || p.Type != "string" ||
		p.Description != "database host" || !reflect.DeepEqual(p.Tags, map[string]string{"env": "prod"}) ||
		!p.IsEncrypted || p.KMSKeyID != "key-1" || !p.AuditEnabled ||
		p.CreatedBy != "alice" || p.UpdatedBy != "bob" {
		t.Errorf("parameter = %+v", p)
	}
	if p.ExpiresAt == nil || !p.ExpiresAt.Equal(psWhen) || !p.CreatedAt.Equal(psWhen) || !p.UpdatedAt.Equal(psWhen) {
		t.Errorf("parameter times: expires=%v created=%v updated=%v", p.ExpiresAt, p.CreatedAt, p.UpdatedAt)
	}
}

// assertPSArgs checks the tool received exactly want.
func assertPSArgs(want map[string]interface{}) func(t *testing.T, args map[string]interface{}) {
	return func(t *testing.T, args map[string]interface{}) {
		if !reflect.DeepEqual(args, want) {
			t.Errorf("tool arguments = %v, want %v", args, want)
		}
	}
}

// TestParameterStoreMCP_RoundTrip drives each ParameterStore verb through the
// SDK client and the MCP transport to the tool the node derives from its gRPC
// method, asserting the request message's protojson arguments and every
// field of the typed result.
func TestParameterStoreMCP_RoundTrip(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name   string
		exp    mcpToolExpectation
		invoke func(t *testing.T, c psclient.Client)
	}{
		{
			name: "GetParameter",
			exp: mcpToolExpectation{
				wantTool:   psTool("GetParameter"),
				assertArgs: assertPSArgs(map[string]interface{}{"path": "/app/db/host", "withDecryption": true}),
				result:     map[string]interface{}{"parameter": psResultParameter(), "timestamp": psNanos},
			},
			invoke: func(t *testing.T, c psclient.Client) {
				resp, err := c.GetParameter(ctx, &psclient.GetParameterRequest{Path: "/app/db/host", WithDecryption: true})
				if err != nil {
					t.Fatalf("GetParameter: %v", err)
				}
				assertPSParameter(t, resp.Parameter)
				if !resp.Timestamp.Equal(psWhen) {
					t.Errorf("Timestamp = %v", resp.Timestamp)
				}
			},
		},
		{
			name: "SetParameter",
			exp: mcpToolExpectation{
				wantTool: psTool("SetParameter"),
				opts:     []Option{WithInsecurePlaintextCredentials()},
				assertArgs: assertPSArgs(map[string]interface{}{
					"path": "/app/db/host", "value": "ZGItcHJpbWFyeQ==", "type": "PARAMETER_TYPE_STRING",
					"description": "database host", "kmsKeyId": "key-1", "tags": map[string]interface{}{"env": "prod"},
					"ttlSeconds": "3600", "auditEnabled": true, "overwrite": true,
				}),
				result: map[string]interface{}{"path": "/app/db/host", "created": true, "timestamp": psNanos},
			},
			invoke: func(t *testing.T, c psclient.Client) {
				resp, err := c.SetParameter(ctx, &psclient.SetParameterRequest{
					Path: "/app/db/host", Value: []byte("db-primary"), Type: "string",
					Description: "database host", KMSKeyID: "key-1", Tags: map[string]string{"env": "prod"},
					TTLSeconds: 3600, AuditEnabled: true, Overwrite: true,
				})
				if err != nil {
					t.Fatalf("SetParameter: %v", err)
				}
				if resp.Path != "/app/db/host" || !resp.Created || !resp.Timestamp.Equal(psWhen) {
					t.Errorf("response = %+v", resp)
				}
			},
		},
		{
			name: "DeleteParameter",
			exp: mcpToolExpectation{
				wantTool:   psTool("DeleteParameter"),
				assertArgs: assertPSArgs(map[string]interface{}{"path": "/app/db/host"}),
				result:     map[string]interface{}{"path": "/app/db/host", "deleted": true, "timestamp": psNanos},
			},
			invoke: func(t *testing.T, c psclient.Client) {
				resp, err := c.DeleteParameter(ctx, &psclient.DeleteParameterRequest{Path: "/app/db/host"})
				if err != nil {
					t.Fatalf("DeleteParameter: %v", err)
				}
				if resp.Path != "/app/db/host" || !resp.Deleted || !resp.Timestamp.Equal(psWhen) {
					t.Errorf("response = %+v", resp)
				}
			},
		},
		{
			name: "ListParameters",
			exp: mcpToolExpectation{
				wantTool: psTool("ListParameters"),
				assertArgs: assertPSArgs(map[string]interface{}{
					"prefix": "/app/", "recursive": true, "withDecryption": true, "withValues": true,
					"limit": float64(10), "cursor": "c1",
				}),
				result: map[string]interface{}{
					"parameters": []interface{}{psResultParameter()}, "nextCursor": "c2", "hasMore": true,
					"totalCount": "1", "timestamp": psNanos,
				},
			},
			invoke: func(t *testing.T, c psclient.Client) {
				resp, err := c.ListParameters(ctx, &psclient.ListParametersRequest{
					Prefix: "/app/", Recursive: true, WithDecryption: true, WithValues: true, Limit: 10, Cursor: "c1",
				})
				if err != nil {
					t.Fatalf("ListParameters: %v", err)
				}
				if len(resp.Parameters) != 1 {
					t.Fatalf("parameters = %d", len(resp.Parameters))
				}
				assertPSParameter(t, resp.Parameters[0])
				if resp.NextCursor != "c2" || !resp.HasMore || resp.TotalCount != 1 || !resp.Timestamp.Equal(psWhen) {
					t.Errorf("response = %+v", resp)
				}
			},
		},
		{
			name: "SearchByTags",
			exp: mcpToolExpectation{
				wantTool: psTool("SearchByTags"),
				assertArgs: assertPSArgs(map[string]interface{}{
					"tags": map[string]interface{}{"env": "prod"}, "prefix": "/app/", "withValues": true,
					"withDecryption": true, "limit": float64(5), "cursor": "c1",
				}),
				result: map[string]interface{}{
					"parameters": []interface{}{psResultParameter()}, "nextCursor": "c2", "hasMore": true, "timestamp": psNanos,
				},
			},
			invoke: func(t *testing.T, c psclient.Client) {
				resp, err := c.SearchByTags(ctx, &psclient.SearchByTagsRequest{
					Tags: map[string]string{"env": "prod"}, Prefix: "/app/", WithValues: true, WithDecryption: true, Limit: 5, Cursor: "c1",
				})
				if err != nil {
					t.Fatalf("SearchByTags: %v", err)
				}
				if len(resp.Parameters) != 1 {
					t.Fatalf("parameters = %d", len(resp.Parameters))
				}
				assertPSParameter(t, resp.Parameters[0])
				if resp.NextCursor != "c2" || !resp.HasMore || !resp.Timestamp.Equal(psWhen) {
					t.Errorf("response = %+v", resp)
				}
			},
		},
		{
			name: "GetParameters",
			exp: mcpToolExpectation{
				wantTool:   psTool("GetParameters"),
				assertArgs: assertPSArgs(map[string]interface{}{"paths": []interface{}{"/app/db/host", "/b"}, "withDecryption": true}),
				result: map[string]interface{}{
					"parameters": []interface{}{psResultParameter()}, "errors": map[string]interface{}{"/b": "not found"}, "timestamp": psNanos,
				},
			},
			invoke: func(t *testing.T, c psclient.Client) {
				resp, err := c.GetParameters(ctx, &psclient.GetParametersRequest{Paths: []string{"/app/db/host", "/b"}, WithDecryption: true})
				if err != nil {
					t.Fatalf("GetParameters: %v", err)
				}
				if len(resp.Parameters) != 1 {
					t.Fatalf("parameters = %d", len(resp.Parameters))
				}
				assertPSParameter(t, resp.Parameters[0])
				if !reflect.DeepEqual(resp.Errors, map[string]string{"/b": "not found"}) || !resp.Timestamp.Equal(psWhen) {
					t.Errorf("response = %+v", resp)
				}
			},
		},
		{
			name: "SetParameters",
			exp: mcpToolExpectation{
				wantTool: psTool("SetParameters"),
				opts:     []Option{WithInsecurePlaintextCredentials()},
				assertArgs: assertPSArgs(map[string]interface{}{"parameters": []interface{}{
					map[string]interface{}{"path": "/a", "value": "MQ==", "type": "PARAMETER_TYPE_NUMBER", "overwrite": true},
					map[string]interface{}{"path": "/b", "value": "//4=", "type": "PARAMETER_TYPE_BINARY"},
				}}),
				result: map[string]interface{}{"results": []interface{}{
					map[string]interface{}{"path": "/a", "created": true, "success": true},
					map[string]interface{}{"path": "/b", "error": "denied"},
				}, "timestamp": psNanos},
			},
			invoke: func(t *testing.T, c psclient.Client) {
				resp, err := c.SetParameters(ctx, &psclient.SetParametersRequest{Parameters: []*psclient.SetParameterRequest{
					{Path: "/a", Value: []byte("1"), Type: "number", Overwrite: true},
					{Path: "/b", Value: []byte{0xff, 0xfe}, Type: "binary"},
				}})
				if err != nil {
					t.Fatalf("SetParameters: %v", err)
				}
				want := []*psclient.SetParameterResult{
					{Path: "/a", Created: true, Success: true},
					{Path: "/b", Error: "denied"},
				}
				if !reflect.DeepEqual(resp.Results, want) || !resp.Timestamp.Equal(psWhen) {
					t.Errorf("response = %+v", resp)
				}
			},
		},
		{
			name: "DeleteParameters",
			exp: mcpToolExpectation{
				wantTool:   psTool("DeleteParameters"),
				assertArgs: assertPSArgs(map[string]interface{}{"paths": []interface{}{"/a", "/b"}}),
				result: map[string]interface{}{"results": []interface{}{
					map[string]interface{}{"path": "/a", "deleted": true},
					map[string]interface{}{"path": "/b", "error": "not found"},
				}, "deletedCount": 1, "timestamp": psNanos},
			},
			invoke: func(t *testing.T, c psclient.Client) {
				resp, err := c.DeleteParameters(ctx, &psclient.DeleteParametersRequest{Paths: []string{"/a", "/b"}})
				if err != nil {
					t.Fatalf("DeleteParameters: %v", err)
				}
				want := []*psclient.DeleteParameterResult{
					{Path: "/a", Deleted: true},
					{Path: "/b", Error: "not found"},
				}
				if !reflect.DeepEqual(resp.Results, want) || resp.DeletedCount != 1 || !resp.Timestamp.Equal(psWhen) {
					t.Errorf("response = %+v", resp)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, tt.exp)
			defer cleanup()
			tt.invoke(t, psclient.NewClient(tr))
		})
	}
}

// TestParameterStoreMCP_BadInput checks each verb refuses a request it cannot
// encode with a typed InvalidInput before any tool is called.
func TestParameterStoreMCP_BadInput(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: psTool("GetParameter"),
		assertArgs: func(t *testing.T, _ map[string]interface{}) {
			t.Error("a refused request must not reach the tool")
		},
	})
	defer cleanup()

	tests := []struct {
		method string
		req    interface{}
	}{
		{"GetParameter", &psclient.DeleteParameterRequest{Path: "/a"}},
		{"SetParameter", "wrong"},
		{"DeleteParameter", (*psclient.DeleteParameterRequest)(nil)},
		{"ListParameters", &psclient.ListParametersRequest{Limit: -1}},
		{"SearchByTags", &psclient.ListParametersRequest{}},
		{"GetParameters", &psclient.DeleteParametersRequest{}},
		{"SetParameters", &psclient.SetParametersRequest{Parameters: []*psclient.SetParameterRequest{nil}}},
		{"DeleteParameters", &psclient.GetParametersRequest{}},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			_, err := tr.Request(context.Background(), parameterStoreServiceName, tt.method, tt.req)
			if !sdkerrors.IsInvalidInput(err) {
				t.Errorf("err = %v, want InvalidInput", err)
			}
		})
	}
}

// TestParameterStoreMCP_UnknownMethod checks a method outside the closed set
// fails fast with a typed Unimplemented.
func TestParameterStoreMCP_UnknownMethod(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: psTool("GetParameter")})
	defer cleanup()

	_, err := tr.Request(context.Background(), parameterStoreServiceName, "RotateParameter", &psclient.GetParameterRequest{})
	if !sdkerrors.IsUnimplemented(err) {
		t.Errorf("err = %v, want Unimplemented", err)
	}
}

// TestParameterStoreMCP_OptionalArgsOmitted checks unset optional fields are
// left out so the server applies its defaults (limit 100, no cursor).
func TestParameterStoreMCP_OptionalArgsOmitted(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool:   psTool("ListParameters"),
		assertArgs: assertPSArgs(map[string]interface{}{"prefix": "/app/"}),
		result:     map[string]interface{}{},
	})
	defer cleanup()

	resp, err := psclient.NewClient(tr).ListParameters(context.Background(), &psclient.ListParametersRequest{Prefix: "/app/"})
	if err != nil {
		t.Fatalf("ListParameters: %v", err)
	}
	if len(resp.Parameters) != 0 || resp.HasMore || !resp.Timestamp.IsZero() {
		t.Errorf("response = %+v", resp)
	}
}

// TestParameterStoreMCP_ToolError checks a tool error reaches the caller as
// the typed error the server's code names.
func TestParameterStoreMCP_ToolError(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool:      psTool("GetParameter"),
		result:        map[string]interface{}{"error": "parameter not found"},
		toolError:     true,
		toolErrorCode: MCPResourceNotFound,
	})
	defer cleanup()

	_, err := psclient.NewClient(tr).GetParameter(context.Background(), &psclient.GetParameterRequest{Path: "/missing"})
	if !sdkerrors.IsNotFound(err) {
		t.Errorf("err = %v, want NotFound", err)
	}
}

// TestParameterStoreMCP_ToolNames pins each method to the tool the node
// derives from its gRPC method; the contract test in pkg/api/mcp checks them
// against the node's derived tools.
func TestParameterStoreMCP_ToolNames(t *testing.T) {
	want := map[string]string{
		"GetParameter":     pb.ParameterStore_GetParameter_FullMethodName,
		"SetParameter":     pb.ParameterStore_SetParameter_FullMethodName,
		"DeleteParameter":  pb.ParameterStore_DeleteParameter_FullMethodName,
		"ListParameters":   pb.ParameterStore_ListParameters_FullMethodName,
		"SearchByTags":     pb.ParameterStore_SearchByTags_FullMethodName,
		"GetParameters":    pb.ParameterStore_GetParameters_FullMethodName,
		"SetParameters":    pb.ParameterStore_SetParameters_FullMethodName,
		"DeleteParameters": pb.ParameterStore_DeleteParameters_FullMethodName,
	}
	for method, fullMethod := range want {
		if got := ToolName(parameterStoreServiceName, method); got != psTool(method) || got != derivedToolName(fullMethod) {
			t.Errorf("ToolName(%q) = %q, want %q", method, got, psTool(method))
		}
	}
}
