// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"slices"
	"strconv"
	"strings"
	"time"
)

// =============================================================================
// Merge records — the merges the factory armed, one per pull request
// =============================================================================
//
// A record is written when the arm pass armed a pull request (plan 2364) and
// lives until the steps after the merge are done. Undoing the arming only
// clears its Armed flag: the pull request may be merged, and the after-merge
// step still needs the head and the branch. That step, or a pull request
// closed without a merge, deletes the record. Every write is decided under
// the version guard of store_records.go, in the tenant's own store.

const (
	mergeRecordEntityType = "sdlc_merge_record"
	mergeRecordEntityName = "merge record"
)

// MergeRecord is one pull request the factory armed.
type MergeRecord struct {
	// ID is the DAO entity id, derived from ProjectID and Number.
	ID uint64 `json:"-"`

	ProjectID string `json:"project_id"`

	// Number is the pull request.
	Number int `json:"number"`

	// Head is the head the merge was armed on, and Branch the source branch
	// it was on.
	Head   string `json:"head"`
	Branch string `json:"branch"`

	// Armed reports the arming still stands. False is a record kept for the
	// after-merge step.
	Armed bool `json:"armed"`

	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// EntityID implements the DAO entity contract.
func (r *MergeRecord) EntityID() uint64 { return r.ID }

// SetEntityID implements the DAO entity contract.
func (r *MergeRecord) SetEntityID(id uint64) { r.ID = id }

// GetVersion implements the DAO's Versioned contract.
func (r *MergeRecord) GetVersion() int64 { return r.Version }

// SetVersion implements the DAO's Versioned contract.
func (r *MergeRecord) SetVersion(version int64) { r.Version = version }

// Validate refuses a record that names no pull request, head or branch.
func (r *MergeRecord) Validate() error {
	if err := r.validateAddress(); err != nil {
		return err
	}
	if strings.TrimSpace(r.Head) == "" {
		return &InvalidInputError{Field: "merge_record.head", Message: "must not be empty"}
	}
	if strings.TrimSpace(r.Branch) == "" {
		return &InvalidInputError{Field: "merge_record.branch", Message: "must not be empty"}
	}
	return nil
}

// validateAddress refuses a record that names no pull request.
func (r *MergeRecord) validateAddress() error {
	if r == nil {
		return &InvalidInputError{Field: "merge_record", Message: "must not be nil"}
	}
	if err := validateKeySegment("project_id", r.ProjectID); err != nil {
		return err
	}
	if r.Number <= 0 {
		return &InvalidInputError{Field: "merge_record.number", Message: "pull requests are numbered from one"}
	}
	return nil
}

// isFor reports the record is the pull request's own. A digest collision
// leaves another one's record in the slot.
func (r *MergeRecord) isFor(projectID string, number int) bool {
	return r != nil && r.ProjectID == projectID && r.Number == number
}

// mergeRecordRef names a pull request in errors.
func mergeRecordRef(projectID string, number int) string {
	return projectID + "#" + strconv.Itoa(number)
}

// mergeRecordID is the entity id of a pull request's record.
func mergeRecordID(projectID string, number int) uint64 {
	return entityIDFor("merge-record\x00" + projectID + "\x00" + strconv.Itoa(number))
}

// mergeRecordKey is where a pull request's record lives.
func mergeRecordKey(projectID string, number int) string {
	return recordKey(mergeRecordEntityType, mergeRecordID(projectID, number))
}

// mergeRecordConflict is the refusal of a write at a version other than the
// stored one.
func mergeRecordConflict(tenantID string, record *MergeRecord) error {
	return &VersionConflictError{
		Entity: mergeRecordEntityName, TenantID: tenantID,
		ID: mergeRecordRef(record.ProjectID, record.Number), Expected: record.Version,
	}
}

var _ ArmedMergeRecords = (*Store)(nil)

// SaveArmedMerge records that the pull request is armed on record.Head. The
// write is guarded on the version the record was read at; zero creates one
// that must not exist yet. A save at any other version is refused with a
// VersionConflictError. On success the record is armed and its Version and
// stamps are advanced in place.
func (s *Store) SaveArmedMerge(ctx context.Context, tenantID string, record *MergeRecord) error {
	if err := record.Validate(); err != nil {
		return err
	}
	store, err := s.guardedKV(ctx, "SaveArmedMerge", tenantID)
	if err != nil {
		return err
	}
	key := mergeRecordKey(record.ProjectID, record.Number)
	held, raw, err := loadRecord[MergeRecord](ctx, "SaveArmedMerge", store, key)
	if err != nil {
		return err
	}
	now := s.now()
	next := *record
	next.ID = mergeRecordID(record.ProjectID, record.Number)
	next.Armed = true
	next.Version = record.Version + 1
	next.CreatedAt = now
	next.UpdatedAt = now
	switch {
	case held == nil && record.Version != 0:
		// Only a writer that read no record, at version 0, may create one.
		return mergeRecordConflict(tenantID, record)
	case held != nil && (!held.isFor(record.ProjectID, record.Number) || held.Version != record.Version):
		return mergeRecordConflict(tenantID, record)
	case held != nil:
		next.CreatedAt = held.CreatedAt
	}
	applied, err := storeRecord(ctx, "SaveArmedMerge", store, key, raw, &next)
	if err != nil {
		return err
	}
	if !applied {
		return mergeRecordConflict(tenantID, record)
	}
	*record = next
	return nil
}

// ArmedMerge implements ArmedMergeRecords. A record whose arming was
// forgotten reads as nothing armed.
func (s *Store) ArmedMerge(ctx context.Context, tenantID, projectID string, number int) (ArmedMerge, bool, error) {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return ArmedMerge{}, false, err
	}
	store, err := s.tenantKV(ctx, "ArmedMerge", tenantID)
	if err != nil {
		return ArmedMerge{}, false, err
	}
	held, _, err := loadRecord[MergeRecord](ctx, "ArmedMerge", store, mergeRecordKey(projectID, number))
	if err != nil {
		return ArmedMerge{}, false, err
	}
	if !held.isFor(projectID, number) || !held.Armed {
		return ArmedMerge{}, false, nil
	}
	return ArmedMerge{Number: held.Number, Head: held.Head}, true, nil
}

// ForgetArmedMerge implements ArmedMergeRecords. It clears the arming and
// keeps the record for the after-merge step. When another writer moves the
// record first it is read and judged again, so a pull request armed on
// another head in the meantime stays armed. Every lost round means another
// writer's write landed, so the loop ends.
func (s *Store) ForgetArmedMerge(ctx context.Context, tenantID, projectID string, record ArmedMerge) error {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return err
	}
	store, err := s.guardedKV(ctx, "ForgetArmedMerge", tenantID)
	if err != nil {
		return err
	}
	key := mergeRecordKey(projectID, record.Number)
	for {
		held, raw, err := loadRecord[MergeRecord](ctx, "ForgetArmedMerge", store, key)
		if err != nil {
			return err
		}
		if !held.isFor(projectID, record.Number) || !held.Armed || held.Head != record.Head {
			return nil
		}
		held.Armed = false
		held.Version++
		held.UpdatedAt = s.now()
		applied, err := storeRecord(ctx, "ForgetArmedMerge", store, key, raw, held)
		if err != nil || applied {
			return err
		}
		if err := ctx.Err(); err != nil {
			return backendError("ForgetArmedMerge", err)
		}
	}
}

// ListMergeRecords returns every record of the project, armed or not, by
// pull request number.
func (s *Store) ListMergeRecords(ctx context.Context, tenantID, projectID string) ([]*MergeRecord, error) {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return nil, err
	}
	store, err := s.tenantKV(ctx, "ListMergeRecords", tenantID)
	if err != nil {
		return nil, err
	}
	records, err := scanRecords[MergeRecord](ctx, "ListMergeRecords", store, mergeRecordEntityType)
	if err != nil {
		return nil, err
	}
	records = slices.DeleteFunc(records, func(r *MergeRecord) bool { return r.ProjectID != projectID })
	for _, record := range records {
		record.ID = mergeRecordID(record.ProjectID, record.Number)
	}
	slices.SortFunc(records, func(a, b *MergeRecord) int { return a.Number - b.Number })
	return records, nil
}

// DeleteMergeRecord removes the record as it was read: one written since, so
// a pull request armed again, is kept and the delete is refused with a
// VersionConflictError. Deleting an absent record is not an error.
func (s *Store) DeleteMergeRecord(ctx context.Context, tenantID string, record *MergeRecord) error {
	if err := record.validateAddress(); err != nil {
		return err
	}
	store, err := s.guardedKV(ctx, "DeleteMergeRecord", tenantID)
	if err != nil {
		return err
	}
	stale := false
	_, changed, err := removeRecord(ctx, "DeleteMergeRecord", store, mergeRecordKey(record.ProjectID, record.Number), func(held *MergeRecord) bool {
		if !held.isFor(record.ProjectID, record.Number) {
			return false
		}
		stale = held.Version != record.Version
		return !stale
	})
	if err != nil {
		return err
	}
	if changed || stale {
		return mergeRecordConflict(tenantID, record)
	}
	return nil
}
