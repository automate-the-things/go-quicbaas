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
	"errors"
	"strings"
	"time"
)

// =============================================================================
// Main health — main's CI result, recorded per project (SF-LN-03)
// =============================================================================
//
// The launch gate admits only main-fix work while main is red (plan 2360,
// S2). The record holds the CI state of the head of the project's default
// branch as last read from the forge, so every pass reads one answer rather
// than asking the forge again. It is kept in the store like the merge train's
// ledger: one record per project, written under a version guard.

const (
	mainHealthEntityType = "sdlc_main_health"
	mainHealthEntityName = "main health"
)

// MainHealth is the CI state of the head of a project's default branch.
type MainHealth struct {
	// ID is the DAO entity id, derived from ProjectID.
	ID uint64 `json:"-"`

	ProjectID string `json:"project_id"`

	// Branch and HeadSHA are the default branch and the head its CI was read
	// on.
	Branch  string `json:"branch"`
	HeadSHA string `json:"head_sha"`

	// CI is the head's state as the base admission reads it (CIFailure is
	// red; pending and no checks are not).
	CI CIState `json:"ci"`

	// CheckedAt is when the forge was read.
	CheckedAt time.Time `json:"checked_at"`

	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// EntityID implements the DAO entity contract.
func (h *MainHealth) EntityID() uint64 { return h.ID }

// SetEntityID implements the DAO entity contract.
func (h *MainHealth) SetEntityID(id uint64) { h.ID = id }

// GetVersion implements the DAO's Versioned contract.
func (h *MainHealth) GetVersion() int64 { return h.Version }

// SetVersion implements the DAO's Versioned contract.
func (h *MainHealth) SetVersion(version int64) { h.Version = version }

// Validate refuses a record with no project or no branch.
func (h *MainHealth) Validate() error {
	if h == nil {
		return &InvalidInputError{Field: "main_health", Message: "must not be nil"}
	}
	if h.ProjectID == "" {
		return &InvalidInputError{Field: "project_id", Message: "must not be empty"}
	}
	if err := validateKeySegment("project_id", h.ProjectID); err != nil {
		return err
	}
	if strings.TrimSpace(h.Branch) == "" {
		return &InvalidInputError{Field: "main_health.branch", Message: "must not be empty"}
	}
	return nil
}

// Base is the record as the launch gate reads it (GateLaneLaunch).
func (h *MainHealth) Base() BaseState {
	if h == nil {
		return BaseState{}
	}
	return BaseState{Branch: h.Branch, HeadSHA: h.HeadSHA, CI: h.CI}
}

// mainHealthKey is the identity a record's entity id derives from.
func mainHealthKey(projectID string) string { return "main-health\x00" + projectID }

// mainHealthRecordKey is where a project's main-health record lives.
func mainHealthRecordKey(projectID string) string {
	return recordKey(mainHealthEntityType, entityIDFor(mainHealthKey(projectID)))
}

// MainHealthStore reads and writes the main-health record. *Store satisfies
// it.
type MainHealthStore interface {
	// GetMainHealth returns the project's record, or a NotFoundError when
	// none was written yet.
	GetMainHealth(ctx context.Context, tenantID, projectID string) (*MainHealth, error)

	// SaveMainHealth writes the record guarded on the version it was read
	// at; zero creates one that must not exist yet.
	SaveMainHealth(ctx context.Context, tenantID string, health *MainHealth) error
}

var _ MainHealthStore = (*Store)(nil)

// GetMainHealth implements MainHealthStore.
func (s *Store) GetMainHealth(ctx context.Context, tenantID, projectID string) (*MainHealth, error) {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return nil, err
	}
	store, err := s.tenantKV(ctx, "GetMainHealth", tenantID)
	if err != nil {
		return nil, err
	}
	health, _, err := loadRecord[MainHealth](ctx, "GetMainHealth", store, mainHealthRecordKey(projectID))
	if err != nil {
		return nil, err
	}
	if health == nil || health.ProjectID != projectID {
		// Absent, or a digest collision: the slot holds another project's
		// record.
		return nil, &NotFoundError{Entity: mainHealthEntityName, TenantID: tenantID, ID: projectID}
	}
	health.ID = entityIDFor(mainHealthKey(projectID))
	return health, nil
}

// SaveMainHealth implements MainHealthStore. On success the record's Version
// and stamps are advanced in place.
func (s *Store) SaveMainHealth(ctx context.Context, tenantID string, health *MainHealth) error {
	if err := health.Validate(); err != nil {
		return err
	}
	store, err := s.guardedKV(ctx, "SaveMainHealth", tenantID)
	if err != nil {
		return err
	}
	key := mainHealthRecordKey(health.ProjectID)
	held, raw, err := loadRecord[MainHealth](ctx, "SaveMainHealth", store, key)
	if err != nil {
		return err
	}
	conflict := &VersionConflictError{
		Entity: mainHealthEntityName, TenantID: tenantID, ID: health.ProjectID, Expected: health.Version,
	}
	switch {
	case held == nil && health.Version != 0:
		// Only a writer that read no record, at version 0, may create one.
		return conflict
	case held != nil && (held.ProjectID != health.ProjectID || held.Version != health.Version):
		return conflict
	}
	now := s.now()
	next := *health
	next.ID = entityIDFor(mainHealthKey(health.ProjectID))
	next.Version = health.Version + 1
	next.UpdatedAt = now
	if health.Version == 0 {
		next.CreatedAt = now
	}
	applied, err := storeRecord(ctx, "SaveMainHealth", store, key, raw, &next)
	if err != nil {
		return err
	}
	if !applied {
		return conflict
	}
	*health = next
	return nil
}

// RecordMainHealth reads the CI state of the head of branch, the project's
// default branch (orchestration.Project.Git.DefaultBranch, as the issue
// source reads it; the binding names none), on the binding's repository
// (readBaseState; a blank branch is FallbackDefaultBranch) and saves it over the project's held record, at the
// held version (zero when none is held). A forge read that fails is returned
// and nothing is saved. now stamps CheckedAt and judges the checks.
func RecordMainHealth(ctx context.Context, tenantID string, forge ForgeBackend, store MainHealthStore, binding *ProjectBinding, branch string, now time.Time) (*MainHealth, error) {
	if binding == nil {
		return nil, &InvalidInputError{Field: "binding", Message: "must not be nil"}
	}
	if binding.ProjectID == "" {
		return nil, &InvalidInputError{Field: "project_id", Message: "must not be empty"}
	}
	if forge == nil || store == nil {
		return nil, &InvalidInputError{Field: "main_health", Message: "a forge and a store are required"}
	}
	// The record's version is captured BEFORE the forge is sampled, so a
	// newer observation another poll saves while this one reads the forge
	// moves the version and this slower write loses the guarded save
	// instead of overwriting it.
	var version int64
	var createdAt time.Time
	held, err := store.GetMainHealth(ctx, tenantID, binding.ProjectID)
	switch {
	case err == nil:
		version, createdAt = held.Version, held.CreatedAt
		if now.Before(held.CheckedAt) {
			return nil, &VersionConflictError{Entity: mainHealthEntityType, TenantID: tenantID, ID: binding.ProjectID, Expected: version}
		}
	case !errors.Is(err, ErrNotFound):
		return nil, err
	}
	base, err := readBaseState(ctx, forge, binding.Repo(), branch, now)
	if err != nil {
		return nil, err
	}
	health := &MainHealth{
		ProjectID: binding.ProjectID,
		Branch:    base.Branch,
		HeadSHA:   base.HeadSHA,
		CI:        base.CI,
		CheckedAt: now,
		Version:   version,
		CreatedAt: createdAt,
	}
	if err := store.SaveMainHealth(ctx, tenantID, health); err != nil {
		return nil, err
	}
	return health, nil
}
