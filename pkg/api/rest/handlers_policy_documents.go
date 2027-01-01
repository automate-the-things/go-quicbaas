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
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
)

// policyDocumentMaxBody caps a put request body.
const policyDocumentMaxBody = 1 << 20

// policyDocumentInternal is the fixed message of an unclassified failure: no
// internal error text reaches the caller.
const policyDocumentInternal = "policy documents: internal error"

// errPolicyDocumentBody is answered for a body that does not decode.
var errPolicyDocumentBody = errors.New("policy documents: invalid request body")

// errPolicyDocumentInternal is answered for an unclassified failure.
var errPolicyDocumentInternal = errors.New(policyDocumentInternal)

// putPolicyDocumentRequest is the body of a put.
type putPolicyDocumentRequest struct {
	Version uint64          `json:"version"`
	Spec    json.RawMessage `json:"spec"`
}

// policyDocumentResponse is a stored document; key_id is empty on get.
type policyDocumentResponse struct {
	Tenant  string          `json:"tenant"`
	Kind    string          `json:"kind"`
	Name    string          `json:"name"`
	Version uint64          `json:"version"`
	Spec    json.RawMessage `json:"spec"`
	KeyID   string          `json:"key_id,omitempty"`
}

// SetPolicyDocumentService wires the signed policy documents service.
func (s *Server) SetPolicyDocumentService(svc documents.Servicer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policyDocs = svc
}

func (s *Server) policyDocumentService() documents.Servicer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.policyDocs
}

// HandlePutPolicyDocument signs and stores a document of the caller's tenant.
func (s *Server) HandlePutPolicyDocument(w http.ResponseWriter, r *http.Request) {
	ctx, tenantID, ok := resolveOrchestratorTenant(w, r)
	if !ok {
		return
	}
	svc := s.policyDocumentService()
	if svc == nil {
		RespondError(w, r, http.StatusServiceUnavailable, documents.ErrUnavailable)
		return
	}
	var req putPolicyDocumentRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, policyDocumentMaxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, errPolicyDocumentBody)
		return
	}
	// The body is one JSON value and nothing after it: trailing data, a
	// second value or a body past the limit is refused before the document
	// is signed or stored.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		RespondError(w, r, http.StatusBadRequest, errPolicyDocumentBody)
		return
	}
	sd, err := svc.Put(ctx, tenantID, policy.Document{
		Kind:    policy.Kind(chi.URLParam(r, "kind")),
		Name:    chi.URLParam(r, "name"),
		Tenant:  tenantID,
		Version: req.Version,
		Spec:    req.Spec,
	})
	if err != nil {
		s.respondPolicyDocumentError(w, r, err)
		return
	}
	out := policyDocumentToResponse(sd.Document)
	out.KeyID = sd.KeyID
	RespondJSON(w, r, http.StatusOK, out)
}

// HandleGetPolicyDocument reads a document of the caller's tenant, verified.
func (s *Server) HandleGetPolicyDocument(w http.ResponseWriter, r *http.Request) {
	ctx, tenantID, ok := resolveOrchestratorTenant(w, r)
	if !ok {
		return
	}
	svc := s.policyDocumentService()
	if svc == nil {
		RespondError(w, r, http.StatusServiceUnavailable, documents.ErrUnavailable)
		return
	}
	doc, err := svc.Get(ctx, tenantID, policy.Kind(chi.URLParam(r, "kind")), chi.URLParam(r, "name"))
	if err != nil {
		s.respondPolicyDocumentError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, policyDocumentToResponse(doc))
}

func policyDocumentToResponse(d policy.Document) policyDocumentResponse {
	return policyDocumentResponse{
		Tenant:  d.Tenant,
		Kind:    string(d.Kind),
		Name:    d.Name,
		Version: d.Version,
		Spec:    d.Spec,
	}
}

// policyDocumentStatuses maps the documents service's sentinels to HTTP
// statuses, checked in order with errors.Is.
var policyDocumentStatuses = []struct {
	sentinel error
	status   int
}{
	{documents.ErrUnavailable, http.StatusServiceUnavailable},
	{policy.ErrNotFound, http.StatusNotFound},
	{policy.ErrStaleVersion, http.StatusPreconditionFailed},
	{policy.ErrWrongTenant, http.StatusForbidden},
	{policy.ErrOwnedKind, http.StatusForbidden},
	{policy.ErrSystemKind, http.StatusForbidden},
	{policy.ErrTenantRequired, http.StatusBadRequest},
	{policy.ErrUnknownKind, http.StatusBadRequest},
	{policy.ErrIAMKind, http.StatusBadRequest},
	{policy.ErrInvalidSpec, http.StatusBadRequest},
	{policy.ErrInvalidDoc, http.StatusBadRequest},
	{policy.ErrEmptyKind, http.StatusBadRequest},
}

func (s *Server) respondPolicyDocumentError(w http.ResponseWriter, r *http.Request, err error) {
	for _, row := range policyDocumentStatuses {
		if errors.Is(err, row.sentinel) {
			RespondError(w, r, row.status, err)
			return
		}
	}
	if s.logger != nil {
		s.logger.Errorf("policy documents: %v", err)
	}
	RespondError(w, r, http.StatusInternalServerError, errPolicyDocumentInternal)
}
