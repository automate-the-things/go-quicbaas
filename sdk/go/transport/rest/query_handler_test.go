package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/query"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestQueryExecute_UsesTheServedRoute serves only the route the daemon
// serves: the query reaches it with its value and tenant, and the matches
// come back typed.
func TestQueryExecute_UsesTheServedRoute(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/query/{type}/{index}", func(w http.ResponseWriter, r *http.Request) {
		if got := []string{r.PathValue("type"), r.PathValue("index"), r.URL.Query().Get("value"), r.Header.Get("X-Tenant-ID")}; !reflect.DeepEqual(got, []string{"my users", "email", "a+b&c=d@example.com", "acme"}) {
			t.Errorf("request carries %q", got)
		}
		_, _ = w.Write([]byte(`{"results":[{"id":7,"entity_type":"my users","data":{"n":1}}],"count":1,"index":"email"}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	tr := newTestTransport(t, server)
	defer tr.Close()

	resp, err := tr.Request(transport.ContextWithTenant(context.Background(), "acme"), "quicbaas.Query", "Execute",
		&query.QueryRequest{EntityType: "my users", Index: "email", Operator: query.OpEqual, Value: "a+b&c=d@example.com"})
	if err != nil {
		t.Fatalf("Request() error = %v", err)
	}
	got, ok := resp.(*query.QueryResponse)
	if !ok {
		t.Fatalf("Request() = %T, want *query.QueryResponse", resp)
	}
	if len(got.Results) != 1 || got.Results[0].Key != "7" || string(got.Results[0].Value) != `{"n":1}` || got.HasMore {
		t.Errorf("Request() = %+v, want the one match", got)
	}
}

// TestQueryExecute_RefusedBeforeAnyCall pins the requests the route cannot
// carry: each is refused, and nothing is sent.
func TestQueryExecute_RefusedBeforeAnyCall(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	tr := newTestTransport(t, server)
	defer tr.Close()

	tests := []struct {
		name string
		req  interface{}
		want func(error) bool
	}{
		{"operator", &query.QueryRequest{EntityType: "u", Index: "i", Operator: query.OpNotEqual, Value: "v"}, errors.IsUnimplemented},
		{"no value", &query.QueryRequest{EntityType: "u", Index: "i", Operator: query.OpEqual}, errors.IsInvalidInput},
		{"empty value", &query.QueryRequest{EntityType: "u", Index: "i", Operator: query.OpEqual, Value: []byte{}}, errors.IsInvalidInput},
		{"no entity type", &query.QueryRequest{Index: "i", Operator: query.OpEqual, Value: "v"}, errors.IsInvalidInput},
		{"no index", &query.QueryRequest{EntityType: "u", Operator: query.OpEqual, Value: "v"}, errors.IsInvalidInput},
		{"wrong type", map[string]string{}, errors.IsInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tr.Request(context.Background(), "quicbaas.Query", "Execute", tt.req); !tt.want(err) {
				t.Errorf("Request() error = %v", err)
			}
		})
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("server calls = %d, want 0", got)
	}
}

// TestQueryExecute_RetriesUnavailable answers 503 once: the retry is served.
// A refusal that is not retryable is sent once.
func TestQueryExecute_RetriesUnavailable(t *testing.T) {
	var calls atomic.Int32
	status := http.StatusServiceUnavailable
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(status)
			return
		}
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()
	tr, err := New(&transport.Config{Address: server.URL, MaxRetries: 1, RetryBackoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	req := &query.QueryRequest{EntityType: "u", Index: "i", Operator: query.OpEqual, Value: 21}

	if _, err := tr.Request(context.Background(), "quicbaas.Query", "Execute", req); err != nil {
		t.Errorf("Request() error = %v, want the retry's answer", err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("server calls = %d, want 2", got)
	}

	calls.Store(0)
	status = http.StatusForbidden
	if _, err := tr.Request(context.Background(), "quicbaas.Query", "Execute", req); err == nil {
		t.Error("Request() succeeded, want the refusal")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("server calls = %d, want 1", got)
	}
}
