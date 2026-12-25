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
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/transaction"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// recordedRequest is one request a recording server received.
type recordedRequest struct {
	method string
	uri    string
	tenant string
	body   string
}

// newRecordingTransport returns a transport to a server that answers every
// request with status and reply, and the requests that server received.
func newRecordingTransport(t *testing.T, status int, reply string) (*Transport, *[]recordedRequest) {
	t.Helper()
	received := &[]recordedRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		*received = append(*received, recordedRequest{
			method: r.Method,
			uri:    r.RequestURI,
			tenant: r.Header.Get("X-Tenant-ID"),
			body:   string(body),
		})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := io.WriteString(w, reply); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	tr := newTestTransport(t, server)
	t.Cleanup(func() { _ = tr.Close() })
	return tr, received
}

const transactionReply = `{"succeeded":true,"revision":42,"timestamp":"2026-01-02T03:04:05Z","responses":[` +
	`{"type":"delete","entity_type":"users","id":8,"success":true,"version":0},` +
	`{"type":"put","entity_type":"users","id":18446744073709551615,"success":true,"version":3}]}`

func putAndDelete() *transaction.TxnRequest {
	return &transaction.TxnRequest{Success: []transaction.TxnOp{
		{Type: transaction.TxnOpPut, EntityType: "users", Key: "18446744073709551615", Value: []byte(`{"n":1}`)},
		{Type: transaction.TxnOpDelete, EntityType: "users", Key: "8", Value: []byte("ignored")},
	}}
}

// TestTransactionREST_Execute drives Execute through the SDK client to the
// served route. The server answers in the reverse of the request order, so
// the results prove they are placed by the operation they name.
func TestTransactionREST_Execute(t *testing.T) {
	tr, received := newRecordingTransport(t, http.StatusOK, transactionReply)

	got, err := transaction.NewClient(tr).Execute(context.Background(), putAndDelete())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	wantReq := []recordedRequest{{
		method: http.MethodPost,
		uri:    "/api/v1/transaction",
		body: `{"success":[{"type":"put","entity_type":"users","id":18446744073709551615,"data":{"n":1}},` +
			`{"type":"delete","entity_type":"users","id":8}]}`,
	}}
	if !reflect.DeepEqual(*received, wantReq) {
		t.Errorf("server received %+v, want %+v", *received, wantReq)
	}
	want := &transaction.TxnResponse{
		Succeeded: true,
		Revision:  42,
		Responses: []transaction.TxnOpResponse{{Type: transaction.TxnOpPut}, {Type: transaction.TxnOpDelete}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
}

// TestTransactionREST_FailureBranch checks the failure branch is sent under
// its own name and its result is read back.
func TestTransactionREST_FailureBranch(t *testing.T) {
	tr, received := newRecordingTransport(t, http.StatusOK,
		`{"succeeded":false,"revision":43,"responses":[{"type":"get","entity_type":"users","id":9,"data":{"n":2},"success":true}]}`)

	got, err := transaction.NewClient(tr).Execute(context.Background(), &transaction.TxnRequest{
		Failure: []transaction.TxnOp{{Type: transaction.TxnOpGet, EntityType: "users", Key: "9"}},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if body := (*received)[0].body; body != `{"failure":[{"type":"get","entity_type":"users","id":9}]}` {
		t.Errorf("body = %s", body)
	}
	want := &transaction.TxnResponse{
		Revision:  43,
		Responses: []transaction.TxnOpResponse{{Type: transaction.TxnOpGet, Value: []byte(`{"n":2}`)}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
}

// TestTransactionREST_NamedTenant checks the tenant bound on the context
// reaches the server.
func TestTransactionREST_NamedTenant(t *testing.T) {
	tr, received := newRecordingTransport(t, http.StatusOK, transactionReply)

	ctx := transport.ContextWithTenant(context.Background(), "tenant-a")
	if _, err := transaction.NewClient(tr).Execute(ctx, putAndDelete()); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(*received) != 1 || (*received)[0].tenant != "tenant-a" {
		t.Errorf("server received %+v, want one request with X-Tenant-ID tenant-a", *received)
	}
}

// TestTransactionREST_RefusedBeforeAnyCall checks what the route cannot carry
// is refused before a request is sent.
func TestTransactionREST_RefusedBeforeAnyCall(t *testing.T) {
	put := func(value string) []transaction.TxnOp {
		return []transaction.TxnOp{{Type: transaction.TxnOpPut, EntityType: "users", Key: "7", Value: []byte(value)}}
	}
	tests := []struct {
		name string
		req  *transaction.TxnRequest
	}{
		{"compare", &transaction.TxnRequest{Compare: []transaction.Compare{{Key: "7"}}, Success: put(`{}`)}},
		{"put value is not JSON", &transaction.TxnRequest{Success: put("plain text")}},
		{"put value is empty", &transaction.TxnRequest{Success: put("")}},
		{"put value is not JSON in failure", &transaction.TxnRequest{Success: put(`{}`), Failure: put(`{"n":`)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, received := newRecordingTransport(t, http.StatusOK, transactionReply)
			_, err := transaction.NewClient(tr).Execute(context.Background(), tt.req)
			if !errors.IsInvalidInput(err) {
				t.Errorf("err = %v, want invalid input", err)
			}
			if len(*received) != 0 {
				t.Errorf("server received %+v, want no request", *received)
			}
		})
	}
}

// TestTransactionREST_ServerError checks the server's refusal is returned.
func TestTransactionREST_ServerError(t *testing.T) {
	tr, _ := newRecordingTransport(t, http.StatusBadRequest, `{"error":"get is not supported in a transaction"}`)
	if _, err := transaction.NewClient(tr).Execute(context.Background(), putAndDelete()); !errors.IsInvalidInput(err) {
		t.Errorf("err = %v, want invalid input", err)
	}
}

// TestTransactionREST_UnknownResultType checks a result whose type the SDK
// does not know is an internal error, not a dropped result.
func TestTransactionREST_UnknownResultType(t *testing.T) {
	tr, _ := newRecordingTransport(t, http.StatusOK,
		`{"succeeded":true,"revision":1,"responses":[{"type":"merge","entity_type":"users","id":8,"success":true}]}`)
	if _, err := transaction.NewClient(tr).Execute(context.Background(), putAndDelete()); errors.Code(err) != errors.CodeInternal {
		t.Errorf("err = %v, want an internal error", err)
	}
}
