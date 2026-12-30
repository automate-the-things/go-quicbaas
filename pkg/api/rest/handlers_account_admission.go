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
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// OrphanedTurnAdmissionRESTResponse is one turn admission whose holding node
// is gone.
type OrphanedTurnAdmissionRESTResponse struct {
	TenantID  string `json:"tenant_id"`
	AccountID string `json:"account_id"`
	SessionID string `json:"session_id"`

	// Holder names the node process and turn that took the admission, and
	// Node the node alone.
	Holder string `json:"holder"`
	Node   string `json:"node"`
	TurnID string `json:"turn_id"`

	AdmittedAt time.Time `json:"admitted_at"`
	ExpiresAt  time.Time `json:"expires_at"`

	// Unrecorded is set when the turn had marked consumption it could not
	// record.
	Unrecorded bool `json:"unrecorded"`

	// HoldsEntry is set when the admission keeps that consumption. It is
	// recorded to the ledger before the admission is cleared.
	HoldsEntry bool `json:"holds_entry"`
}

// ListOrphanedTurnAdmissionsRESTResponse is returned on
// GET /api/v1/agent-accounts/admissions. It carries the paging envelope every
// list endpoint answers with; see docs/software-factory/api.md.
type ListOrphanedTurnAdmissionsRESTResponse struct {
	Admissions []OrphanedTurnAdmissionRESTResponse `json:"admissions"`

	// Total is the number of admissions the filter and search left, before
	// paging.
	Total int `json:"total"`

	// Limit and Offset are the applied paging values.
	Limit  int `json:"limit"`
	Offset int `json:"offset"`

	// NextOffset is the offset of the following page, absent on the last.
	NextOffset int `json:"next_offset,omitempty"`

	Timestamp time.Time `json:"timestamp"`
}

// ClearOrphanedTurnAdmissionRESTResponse is returned on
// DELETE /api/v1/agent-accounts/{id}/admissions/{sid} and carries the cleared
// admission.
type ClearOrphanedTurnAdmissionRESTResponse struct {
	Admission OrphanedTurnAdmissionRESTResponse `json:"admission"`
	Timestamp time.Time                         `json:"timestamp"`
}

// HandleListOrphanedTurnAdmissions handles
// GET /api/v1/agent-accounts/admissions.
func (s *Server) HandleListOrphanedTurnAdmissions(w http.ResponseWriter, r *http.Request) {
	tenantID := r.URL.Query().Get("tenant_id")
	if tenantID == "" {
		RespondBadRequest(w, r, "tenant_id query parameter is required")
		return
	}
	accountSvc, ok := s.accountService(w, r)
	if !ok {
		return
	}

	page, err := pageFromRequest(r)
	if err != nil {
		RespondBadRequest(w, r, err.Error())
		return
	}

	resp, err := accountSvc.ListOrphanedTurnAdmissions(r.Context(), &service.ListOrphanedTurnAdmissionsRequest{
		TenantID:  tenantID,
		AccountID: r.URL.Query().Get("account_id"),
		Page:      page,
	})
	if err != nil {
		handleAccountError(w, r, err)
		return
	}

	admissions := make([]OrphanedTurnAdmissionRESTResponse, 0, len(resp.Admissions))
	for _, a := range resp.Admissions {
		admissions = append(admissions, OrphanedTurnAdmissionRESTResponse(a))
	}

	RespondJSON(w, r, http.StatusOK, &ListOrphanedTurnAdmissionsRESTResponse{
		Admissions: admissions,
		Total:      resp.Total,
		Limit:      resp.Limit,
		Offset:     resp.Offset,
		NextOffset: resp.NextOffset,
		Timestamp:  resp.Timestamp,
	})
}

// HandleClearOrphanedTurnAdmission handles
// DELETE /api/v1/agent-accounts/{id}/admissions/{sid}. The operator the clear
// is audited under is the authenticated caller.
func (s *Server) HandleClearOrphanedTurnAdmission(w http.ResponseWriter, r *http.Request) {
	accountID, tenantID, ok := accountPathParams(w, r)
	if !ok {
		return
	}
	sessionID := chi.URLParam(r, "sid")
	if sessionID == "" {
		RespondBadRequest(w, r, "session id is required")
		return
	}
	accountSvc, ok := s.accountService(w, r)
	if !ok {
		return
	}

	resp, err := accountSvc.ClearOrphanedTurnAdmission(r.Context(), &service.ClearOrphanedTurnAdmissionRequest{
		TenantID:  tenantID,
		AccountID: accountID,
		SessionID: sessionID,
	})
	if err != nil {
		if errors.Is(err, orchestration.ErrTurnAdmissionAuditUnavailable) {
			s.logServiceFailure(r, err)
		}
		handleAccountError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, &ClearOrphanedTurnAdmissionRESTResponse{
		Admission: OrphanedTurnAdmissionRESTResponse(resp.Admission),
		Timestamp: resp.Timestamp,
	})
}
