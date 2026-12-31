//go:build rest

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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// restPolicyDocs is a documents.Servicer that records the tenant it was
// called with and answers err when set.
type restPolicyDocs struct {
	err    error
	tenant string
	docs   map[string]policy.Document
}

func (f *restPolicyDocs) Put(_ context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	f.tenant = tenant
	if f.err != nil {
		return policy.SignedDocument{}, f.err
	}
	if f.docs == nil {
		f.docs = map[string]policy.Document{}
	}
	f.docs[string(doc.Kind)+"/"+doc.Name] = doc
	return policy.SignedDocument{Document: doc, KeyID: "policy-signing-" + tenant}, nil
}

func (f *restPolicyDocs) Get(_ context.Context, tenant string, kind policy.Kind, name string) (policy.Document, error) {
	f.tenant = tenant
	if f.err != nil {
		return policy.Document{}, f.err
	}
	d, ok := f.docs[string(kind)+"/"+name]
	if !ok {
		return policy.Document{}, policy.ErrNotFound
	}
	return d, nil
}

// policyDocsRouter serves the two handlers of s on their routes.
func policyDocsRouter(s *Server) http.Handler {
	r := chi.NewRouter()
	r.Put("/api/v1/policy-documents/{kind}/{name}", s.HandlePutPolicyDocument)
	r.Get("/api/v1/policy-documents/{kind}/{name}", s.HandleGetPolicyDocument)
	return r
}

func policyDocsDo(t *testing.T, h http.Handler, tenant, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req = req.WithContext(tenantctx.WithTenant(req.Context(), tenant))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPolicyDocuments_PutThenGet(t *testing.T) {
	fake := &restPolicyDocs{}
	s := &Server{}
	s.SetPolicyDocumentService(fake)
	h := policyDocsRouter(s)

	rec := policyDocsDo(t, h, "acme", http.MethodPut, "/api/v1/policy-documents/admission/default",
		`{"version":3,"spec":{"intake":"open"}}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var put policyDocumentResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &put))
	assert.Equal(t, "acme", fake.tenant)
	assert.Equal(t, "acme", put.Tenant)
	assert.Equal(t, "admission", put.Kind)
	assert.Equal(t, "default", put.Name)
	assert.Equal(t, uint64(3), put.Version)
	assert.Equal(t, "policy-signing-acme", put.KeyID)

	rec = policyDocsDo(t, h, "acme", http.MethodGet, "/api/v1/policy-documents/admission/default", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got policyDocumentResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Empty(t, got.KeyID, "get carries no key id")
	assert.JSONEq(t, `{"intake":"open"}`, string(got.Spec))
}

func TestPolicyDocuments_StatusMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
	}{
		{documents.ErrUnavailable, http.StatusServiceUnavailable},
		{fmt.Errorf("%w: admission/x", policy.ErrNotFound), http.StatusNotFound},
		{policy.ErrStaleVersion, http.StatusPreconditionFailed},
		{policy.ErrWrongTenant, http.StatusForbidden},
		{fmt.Errorf("%w: test/x", policy.ErrOwnedKind), http.StatusForbidden},
		{fmt.Errorf("%w: test/x", policy.ErrSystemKind), http.StatusForbidden},
		{policy.ErrTenantRequired, http.StatusBadRequest},
		{policy.ErrUnknownKind, http.StatusBadRequest},
		{policy.ErrIAMKind, http.StatusBadRequest},
		{policy.ErrInvalidSpec, http.StatusBadRequest},
		{policy.ErrInvalidDoc, http.StatusBadRequest},
		{policy.ErrEmptyKind, http.StatusBadRequest},
		{errors.New("kv: disk on fire"), http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.err.Error(), func(t *testing.T) {
			s := &Server{}
			s.SetPolicyDocumentService(&restPolicyDocs{err: tc.err})
			h := policyDocsRouter(s)
			rec := policyDocsDo(t, h, "acme", http.MethodPut, "/api/v1/policy-documents/admission/x", `{"version":1,"spec":{}}`)
			assert.Equal(t, tc.status, rec.Code, "put: %s", rec.Body.String())
			rec = policyDocsDo(t, h, "acme", http.MethodGet, "/api/v1/policy-documents/admission/x", "")
			assert.Equal(t, tc.status, rec.Code, "get: %s", rec.Body.String())
			if tc.status == http.StatusInternalServerError {
				assert.NotContains(t, rec.Body.String(), "disk on fire", "no internal text leaked")
			}
		})
	}
}

func TestPolicyDocuments_RefusesAnotherTenant(t *testing.T) {
	fake := &restPolicyDocs{}
	s := &Server{}
	s.SetPolicyDocumentService(fake)
	h := policyDocsRouter(s)

	rec := policyDocsDo(t, h, "acme", http.MethodPut, "/api/v1/policy-documents/admission/x?tenant_id=other", `{"version":1,"spec":{}}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = policyDocsDo(t, h, "acme", http.MethodGet, "/api/v1/policy-documents/admission/x?tenant_id=other", "")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Empty(t, fake.tenant, "the service is never reached")
}

func TestPolicyDocuments_NilServiceUnavailable(t *testing.T) {
	h := policyDocsRouter(&Server{})
	rec := policyDocsDo(t, h, "acme", http.MethodGet, "/api/v1/policy-documents/admission/x", "")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	rec = policyDocsDo(t, h, "acme", http.MethodPut, "/api/v1/policy-documents/admission/x", `{"spec":{}}`)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestPolicyDocuments_BadBody(t *testing.T) {
	fake := &restPolicyDocs{}
	s := &Server{}
	s.SetPolicyDocumentService(fake)
	h := policyDocsRouter(s)
	for _, body := range []string{`{"version":1,"spec":{},"bogus":1}`, `not json`, `{"spec":` + strings.Repeat(" ", policyDocumentMaxBody) + `{}}`,
		// One valid value followed by anything is refused, not stored.
		`{"version":1,"spec":{}}{"version":2,"spec":{}}`,
		`{"version":1,"spec":{}} garbage`,
		`{"version":1,"spec":{}}` + strings.Repeat(" ", policyDocumentMaxBody),
	} {
		rec := policyDocsDo(t, h, "acme", http.MethodPut, "/api/v1/policy-documents/admission/x", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	}
	assert.Empty(t, fake.tenant, "the service is never reached")
}
