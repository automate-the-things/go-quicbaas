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
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/query"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

const queryReply = `{"results":[` +
	`{"id":18446744073709551615,"entity_type":"team users/eu","data":{"n":1}},` +
	`{"id":8,"entity_type":"team users/eu","data":{"n":2}}]}`

// TestQueryREST_Execute drives Execute through the SDK client to the served
// route, with path parts and a value that need escaping.
func TestQueryREST_Execute(t *testing.T) {
	tr, received := newRecordingTransport(t, http.StatusOK, queryReply)

	got, err := query.NewClient(tr).Execute(context.Background(), &query.QueryRequest{
		EntityType: "team users/eu", Index: "by email", Value: "a b&c=d", Operator: query.OpEqual,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	wantReq := []recordedRequest{{
		method: http.MethodGet,
		uri:    "/api/v1/query/team%20users%2Feu/by%20email?value=a+b%26c%3Dd",
	}}
	if !reflect.DeepEqual(*received, wantReq) {
		t.Errorf("server received %+v, want %+v", *received, wantReq)
	}
	want := &query.QueryResponse{Results: []query.QueryResult{
		{Key: "18446744073709551615", Value: []byte(`{"n":1}`)},
		{Key: "8", Value: []byte(`{"n":2}`)},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
}

// TestQueryREST_ValueRendering checks how each kind of value is sent.
func TestQueryREST_ValueRendering(t *testing.T) {
	tests := []struct {
		name  string
		value interface{}
		want  string
	}{
		{"string", "open", "open"},
		{"bytes", []byte("\xff\x01"), "%FF%01"},
		{"integer", 42, "42"},
		{"boolean", true, "true"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, received := newRecordingTransport(t, http.StatusOK, `{"results":[]}`)
			got, err := query.NewClient(tr).Execute(context.Background(),
				&query.QueryRequest{EntityType: "users", Index: "status", Value: tt.value})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(*received) != 1 || (*received)[0].uri != "/api/v1/query/users/status?value="+tt.want {
				t.Errorf("server received %+v, want value=%s", *received, tt.want)
			}
			if got.Results == nil || len(got.Results) != 0 || got.HasMore {
				t.Errorf("response = %+v, want empty, non-nil results", got)
			}
		})
	}
}

// TestQueryREST_NamedTenant checks the tenant bound on the context reaches
// the server.
func TestQueryREST_NamedTenant(t *testing.T) {
	tr, received := newRecordingTransport(t, http.StatusOK, `{"results":[]}`)
	ctx := transport.ContextWithTenant(context.Background(), "tenant-a")
	if _, err := query.NewClient(tr).Execute(ctx, &query.QueryRequest{EntityType: "users", Index: "status", Value: "open"}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(*received) != 1 || (*received)[0].tenant != "tenant-a" {
		t.Errorf("server received %+v, want one request with X-Tenant-ID tenant-a", *received)
	}
}

// TestQueryREST_RefusedBeforeAnyCall checks what the route cannot carry is
// refused before a request is sent. The rows go to the transport itself,
// since the client refuses some of them first.
func TestQueryREST_RefusedBeforeAnyCall(t *testing.T) {
	tests := []struct {
		name string
		req  interface{}
		is   func(error) bool
	}{
		{"operator", &query.QueryRequest{EntityType: "users", Index: "age", Value: 7, Operator: query.OpGreaterThan}, errors.IsUnimplemented},
		{"limit", &query.QueryRequest{EntityType: "users", Index: "age", Value: 7, Limit: 10}, errors.IsUnimplemented},
		{"cursor", &query.QueryRequest{EntityType: "users", Index: "age", Value: 7, Cursor: "next"}, errors.IsUnimplemented},
		{"nil value", &query.QueryRequest{EntityType: "users", Index: "age"}, errors.IsInvalidInput},
		{"empty value", &query.QueryRequest{EntityType: "users", Index: "age", Value: ""}, errors.IsInvalidInput},
		{"empty entity type", &query.QueryRequest{Index: "age", Value: 7}, errors.IsInvalidInput},
		{"empty index", &query.QueryRequest{EntityType: "users", Value: 7}, errors.IsInvalidInput},
		{"wrong request type", "users", errors.IsInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, received := newRecordingTransport(t, http.StatusOK, queryReply)
			_, err := tr.Request(context.Background(), "quicbaas.Query", "Execute", tt.req)
			if !tt.is(err) {
				t.Errorf("err = %v, want the refusal's own code", err)
			}
			if len(*received) != 0 {
				t.Errorf("server received %+v, want no request", *received)
			}
		})
	}
}

// TestQueryREST_ServerError checks the server's refusal is returned.
func TestQueryREST_ServerError(t *testing.T) {
	tr, _ := newRecordingTransport(t, http.StatusBadRequest, `{"error":"unknown index"}`)
	_, err := query.NewClient(tr).Execute(context.Background(), &query.QueryRequest{EntityType: "users", Index: "nope", Value: "x"})
	if !errors.IsInvalidInput(err) {
		t.Errorf("err = %v, want invalid input", err)
	}
}
