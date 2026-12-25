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
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/query"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestQueryMCP_Execute drives Execute through the SDK client to the
// quicbaas_query tool, which answers with one page per stream response.
func TestQueryMCP_Execute(t *testing.T) {
	calls := 0
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_query",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			calls++
			want := map[string]interface{}{"entityType": "users", "indexName": "email", "value": "a@example.com"}
			if !reflect.DeepEqual(args, want) {
				t.Errorf("tool arguments = %v, want %v", args, want)
			}
		},
		rawText: string(mustMarshalJSON([]*service.QueryResponse{
			{Entities: []*service.Entity{{EntityType: "users", ID: 1<<53 - 1, Data: []byte("first")}}},
			{Entities: []*service.Entity{{EntityType: "users", ID: 8, Data: []byte("second")}}},
		})),
	})
	defer cleanup()

	got, err := query.NewClient(tr).Execute(context.Background(), &query.QueryRequest{
		EntityType: "users", Index: "email", Value: "a@example.com", Operator: query.OpEqual,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	want := &query.QueryResponse{Results: []query.QueryResult{
		{Key: "9007199254740991", Value: []byte("first")},
		{Key: "8", Value: []byte("second")},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
	if calls != 1 {
		t.Errorf("tool calls = %d, want 1", calls)
	}
}

// TestQueryMCP_EmptyReplies checks each empty reply the tool can give is an
// empty result, and that each kind of value is sent as text.
func TestQueryMCP_EmptyReplies(t *testing.T) {
	tests := []struct {
		name    string
		reply   string
		value   interface{}
		wantArg string
	}{
		{"null", "null", []byte("open"), "open"},
		{"no pages", "[]", 42, "42"},
		{"page without entities", `[{"Entities":null,"TotalCount":0,"NextPageToken":""}]`, true, "true"},
		{"null page", "[null]", "open", "open"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: "quicbaas_query",
				assertArgs: func(t *testing.T, args map[string]interface{}) {
					if args["value"] != tt.wantArg {
						t.Errorf("value = %v, want %s", args["value"], tt.wantArg)
					}
				},
				rawText: tt.reply,
			})
			defer cleanup()
			got, err := query.NewClient(tr).Execute(context.Background(),
				&query.QueryRequest{EntityType: "users", Index: "status", Value: tt.value})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got.Results == nil || len(got.Results) != 0 || got.HasMore {
				t.Errorf("response = %+v, want empty, non-nil results", got)
			}
		})
	}
}

// TestQueryMCP_RoundedID checks an entity ID the tool may have rounded is an
// error, not a result with the wrong key.
func TestQueryMCP_RoundedID(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_query",
		rawText: string(mustMarshalJSON([]*service.QueryResponse{
			{Entities: []*service.Entity{{EntityType: "users", ID: 1 << 53, Data: []byte("v")}}},
		})),
	})
	defer cleanup()
	_, err := query.NewClient(tr).Execute(context.Background(), &query.QueryRequest{EntityType: "users", Index: "status", Value: "open"})
	if errors.Code(err) != errors.CodeInternal || !strings.Contains(err.Error(), "rounds") {
		t.Errorf("err = %v, want an internal error that names the rounding", err)
	}
}

// TestQueryMCP_RefusedBeforeAnyCall checks what the tool cannot carry is
// refused before the tool is called. The rows go to the transport itself,
// since the client refuses some of them first.
func TestQueryMCP_RefusedBeforeAnyCall(t *testing.T) {
	tests := []struct {
		name string
		req  interface{}
		is   func(error) bool
	}{
		{"operator", &query.QueryRequest{EntityType: "users", Index: "age", Value: 7, Operator: query.OpGreaterThan}, errors.IsUnimplemented},
		{"limit", &query.QueryRequest{EntityType: "users", Index: "age", Value: 7, Limit: 10}, errors.IsUnimplemented},
		{"cursor", &query.QueryRequest{EntityType: "users", Index: "age", Value: 7, Cursor: "next"}, errors.IsUnimplemented},
		{"nil value", &query.QueryRequest{EntityType: "users", Index: "age"}, errors.IsInvalidInput},
		{"empty value", &query.QueryRequest{EntityType: "users", Index: "age", Value: []byte{}}, errors.IsInvalidInput},
		{"value is not UTF-8", &query.QueryRequest{EntityType: "users", Index: "age", Value: []byte("\xff")}, errors.IsInvalidInput},
		{"empty entity type", &query.QueryRequest{Index: "age", Value: 7}, errors.IsInvalidInput},
		{"empty index", &query.QueryRequest{EntityType: "users", Value: 7}, errors.IsInvalidInput},
		{"wrong request type", "users", errors.IsInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: "quicbaas_query",
				assertArgs: func(t *testing.T, args map[string]interface{}) {
					t.Errorf("a refused query reached the tool: %v", args)
				},
			})
			defer cleanup()
			_, err := tr.Request(context.Background(), "quicbaas.Query", "Execute", tt.req)
			if !tt.is(err) {
				t.Errorf("err = %v, want the refusal's own code", err)
			}
		})
	}
}
