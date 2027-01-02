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

package sdlc

import (
	"context"
	"time"
)

// A SECURITY SCAN FILING is the one record that says whether a project's
// weekly scan is filed (see security_scan.go). Every node reads and writes the
// same record in the tenant's SDLC KV, by compare-and-swap, so of all the
// sweepers that reach a project at once exactly one holds the claim to file.
//
// The record passes through two states. A claim has no issue number: its
// holder is about to file, or stopped while it did. A filed record has the
// number of the week's issue. The next week's claim, or a claim for another
// repository, replaces either.

const (
	securityScanFilingEntityType = "sdlc_security_scan_filing"
	securityScanFilingEntityName = "security scan filing"

	// SecurityScanClaimTTL is how long a claim keeps other sweepers from
	// filing. A claim with no issue number that is older belongs to a holder
	// that stopped or got no answer, and may be taken over.
	SecurityScanClaimTTL = 10 * time.Minute
)

// SecurityScanFiling is the record of one project's weekly scan issue.
type SecurityScanFiling struct {
	ProjectID string `json:"project_id"`
	// Repository names the forge and the repository the scan is filed on.
	Repository string `json:"repository"`
	// Week is the ISO week, as SecurityScanWeek names it.
	Week string `json:"week"`
	// Token identifies one claim. The issue filed under the claim carries it.
	Token string `json:"token"`
	// ClaimedAt is when the claim was placed.
	ClaimedAt time.Time `json:"claimed_at"`
	// Issue is the number of the week's issue; 0 is claimed, not yet filed.
	Issue int `json:"issue,omitempty"`
}

func securityScanFilingKey(projectID string) string {
	return recordKey(securityScanFilingEntityType, entityIDFor(projectID))
}

// GetSecurityScanFiling returns projectID's filing record, or nil when it has
// none.
func (s *Store) GetSecurityScanFiling(ctx context.Context, tenantID, projectID string) (*SecurityScanFiling, error) {
	const op = "GetSecurityScanFiling"
	if err := validateKeySegment("project_id", projectID); err != nil {
		return nil, err
	}
	store, err := s.guardedKV(ctx, op, tenantID)
	if err != nil {
		return nil, err
	}
	held, _, err := loadRecord[SecurityScanFiling](ctx, op, store, securityScanFilingKey(projectID))
	if err != nil || held == nil {
		return nil, err
	}
	if held.ProjectID != projectID {
		// A digest collision: the slot holds another project's record, and
		// two projects that took it from each other would file every pass.
		return nil, &VersionConflictError{Entity: securityScanFilingEntityName, TenantID: tenantID, ID: projectID}
	}
	return held, nil
}

// SwapSecurityScanFiling writes next only while the store still holds the
// record held, and reports whether it did. A nil held writes only where the
// project has no record. False means another sweeper moved the record first.
func (s *Store) SwapSecurityScanFiling(ctx context.Context, tenantID string, held, next *SecurityScanFiling) (bool, error) {
	const op = "SwapSecurityScanFiling"
	if next == nil {
		return false, &InvalidInputError{Field: "filing", Message: "a swap needs the record to write"}
	}
	if err := validateKeySegment("project_id", next.ProjectID); err != nil {
		return false, err
	}
	store, err := s.guardedKV(ctx, op, tenantID)
	if err != nil {
		return false, err
	}
	key := securityScanFilingKey(next.ProjectID)
	var raw []byte
	if held != nil {
		var current *SecurityScanFiling
		current, raw, err = loadRecord[SecurityScanFiling](ctx, op, store, key)
		if err != nil {
			return false, err
		}
		// The token is unique to a claim and the issue number is written once
		// over it, so the two identify the record.
		if current == nil || current.ProjectID != held.ProjectID || current.Token != held.Token || current.Issue != held.Issue {
			return false, nil
		}
	}
	return storeRecord(ctx, op, store, key, raw, next)
}

// DeleteSecurityScanFiling removes projectID's filing record. An absent record
// is not an error.
func (s *Store) DeleteSecurityScanFiling(ctx context.Context, tenantID, projectID string) error {
	const op = "DeleteSecurityScanFiling"
	if err := validateKeySegment("project_id", projectID); err != nil {
		return err
	}
	store, err := s.guardedKV(ctx, op, tenantID)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < fenceWriteAttempts; attempt++ {
		_, changed, err := removeRecord(ctx, op, store, securityScanFilingKey(projectID), func(f *SecurityScanFiling) bool {
			return f.ProjectID == projectID
		})
		if err != nil || !changed {
			return err
		}
	}
	return &VersionConflictError{Entity: securityScanFilingEntityName, TenantID: tenantID, ID: projectID}
}
