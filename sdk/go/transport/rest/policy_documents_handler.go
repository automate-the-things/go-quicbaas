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
	"net/url"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// SupportsPolicyDocuments declares the signed policy documents service on the
// REST transport (and on QUIC, which embeds it):
// /api/v1/policy-documents/{kind}/{name}.
func (t *Transport) SupportsPolicyDocuments() bool { return true }

var _ policydocuments.CapableTransport = (*Transport)(nil)

// isPolicyDocumentsService matches the SDK's policy documents service name.
func isPolicyDocumentsService(service string) bool {
	svc := service
	if idx := strings.LastIndex(service, "."); idx >= 0 {
		svc = service[idx+1:]
	}
	return svc == "PolicyDocuments"
}

// policyDocumentPath is the document's route, with tenant_id in the query
// when the request names a tenant.
func policyDocumentPath(tenantID, kind, name string) string {
	path := "/api/v1/policy-documents/" + url.PathEscape(kind) + "/" + url.PathEscape(name)
	if tenantID != "" {
		path += "?" + url.Values{"tenant_id": {tenantID}}.Encode()
	}
	return path
}

// requestPolicyDocument carries one policy documents verb over REST.
func (t *Transport) requestPolicyDocument(ctx context.Context, method string, req interface{}) (interface{}, error) {
	op := "rest.policydocuments." + method
	out := &policydocuments.Document{}
	switch method {
	case "Put":
		r, ok := req.(*policydocuments.PutRequest)
		if !ok || r == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type")
		}
		body := map[string]interface{}{"version": r.Version, "spec": r.Spec}
		if err := t.doJSONRequest(ctx, http.MethodPut, policyDocumentPath(r.TenantID, r.Kind, r.Name), body, out); err != nil {
			return nil, err
		}
	case "Get":
		r, ok := req.(*policydocuments.GetRequest)
		if !ok || r == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type")
		}
		if err := t.doJSONRequest(ctx, http.MethodGet, policyDocumentPath(r.TenantID, r.Kind, r.Name), nil, out); err != nil {
			return nil, err
		}
	default:
		return nil, errors.NewInvalidInput(op, "unknown method")
	}
	return out, nil
}
