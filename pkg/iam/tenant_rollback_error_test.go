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

package iam

import (
	"context"
	"errors"
	"strings"
	"testing"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// failingRoleSeeder fails every role seed with err.
type failingRoleSeeder struct{ err error }

func (s failingRoleSeeder) SeedBuiltInRoles(context.Context, string) error { return s.err }

func (s failingRoleSeeder) DeleteBuiltInRoles(context.Context, string) error { return nil }

// deleteFailingTenantStorage is the mock storage whose DeleteTenant fails,
// so a creation's rollback cannot remove the tenant record.
type deleteFailingTenantStorage struct {
	*mockTenantStorage
	err error
}

func (s *deleteFailingTenantStorage) DeleteTenant(context.Context, string) error { return s.err }

// TestCreateTenant_RollbackFailureIsTyped proves a role-seed failure whose
// rollback fails carries a *TenantRollbackError, and one whose rollback is
// clean does not, so a caller can tell a replayable failure from one that
// may have left the tenant behind.
func TestCreateTenant_RollbackFailureIsTyped(t *testing.T) {
	seedErr := errors.New("seed met a leader election")
	deleteErr := errors.New("tenant delete failed")

	t.Run("rollback_failed", func(t *testing.T) {
		mgr := NewDefaultTenantManager(&deleteFailingTenantStorage{mockTenantStorage: newMockTenantStorage(), err: deleteErr})
		mgr.SetRoleSeeder(failingRoleSeeder{err: seedErr})

		_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
		var rollbackErr *TenantRollbackError
		if !errors.As(err, &rollbackErr) {
			t.Fatalf("CreateTenant error = %v, want a *TenantRollbackError", err)
		}
		if rollbackErr.TenantID != "burnin" {
			t.Errorf("TenantID = %q, want burnin", rollbackErr.TenantID)
		}
		if !errors.Is(err, seedErr) || !errors.Is(err, deleteErr) {
			t.Errorf("CreateTenant error = %v, want it to wrap the seed and the delete failure", err)
		}
	})

	t.Run("rollback_clean", func(t *testing.T) {
		mgr := newTestTenantManager()
		mgr.SetRoleSeeder(failingRoleSeeder{err: seedErr})

		_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
		if !errors.Is(err, seedErr) {
			t.Fatalf("CreateTenant error = %v, want it to wrap the seed cause", err)
		}
		var rollbackErr *TenantRollbackError
		if errors.As(err, &rollbackErr) {
			t.Fatalf("CreateTenant error = %v carries a *TenantRollbackError after a clean rollback", err)
		}
	})
}

// faultyEngine is an engine tenant provisioner whose steps fail on demand.
type faultyEngine struct {
	quotasErr, entitlementsErr, deleteErr error
	created, deleted                      bool
}

func (e *faultyEngine) CreateTenant(context.Context, string, string, string, ...qrdbsdk.CreateTenantOption) error {
	e.created = true
	return nil
}

func (e *faultyEngine) DeleteTenant(context.Context, string) error {
	e.deleted = true
	return e.deleteErr
}

func (e *faultyEngine) UpdateQuotas(context.Context, string, qrdbsdk.Quotas) error {
	return e.quotasErr
}

func (e *faultyEngine) UpdateEntitlements(context.Context, string, qrdbsdk.Entitlements) error {
	return e.entitlementsErr
}

// faultyDBProvisioner fails ProvisionTenant with err.
type faultyDBProvisioner struct{ err error }

func (p faultyDBProvisioner) ProvisionTenant(context.Context, string) error   { return p.err }
func (p faultyDBProvisioner) DeprovisionTenant(context.Context, string) error { return nil }

// faultyDEKProvisioner fails ProvisionDEK with err.
type faultyDEKProvisioner struct{ err error }

func (p faultyDEKProvisioner) ProvisionDEK(context.Context, string) error   { return p.err }
func (p faultyDEKProvisioner) DeprovisionDEK(context.Context, string) error { return nil }

// failingPromptSeeder fails every prompt seed with err.
type failingPromptSeeder struct{ err error }

func (s failingPromptSeeder) SeedTenant(context.Context, string) error { return s.err }

// createFailingTenantStorage is the mock storage whose CreateTenant fails.
type createFailingTenantStorage struct {
	*mockTenantStorage
	err error
}

func (s *createFailingTenantStorage) CreateTenant(context.Context, *Tenant) error { return s.err }

// TestCreateTenant_FailureAfterEngineCreateIsReplayUnsafe proves every
// failure after the engine tenant was created carries the rollback outcome:
// a clean rollback retired the ID (*TenantIDRetiredError), a failed engine
// delete is a *TenantRollbackError wrapping the delete failure. Either way a
// same-ID replay cannot succeed, so the error is replay-unsafe.
func TestCreateTenant_FailureAfterEngineCreateIsReplayUnsafe(t *testing.T) {
	stepErr := errors.New("step met a leader election")
	points := []struct {
		name  string
		setup func(m *DefaultTenantManager, e *faultyEngine, opts *CreateTenantOptions)
	}{
		{"quotas", func(_ *DefaultTenantManager, e *faultyEngine, opts *CreateTenantOptions) {
			e.quotasErr = stepErr
			opts.EngineQuotas = &qrdbsdk.Quotas{}
		}},
		{"entitlements", func(_ *DefaultTenantManager, e *faultyEngine, opts *CreateTenantOptions) {
			e.entitlementsErr = stepErr
			opts.EngineEntitlements = &qrdbsdk.Entitlements{}
		}},
		{"catalog_write", func(m *DefaultTenantManager, _ *faultyEngine, _ *CreateTenantOptions) {
			m.storage = &createFailingTenantStorage{mockTenantStorage: newMockTenantStorage(), err: stepErr}
		}},
		{"database_provision", func(m *DefaultTenantManager, _ *faultyEngine, _ *CreateTenantOptions) {
			m.SetProvisioner(faultyDBProvisioner{err: stepErr})
		}},
		{"dek", func(m *DefaultTenantManager, _ *faultyEngine, _ *CreateTenantOptions) {
			m.SetDEKProvisioner(faultyDEKProvisioner{err: stepErr})
		}},
		{"role_seed", func(m *DefaultTenantManager, _ *faultyEngine, _ *CreateTenantOptions) {
			m.SetRoleSeeder(failingRoleSeeder{err: stepErr})
		}},
		{"prompt_seed", func(m *DefaultTenantManager, _ *faultyEngine, _ *CreateTenantOptions) {
			m.SetPromptSeeder(failingPromptSeeder{err: stepErr})
		}},
	}
	for _, p := range points {
		for _, deleteFails := range []bool{false, true} {
			name := p.name + "/engine_delete_ok"
			if deleteFails {
				name = p.name + "/engine_delete_fails"
			}
			t.Run(name, func(t *testing.T) {
				deleteErr := errors.New("engine tenant delete failed")
				engine := &faultyEngine{}
				if deleteFails {
					engine.deleteErr = deleteErr
				}
				mgr := newTestTenantManager()
				mgr.SetQRDBTenantProvisioner(engine)
				opts := CreateTenantOptions{ID: "burnin", Name: "Burn-in"}
				p.setup(mgr, engine, &opts)

				_, err := mgr.CreateTenant(context.Background(), opts)
				if !errors.Is(err, stepErr) {
					t.Fatalf("CreateTenant error = %v, want it to wrap the step failure", err)
				}
				if !engine.deleted {
					t.Fatal("the rollback did not delete the engine tenant")
				}
				if !IsReplayUnsafe(err) {
					t.Errorf("CreateTenant error = %v is not replay-unsafe", err)
				}
				var retired *TenantIDRetiredError
				var rollbackErr *TenantRollbackError
				if deleteFails {
					if !errors.As(err, &rollbackErr) || !errors.Is(err, deleteErr) {
						t.Errorf("CreateTenant error = %v, want a *TenantRollbackError wrapping the delete failure", err)
					}
					return
				}
				if !errors.As(err, &retired) || retired.TenantID != "burnin" {
					t.Errorf("CreateTenant error = %v, want a *TenantIDRetiredError for burnin", err)
				}
				if errors.As(err, &rollbackErr) {
					t.Errorf("CreateTenant error = %v carries a *TenantRollbackError after a clean rollback", err)
				}
			})
		}
	}
}

func TestCreateTenant_GeneratedIDCleanRollbackIsReplaySafe(t *testing.T) {
	stepErr := errors.New("step met a leader election")
	for _, deleteFails := range []bool{false, true} {
		name := "engine_delete_ok"
		if deleteFails {
			name = "engine_delete_fails"
		}
		t.Run(name, func(t *testing.T) {
			engine := &faultyEngine{}
			if deleteFails {
				engine.deleteErr = errors.New("engine tenant delete failed")
			}
			mgr := newTestTenantManager()
			mgr.SetQRDBTenantProvisioner(engine)
			mgr.SetRoleSeeder(failingRoleSeeder{err: stepErr})

			_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{Name: "Generated"})
			if !errors.Is(err, stepErr) {
				t.Fatalf("CreateTenant error = %v, want it to wrap the step failure", err)
			}
			if !engine.deleted {
				t.Fatal("the rollback did not delete the engine tenant")
			}
			var rollbackErr *TenantRollbackError
			if deleteFails {
				if !IsReplayUnsafe(err) {
					t.Errorf("CreateTenant error = %v is not replay-unsafe after a failed rollback", err)
				}
				if !errors.As(err, &rollbackErr) {
					t.Errorf("CreateTenant error = %v, want a *TenantRollbackError", err)
				}
				return
			}
			if IsReplayUnsafe(err) {
				t.Errorf("CreateTenant error = %v is replay-unsafe after a clean rollback of a generated ID", err)
			}
			var retired *TenantIDRetiredError
			if errors.As(err, &retired) {
				t.Errorf("CreateTenant error = %v retires a generated ID", err)
			}
		})
	}
}

// TestCreateTenant_EntitlementFailureKeepsForbidden proves the rollback
// marker does not change the code a request-class engine error maps to.
func TestCreateTenant_EntitlementFailureKeepsForbidden(t *testing.T) {
	engine := &faultyEngine{entitlementsErr: &qrdbsdk.EntitlementError{TenantID: "burnin", Feature: "dedicated_wal"}}
	mgr := newTestTenantManager()
	mgr.SetQRDBTenantProvisioner(engine)

	_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{
		ID: "burnin", Name: "Burn-in", EngineEntitlements: &qrdbsdk.Entitlements{},
	})
	if dberrors.Code(err) != dberrors.ErrForbidden {
		t.Errorf("CreateTenant error = %v, want ErrForbidden", err)
	}
	var retired *TenantIDRetiredError
	if !errors.As(err, &retired) {
		t.Errorf("CreateTenant error = %v, want a *TenantIDRetiredError", err)
	}
}

// TestDeleteTenant_EngineCleanupLeaderLossIsTerminal pins that an engine
// tenant deletion interrupted by a leader election, after the catalog record
// is gone, is reported as replay-unsafe rather than as a retryable leader loss.
func TestDeleteTenant_EngineCleanupLeaderLossIsTerminal(t *testing.T) {
	engine := &faultyEngine{}
	mgr := newTestTenantManager()
	mgr.SetQRDBTenantProvisioner(engine)
	ctx := context.Background()

	if _, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "burnin", Name: "Burn-in"}); err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	notLeader := &qrdbservice.NotLeaderError{ShardID: 1}
	engine.deleteErr = notLeader

	err := mgr.DeleteTenant(ctx, "burnin")
	var cleanupErr *TenantEngineCleanupError
	if !errors.As(err, &cleanupErr) {
		t.Fatalf("DeleteTenant error = %v, want a *TenantEngineCleanupError", err)
	}
	if cleanupErr.TenantID != "burnin" {
		t.Errorf("TenantID = %q, want burnin", cleanupErr.TenantID)
	}
	if !IsReplayUnsafe(err) {
		t.Errorf("DeleteTenant error = %v, want it replay-unsafe", err)
	}
	if !errors.Is(err, notLeader) {
		t.Errorf("DeleteTenant error = %v, want it to reach the engine failure", err)
	}
	if dberrors.Code(err) != dberrors.ErrInternal {
		t.Errorf("DeleteTenant error code = %v, want ErrInternal", dberrors.Code(err))
	}
	if _, err := mgr.GetTenant(ctx, "burnin"); !dberrors.IsNotFound(err) {
		t.Errorf("GetTenant after the failed delete = %v, want not found", err)
	}
}

// TestCreateTenant_EntitlementRefusalHidesRollbackFailure proves an
// entitlement refusal whose rollback failed keeps the refusal's own text as
// its public reason, while the rollback failure stays reachable for the
// replay decision and the operator's log.
func TestCreateTenant_EntitlementRefusalHidesRollbackFailure(t *testing.T) {
	entErr := &qrdbsdk.EntitlementError{TenantID: "burnin", Feature: "dedicated_wal"}
	engine := &faultyEngine{entitlementsErr: entErr, deleteErr: errors.New("engine delete refused by peer node-b")}
	mgr := newTestTenantManager()
	mgr.SetQRDBTenantProvisioner(engine)

	_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{
		ID: "burnin", Name: "Burn-in", EngineEntitlements: &qrdbsdk.Entitlements{},
	})
	var qbErr *dberrors.QBError
	if !errors.As(err, &qbErr) || qbErr.Code != dberrors.ErrForbidden {
		t.Fatalf("CreateTenant error = %v, want ErrForbidden", err)
	}
	if qbErr.Err == nil || qbErr.Err.Error() != entErr.Error() {
		t.Errorf("public reason = %v, want exactly %q", qbErr.Err, entErr.Error())
	}
	var rollbackErr *TenantRollbackError
	if !errors.As(err, &rollbackErr) {
		t.Errorf("CreateTenant error = %v, want a *TenantRollbackError", err)
	}
	if !IsReplayUnsafe(err) {
		t.Errorf("IsReplayUnsafe(%v) = false, want true", err)
	}
	details := strings.Join(OperatorDetails(err), "; ")
	if !strings.Contains(details, "node-b") {
		t.Errorf("OperatorDetails = %q, want the rollback failure", details)
	}
}
