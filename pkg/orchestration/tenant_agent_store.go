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

package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// TenantAgentStore persists each tenant's one TenantAgent appointment. Every
// method acts on the named tenant only and refuses a context scoped to
// another tenant.
type TenantAgentStore interface {
	// CreateTenantAgent stores the tenant's appointment; it refuses
	// (*TenantAgentExistsError) when one exists.
	CreateTenantAgent(ctx context.Context, tenantID string, agent *TenantAgent) error

	// UpdateTenantAgent replaces the tenant's appointment; it refuses
	// (*UnknownTenantAgentError) when none exists and keeps CreatedAt.
	UpdateTenantAgent(ctx context.Context, tenantID string, agent *TenantAgent) error

	// GetTenantAgent reads the tenant's appointment, or returns
	// *UnknownTenantAgentError when none exists.
	GetTenantAgent(ctx context.Context, tenantID string) (*TenantAgent, error)

	// DeleteTenantAgent removes the tenant's appointment. It is idempotent.
	DeleteTenantAgent(ctx context.Context, tenantID string) error

	// ReleaseTenantAgent removes the appointment only while it is
	// byte-for-byte the one claimed wrote (CreateTenantAgent fills TenantID
	// and the timestamps into the struct it is given). A record changed or
	// replaced since then is left alone, and that is not an error.
	ReleaseTenantAgent(ctx context.Context, tenantID string, claimed *TenantAgent) error

	// ActivateTenantAgent moves the enrolling appointment written by the
	// attempt claimID to active and returns it. It refuses with
	// ErrTenantAgentClaimLost when the record is gone, another attempt
	// wrote it, or it is no longer enrolling.
	ActivateTenantAgent(ctx context.Context, tenantID, claimID string) (*TenantAgent, error)

	// RebindTenantAgent rebinds the appointment's Agent, and records
	// certThumbprint as its bound certificate when it is non-empty, only
	// while its Principal, State, ClaimID and CertThumbprint are still
	// observed's; it keeps the stored State, ClaimID and CreatedAt. It
	// refuses with *UnknownTenantAgentError when there is none and
	// ErrTenantAgentClaimLost when the record has changed.
	RebindTenantAgent(ctx context.Context, tenantID string, observed *TenantAgent, agent AgentRef, certThumbprint string) (*TenantAgent, error)

	// BeginRetireTenantAgent moves the appointment to retiring and returns
	// it. An active, legacy or already-retiring record is taken; an
	// enrolling record is refused with ErrTenantAgentEnrolling unless it
	// was last written before staleBefore, when it is taken over.
	BeginRetireTenantAgent(ctx context.Context, tenantID string, staleBefore time.Time) (*TenantAgent, error)

	// FinishRetireTenantAgent removes the appointment only while it is
	// byte-for-byte the retiring record BeginRetireTenantAgent returned.
	FinishRetireTenantAgent(ctx context.Context, tenantID string, held *TenantAgent) error
}

// tenantAgentStore is the single KV-backed TenantAgentStore. Like the agent
// catalog it holds metadata only.
type tenantAgentStore struct {
	kv      interfaces.KVStore
	auditor StoreAuditor
	now     func() time.Time

	// recordMu serializes each tenant's read-modify-write of its one record
	// within this process, which saves a losing round trip in-process. It
	// decides nothing across instances: the guarded writes below do.
	recordMu keyedMutex

	// creator, deleter and swapper are kv's put-if-absent, compare-and-delete
	// and compare-and-swap, found by type assertion when the store is built.
	// A write that needs one refuses when it is missing, because only they
	// decide a race between store instances (separate nodes) sharing the KV.
	creator guardedCreator
	deleter guardedDeleter
	swapper guardedSwapper
}

// Compile-time interface satisfaction check.
var _ TenantAgentStore = (*tenantAgentStore)(nil)

// NewTenantAgentStore returns a TenantAgentStore backed by kv.
func NewTenantAgentStore(kv interfaces.KVStore, opts ...StoreOption) TenantAgentStore {
	cfg := newStoreConfig(opts...)
	store := &tenantAgentStore{kv: kv, auditor: cfg.auditor, now: func() time.Time { return time.Now().UTC() }}
	store.creator, _ = kv.(guardedCreator)
	store.deleter, _ = kv.(guardedDeleter)
	store.swapper, _ = kv.(guardedSwapper)
	return store
}

// NewInMemoryTenantAgentStore returns a memory-backed binding of the store
// returned by NewTenantAgentStore, for tests and embedded use.
func NewInMemoryTenantAgentStore() TenantAgentStore {
	return NewTenantAgentStore(NewMemoryTaskKV())
}

// begin runs the checks every call makes before touching the KV.
func (s *tenantAgentStore) begin(ctx context.Context, tenantID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.kv == nil {
		return &AgentCatalogStoreError{Message: "kv store must not be nil"}
	}
	return scopeCheck(ctx, normalizeStoreTenant(tenantID))
}

func tenantAgentKey(tenantID string) (string, error) {
	key, err := entityKey(tenantAgentKeyspace, normalizeStoreTenant(tenantID), "tenant_agent_id", TenantAgentRecordID)
	if err != nil {
		return "", catalogKeyError(err)
	}
	return key, nil
}

// CreateTenantAgent stores the tenant's first appointment.
func (s *tenantAgentStore) CreateTenantAgent(ctx context.Context, tenantID string, agent *TenantAgent) error {
	err := s.writeTenantAgent(ctx, tenantID, agent, true)
	s.audit(ctx, AuditActionCreate, tenantID, err)
	return err
}

// UpdateTenantAgent replaces the tenant's existing appointment.
func (s *tenantAgentStore) UpdateTenantAgent(ctx context.Context, tenantID string, agent *TenantAgent) error {
	err := s.writeTenantAgent(ctx, tenantID, agent, false)
	s.audit(ctx, AuditActionUpdate, tenantID, err)
	return err
}

// writeTenantAgent is CreateTenantAgent and UpdateTenantAgent. The tenant
// argument is authoritative: the record's TenantID is overwritten with it
// before validation, so a record can never name a tenant other than its key.
func (s *tenantAgentStore) writeTenantAgent(ctx context.Context, tenantID string, agent *TenantAgent, create bool) error {
	if err := s.begin(ctx, tenantID); err != nil {
		return err
	}
	if agent == nil {
		return &InputValidationError{Field: "tenant_agent", Message: "must not be nil"}
	}
	tenant := normalizeStoreTenant(tenantID)
	agent.TenantID = tenant
	if err := agent.Validate(); err != nil {
		return err
	}
	key, err := tenantAgentKey(tenant)
	if err != nil {
		return err
	}

	if s.creator == nil || s.swapper == nil {
		return &AgentCatalogStoreError{Message: "tenant agents need a store that can decide a write; this one cannot guard a write"}
	}

	unlock := s.recordMu.lock(tenant)
	defer unlock()

	// Each write is decided by the store: another instance may write between
	// a load and the write that follows it, and then the loop reads again.
	for attempt := 0; attempt < maxConclusionSwapAttempts; attempt++ {
		held, raw, err := s.loadTenantAgent(ctx, key, tenant)
		switch {
		case err == nil && create:
			return &TenantAgentExistsError{TenantID: tenant, Principal: held.Principal}
		case err != nil && (!create || !errors.Is(err, ErrTenantAgentUnknown)):
			return err
		}
		now := s.now()
		agent.UpdatedAt = now
		agent.CreatedAt = now
		if held != nil {
			agent.CreatedAt = held.CreatedAt
		}
		data, err := json.Marshal(agent)
		if err != nil {
			return &AgentCatalogStoreError{Message: "failed to marshal tenant agent: " + err.Error(), Cause: err}
		}
		var written bool
		if create {
			written, err = s.creator.PutIfAbsent(ctx, key, data)
		} else {
			written, err = s.swapper.CompareAndSwap(ctx, key, raw, data)
		}
		if err != nil {
			return &AgentCatalogStoreError{Message: "failed to write tenant agent: " + err.Error(), Cause: err}
		}
		if written {
			return nil
		}
		// Not written: a create meets the record that won (the next load
		// refuses with it) or, if that record was deleted in between, tries
		// again; an update swaps against the record that is held now.
	}
	return &AgentCatalogStoreError{Message: "tenant agent write is contended; the record kept changing under it"}
}

// ReleaseTenantAgent removes the tenant's appointment only while it is
// byte-for-byte the record claimed wrote (CreateTenantAgent fills TenantID
// and the timestamps into the struct it is given). A record changed or
// replaced since then is left alone, and that is not an error.
func (s *tenantAgentStore) ReleaseTenantAgent(ctx context.Context, tenantID string, claimed *TenantAgent) error {
	err := s.releaseTenantAgent(ctx, tenantID, claimed)
	s.audit(ctx, AuditActionDelete, tenantID, err)
	return err
}

func (s *tenantAgentStore) releaseTenantAgent(ctx context.Context, tenantID string, claimed *TenantAgent) error {
	if err := s.begin(ctx, tenantID); err != nil {
		return err
	}
	if claimed == nil {
		return &InputValidationError{Field: "tenant_agent", Message: "must not be nil"}
	}
	if s.deleter == nil {
		return &AgentCatalogStoreError{Message: "tenant agents need a store that can decide a write; this one cannot guard a write"}
	}
	tenant := normalizeStoreTenant(tenantID)
	key, err := tenantAgentKey(tenant)
	if err != nil {
		return err
	}
	data, err := json.Marshal(claimed)
	if err != nil {
		return &AgentCatalogStoreError{Message: "failed to marshal tenant agent: " + err.Error(), Cause: err}
	}

	unlock := s.recordMu.lock(tenant)
	defer unlock()

	if _, err := s.deleter.CompareAndDelete(ctx, key, data); err != nil {
		if qerrors.IsNotFound(err) {
			return nil
		}
		return &AgentCatalogStoreError{Message: "failed to release tenant agent: " + err.Error(), Cause: err}
	}
	return nil
}

// GetTenantAgent reads the tenant's appointment.
func (s *tenantAgentStore) GetTenantAgent(ctx context.Context, tenantID string) (*TenantAgent, error) {
	if err := s.begin(ctx, tenantID); err != nil {
		return nil, err
	}
	key, err := tenantAgentKey(tenantID)
	if err != nil {
		return nil, err
	}
	agent, _, err := s.loadTenantAgent(ctx, key, normalizeStoreTenant(tenantID))
	return agent, err
}

// loadTenantAgent reads the tenant's appointment and the raw bytes it was
// decoded from, which a compare-and-swap of the record needs.
func (s *tenantAgentStore) loadTenantAgent(ctx context.Context, key, tenantID string) (*TenantAgent, []byte, error) {
	data, err := s.kv.Get(ctx, key)
	if err != nil {
		if qerrors.IsNotFound(err) {
			return nil, nil, &UnknownTenantAgentError{TenantID: tenantID}
		}
		return nil, nil, &AgentCatalogStoreError{Message: "failed to read tenant agent: " + err.Error(), Cause: err}
	}
	if len(data) == 0 {
		return nil, nil, &UnknownTenantAgentError{TenantID: tenantID}
	}
	var agent TenantAgent
	if err := json.Unmarshal(data, &agent); err != nil {
		return nil, nil, &AgentCatalogStoreError{Message: "failed to unmarshal tenant agent: " + err.Error(), Cause: err}
	}
	agent.TenantID = tenantID
	return &agent, data, nil
}

// DeleteTenantAgent removes the tenant's appointment; a missing one is
// success.
func (s *tenantAgentStore) DeleteTenantAgent(ctx context.Context, tenantID string) error {
	err := s.deleteTenantAgent(ctx, tenantID)
	s.audit(ctx, AuditActionDelete, tenantID, err)
	return err
}

func (s *tenantAgentStore) deleteTenantAgent(ctx context.Context, tenantID string) error {
	if err := s.begin(ctx, tenantID); err != nil {
		return err
	}
	tenant := normalizeStoreTenant(tenantID)
	key, err := tenantAgentKey(tenant)
	if err != nil {
		return err
	}

	unlock := s.recordMu.lock(tenant)
	defer unlock()

	if err := s.kv.Delete(ctx, key); err != nil {
		if qerrors.IsNotFound(err) {
			return nil
		}
		return &AgentCatalogStoreError{Message: "failed to delete tenant agent: " + err.Error(), Cause: err}
	}
	return nil
}

// ActivateTenantAgent implements TenantAgentStore.
func (s *tenantAgentStore) ActivateTenantAgent(ctx context.Context, tenantID, claimID string) (*TenantAgent, error) {
	agent, err := s.swapTenantAgent(ctx, tenantID, func(held *TenantAgent) error {
		if held == nil || claimID == "" || held.ClaimID != claimID || held.State != TenantAgentEnrolling {
			return ErrTenantAgentClaimLost
		}
		held.State = TenantAgentActive
		return nil
	})
	s.audit(ctx, AuditActionUpdate, tenantID, err)
	return agent, err
}

// RebindTenantAgent implements TenantAgentStore.
func (s *tenantAgentStore) RebindTenantAgent(ctx context.Context, tenantID string, observed *TenantAgent, agent AgentRef, certThumbprint string) (*TenantAgent, error) {
	if observed == nil {
		err := &InputValidationError{Field: "tenant_agent", Message: "must not be nil"}
		s.audit(ctx, AuditActionUpdate, tenantID, err)
		return nil, err
	}
	rebound, err := s.swapTenantAgent(ctx, tenantID, func(held *TenantAgent) error {
		if held == nil {
			return &UnknownTenantAgentError{TenantID: normalizeStoreTenant(tenantID)}
		}
		if held.Principal != observed.Principal || held.State != observed.State || held.ClaimID != observed.ClaimID ||
			held.CertThumbprint != observed.CertThumbprint {
			return ErrTenantAgentClaimLost
		}
		held.Agent = agent
		if certThumbprint != "" {
			held.CertThumbprint = certThumbprint
		}
		return nil
	})
	s.audit(ctx, AuditActionUpdate, tenantID, err)
	return rebound, err
}

// BeginRetireTenantAgent implements TenantAgentStore.
func (s *tenantAgentStore) BeginRetireTenantAgent(ctx context.Context, tenantID string, staleBefore time.Time) (*TenantAgent, error) {
	agent, err := s.swapTenantAgent(ctx, tenantID, func(held *TenantAgent) error {
		if held == nil {
			return &UnknownTenantAgentError{TenantID: normalizeStoreTenant(tenantID)}
		}
		if held.State == TenantAgentEnrolling && !held.UpdatedAt.Before(staleBefore) {
			return ErrTenantAgentEnrolling
		}
		held.State = TenantAgentRetiring
		return nil
	})
	s.audit(ctx, AuditActionUpdate, tenantID, err)
	return agent, err
}

// FinishRetireTenantAgent implements TenantAgentStore.
func (s *tenantAgentStore) FinishRetireTenantAgent(ctx context.Context, tenantID string, held *TenantAgent) error {
	var err error
	if held == nil || held.State != TenantAgentRetiring {
		err = &InputValidationError{Field: "tenant_agent", Message: "must be the retiring record"}
	} else {
		err = s.releaseTenantAgent(ctx, tenantID, held)
	}
	s.audit(ctx, AuditActionDelete, tenantID, err)
	return err
}

// swapTenantAgent reads the tenant's record, lets decide change it (held is
// nil when there is none) and writes the change with compare-and-swap,
// reading again when another writer got in between. It returns the record
// as written.
func (s *tenantAgentStore) swapTenantAgent(ctx context.Context, tenantID string, decide func(held *TenantAgent) error) (*TenantAgent, error) {
	if err := s.begin(ctx, tenantID); err != nil {
		return nil, err
	}
	tenant := normalizeStoreTenant(tenantID)
	key, err := tenantAgentKey(tenant)
	if err != nil {
		return nil, err
	}
	if s.swapper == nil {
		return nil, &AgentCatalogStoreError{Message: "tenant agents need a store that can decide a write; this one cannot guard a write"}
	}

	unlock := s.recordMu.lock(tenant)
	defer unlock()

	for attempt := 0; attempt < maxConclusionSwapAttempts; attempt++ {
		held, raw, err := s.loadTenantAgent(ctx, key, tenant)
		if err != nil && !errors.Is(err, ErrTenantAgentUnknown) {
			return nil, err
		}
		if err := decide(held); err != nil {
			return nil, err
		}
		held.UpdatedAt = s.now()
		data, err := json.Marshal(held)
		if err != nil {
			return nil, &AgentCatalogStoreError{Message: "failed to marshal tenant agent: " + err.Error(), Cause: err}
		}
		written, err := s.swapper.CompareAndSwap(ctx, key, raw, data)
		if err != nil {
			if qerrors.IsNotFound(err) {
				continue
			}
			return nil, &AgentCatalogStoreError{Message: "failed to write tenant agent: " + err.Error(), Cause: err}
		}
		if written {
			return held, nil
		}
	}
	return nil, &AgentCatalogStoreError{Message: "tenant agent write is contended; the record kept changing under it"}
}

// audit emits exactly one store event per mutating call, recording a refused
// attempt with Success false.
func (s *tenantAgentStore) audit(ctx context.Context, action, tenantID string, err error) {
	emitStoreAudit(ctx, s.auditor, StoreAuditEvent{
		TenantID:   normalizeStoreTenant(tenantID),
		Resource:   AuditResourceTenantAgent,
		ResourceID: TenantAgentRecordID,
		Action:     action,
		Success:    err == nil,
	})
}
