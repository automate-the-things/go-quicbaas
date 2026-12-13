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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

type policyDocumentCall struct {
	method, path, query string
	body                map[string]json.RawMessage
}

func newPolicyDocumentServer(t *testing.T, status int, answer string) (*Transport, *policyDocumentCall) {
	t.Helper()
	seen := &policyDocumentCall{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.method, seen.path, seen.query = r.Method, r.URL.EscapedPath(), r.URL.RawQuery
		seen.body = nil
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			if err := json.Unmarshal(raw, &seen.body); err != nil {
				t.Errorf("request body: %v", err)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	return newTestTransport(t, server), seen
}

const policyDocumentAnswer = `{"tenant":"t1","kind":"admission","name":"default","version":3,"spec":{"max":2},"key_id":"policy-t1"}`

func TestPolicyDocuments_PutOverREST(t *testing.T) {
	tr, seen := newPolicyDocumentServer(t, http.StatusOK, policyDocumentAnswer)
	doc, err := policydocuments.NewClient(tr).Put(context.Background(), &policydocuments.PutRequest{
		TenantID: "t1", Kind: "admission", Name: "default", Version: 3, Spec: json.RawMessage(`{"max":2}`),
	})
	require.NoError(t, err)
	assert.Equal(t, http.MethodPut, seen.method)
	assert.Equal(t, "/api/v1/policy-documents/admission/default", seen.path)
	assert.Equal(t, "tenant_id=t1", seen.query)
	assert.JSONEq(t, `3`, string(seen.body["version"]))
	assert.JSONEq(t, `{"max":2}`, string(seen.body["spec"]))
	assert.Equal(t, &policydocuments.Document{
		Tenant: "t1", Kind: "admission", Name: "default", Version: 3,
		Spec: json.RawMessage(`{"max":2}`), KeyID: "policy-t1",
	}, doc)
}

func TestPolicyDocuments_GetOverREST(t *testing.T) {
	tr, seen := newPolicyDocumentServer(t, http.StatusOK, policyDocumentAnswer)
	doc, err := policydocuments.NewClient(tr).Get(context.Background(), &policydocuments.GetRequest{Kind: "admission", Name: "a b"})
	require.NoError(t, err)
	assert.Equal(t, http.MethodGet, seen.method)
	assert.Equal(t, "/api/v1/policy-documents/admission/a%20b", seen.path)
	assert.Empty(t, seen.query, "no tenant_id when the request names none")
	assert.Equal(t, uint64(3), doc.Version)
}

func TestPolicyDocuments_GetOverRESTSurfacesNotFound(t *testing.T) {
	tr, _ := newPolicyDocumentServer(t, http.StatusNotFound, `{"error":"policy document not found"}`)
	_, err := policydocuments.NewClient(tr).Get(context.Background(), &policydocuments.GetRequest{Kind: "admission", Name: "x"})
	require.Error(t, err)
}

// The server answers a stale write with 412, which the SDK reports as
// CodePreconditionFailed: the same code gRPC, Unix, MCP and embedded give.
func TestPolicyDocuments_StaleWriteOverRESTIsPreconditionFailed(t *testing.T) {
	tr, _ := newPolicyDocumentServer(t, http.StatusPreconditionFailed, `{"error":"policy: stale document version"}`)
	_, err := policydocuments.NewClient(tr).Put(context.Background(), &policydocuments.PutRequest{
		Kind: "intake", Name: "default", Version: 1, Spec: json.RawMessage(`{"intake":"open"}`),
	})
	require.Error(t, err)
	assert.Equal(t, sdkerrors.CodePreconditionFailed, sdkerrors.Code(err))
}

func TestPolicyDocuments_RESTRefusesWrongRequestType(t *testing.T) {
	tr, _ := newPolicyDocumentServer(t, http.StatusOK, policyDocumentAnswer)
	for _, method := range []string{"Put", "Get", "Delete"} {
		_, err := tr.Request(context.Background(), policydocuments.ServiceName, method, &struct{}{})
		require.Errorf(t, err, "%s accepted a wrong request", method)
	}
}
