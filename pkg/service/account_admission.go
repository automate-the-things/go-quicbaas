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

package service

import (
	"context"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// Orphaned turn admissions — the operator command
// =============================================================================
//
// A turn holds an admission record on its account while it runs. When the node
// running it dies, the record can stay and refuse the session's next turn.
// These two verbs list such records and clear a named one. The rules are the
// orchestration package's (orchestration.TurnAdmissionOrphanService): a live
// holder is refused, a clear without a durable audit record is refused, and
// both need an authenticated operator, taken from the request's context and
// never from a request field.

// OrphanedTurnAdmission is one admission record whose holding node is gone:
// orchestration.OrphanedTurnAdmission in the shape every transport answers.
type OrphanedTurnAdmission struct {
	TenantID   string    `json:"tenant_id"`
	AccountID  string    `json:"account_id"`
	SessionID  string    `json:"session_id"`
	Holder     string    `json:"holder"`
	Node       string    `json:"node"`
	TurnID     string    `json:"turn_id"`
	AdmittedAt time.Time `json:"admitted_at"`
	ExpiresAt  time.Time `json:"expires_at"`

	// Unrecorded is set when the turn had marked consumption it could not
	// record.
	Unrecorded bool `json:"unrecorded"`

	// HoldsEntry is set when the record keeps that consumption. It is
	// recorded to the ledger before the record is cleared.
	HoldsEntry bool `json:"holds_entry"`
}

// ListOrphanedTurnAdmissionsRequest asks for a tenant's orphaned admissions.
type ListOrphanedTurnAdmissionsRequest struct {
	TenantID string `json:"tenant_id"`

	// AccountID narrows the listing to one account. Empty lists every account.
	AccountID string `json:"account_id,omitempty"`

	// Page narrows the answer to one page and orders it per
	// orchestration.OrphanedTurnAdmissionPageSpec. Nil answers the whole set.
	Page *orchestration.Page `json:"page,omitempty"`
}

// ListOrphanedTurnAdmissionsResponse contains one page of the orphaned
// admissions.
type ListOrphanedTurnAdmissionsResponse struct {
	Admissions []OrphanedTurnAdmission `json:"admissions"`

	// Total is the number of admissions the filter and search left, BEFORE
	// the page was cut.
	Total int `json:"total"`

	// Limit and Offset are the applied paging values.
	Limit  int `json:"limit"`
	Offset int `json:"offset"`

	// NextOffset is the offset of the following page, absent on the last.
	NextOffset int `json:"next_offset,omitempty"`

	Timestamp time.Time `json:"timestamp"`
}

// ClearOrphanedTurnAdmissionRequest names the admission to clear.
type ClearOrphanedTurnAdmissionRequest struct {
	TenantID  string `json:"tenant_id"`
	AccountID string `json:"account_id"`
	SessionID string `json:"session_id"`
}

// ClearOrphanedTurnAdmissionResponse carries the cleared admission.
type ClearOrphanedTurnAdmissionResponse struct {
	Admission OrphanedTurnAdmission `json:"admission"`
	Timestamp time.Time             `json:"timestamp"`
}

// AccountTurnAdmissionsNotConfiguredError indicates this AccountService was
// never wired with the orphaned-admission command (orchestration not brought
// up).
type AccountTurnAdmissionsNotConfiguredError struct{}

// Error implements the error interface.
func (e *AccountTurnAdmissionsNotConfiguredError) Error() string {
	return "account: turn admissions not configured"
}

// ListOrphanedTurnAdmissions implements AccountService. An error of the
// orchestration package is returned unchanged, so every transport maps it to
// its own status.
func (s *accountServiceImpl) ListOrphanedTurnAdmissions(ctx context.Context, req *ListOrphanedTurnAdmissionsRequest) (*ListOrphanedTurnAdmissionsResponse, error) {
	if req == nil || req.TenantID == "" {
		return nil, &AccountInvalidError{Field: "tenant_id", Message: "tenant ID is required"}
	}
	if s.orphans == nil {
		return nil, &AccountTurnAdmissionsNotConfiguredError{}
	}
	ctx, err := targetTenantContext(ctx, req.TenantID)
	if err != nil {
		return nil, err
	}
	orphans, err := s.orphans.ListOrphanedTurnAdmissions(ctx, req.TenantID, req.AccountID)
	if err != nil {
		return nil, err
	}
	page, err := orchestration.ApplyPage(orphans, req.Page, orchestration.OrphanedTurnAdmissionPageSpec())
	if err != nil {
		return nil, err
	}
	admissions := make([]OrphanedTurnAdmission, 0, len(page.Items))
	for _, orphan := range page.Items {
		admissions = append(admissions, OrphanedTurnAdmission(orphan))
	}
	return &ListOrphanedTurnAdmissionsResponse{
		Admissions: admissions,
		Total:      page.Total,
		Limit:      page.Limit,
		Offset:     page.Offset,
		NextOffset: page.NextOffset,
		Timestamp:  time.Now().UTC(),
	}, nil
}

// ClearOrphanedTurnAdmission implements AccountService. An error of the
// orchestration package is returned unchanged, so every transport maps it to
// its own status.
func (s *accountServiceImpl) ClearOrphanedTurnAdmission(ctx context.Context, req *ClearOrphanedTurnAdmissionRequest) (*ClearOrphanedTurnAdmissionResponse, error) {
	if req == nil || req.TenantID == "" {
		return nil, &AccountInvalidError{Field: "tenant_id", Message: "tenant ID is required"}
	}
	if req.AccountID == "" {
		return nil, &AccountInvalidError{Field: "account_id", Message: "account ID is required"}
	}
	if req.SessionID == "" {
		return nil, &AccountInvalidError{Field: "session_id", Message: "session ID is required"}
	}
	if s.orphans == nil {
		return nil, &AccountTurnAdmissionsNotConfiguredError{}
	}
	ctx, err := targetTenantContext(ctx, req.TenantID)
	if err != nil {
		return nil, err
	}
	cleared, err := s.orphans.ClearOrphanedTurnAdmission(ctx, req.TenantID, req.AccountID, req.SessionID)
	if err != nil {
		return nil, err
	}
	return &ClearOrphanedTurnAdmissionResponse{
		Admission: OrphanedTurnAdmission(*cleared),
		Timestamp: time.Now().UTC(),
	}, nil
}
