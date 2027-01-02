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

package iam

import (
	"context"
	"errors"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// requireResolvedCertificateRecords requires events to be one attempt record
// of a certificate change and the record resolving it with want, and returns
// the attempt.
func requireResolvedCertificateRecords(t *testing.T, events []*AuditEvent, want AuditOutcome) *AuditEvent {
	t.Helper()
	if len(events) != 2 {
		t.Fatalf("recorded %d events, want the attempt and its result", len(events))
	}
	requireResolves(t, events[0], events[1], want)
	return events[0]
}

// requireResolves requires pending to be an attempt record and resolution the
// record that states its result as want.
func requireResolves(t *testing.T, pending, resolution *AuditEvent, want AuditOutcome) {
	t.Helper()
	if pending.Outcome != AuditOutcomePending || pending.ID == "" {
		t.Fatalf("attempt record: outcome %q, id %q; want a pending record with an id", pending.Outcome, pending.ID)
	}
	if resolution.Outcome != want || resolution.Action != pending.Action || resolution.ID == "" || resolution.ID == pending.ID {
		t.Fatalf("resolution: outcome %q, action %q, id %q; want %q of %q with a fresh id", resolution.Outcome, resolution.Action, resolution.ID, want, pending.Action)
	}
	if got := resolution.Details["resolves_event_id"]; got != pending.ID {
		t.Fatalf("resolves_event_id = %v, want %s", got, pending.ID)
	}
	if _, failed := resolution.Details["failure"]; failed != (want == AuditOutcomeFailure) {
		t.Fatalf("failure detail present = %v for outcome %q", failed, want)
	}
}

var errAppWriteFailed = errors.New("application write failed")

// failingReplaceStorage is a store whose conditional replace and create fail.
type failingReplaceStorage struct {
	*MemoryStorage
	failCreate bool
}

func (s *failingReplaceStorage) CreateApp(ctx context.Context, app *Application) error {
	if s.failCreate {
		return errAppWriteFailed
	}
	return s.MemoryStorage.CreateApp(ctx, app)
}

func (s *failingReplaceStorage) ReplaceAppIf(context.Context, string, string, func(*Application) bool, *Application) (bool, error) {
	return false, errAppWriteFailed
}

// The attempt of a certificate change is recorded before the write and
// resolved after it: success for a won write, failure for a write that failed
// and for each try that lost, then success for the try that won.
func TestClientCertificatesAudit_PendingThenResult(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")

	t.Run("registration stored", func(t *testing.T) {
		t.Parallel()
		log := &recordingAuditLogger{}
		mgr := NewAppManager(NewMemoryStorage(), nil, WithAppAuditLogger(log))
		if _, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, validClientCert(t, "c")), "")); err != nil {
			t.Fatalf("RegisterApp: %v", err)
		}
		requireResolvedCertificateRecords(t, log.take(), AuditOutcomeSuccess)
	})

	t.Run("registration not stored", func(t *testing.T) {
		t.Parallel()
		log := &recordingAuditLogger{}
		mgr := NewAppManager(&failingReplaceStorage{MemoryStorage: NewMemoryStorage(), failCreate: true}, nil, WithAppAuditLogger(log))
		if _, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, validClientCert(t, "c")), "")); !errors.Is(err, errAppWriteFailed) {
			t.Fatalf("RegisterApp: err = %v, want the store failure", err)
		}
		requireResolvedCertificateRecords(t, log.take(), AuditOutcomeFailure)
	})

	t.Run("update failed", func(t *testing.T) {
		t.Parallel()
		log := &recordingAuditLogger{}
		storage := &failingReplaceStorage{MemoryStorage: NewMemoryStorage()}
		mgr := NewAppManager(storage, nil, WithAppAuditLogger(log))
		app, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, validClientCert(t, "old")), ""))
		if err != nil {
			t.Fatalf("RegisterApp: %v", err)
		}
		log.take()
		jwks := jwksOf(t, validClientCert(t, "new"))
		if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKS: &jwks}); !errors.Is(err, errAppWriteFailed) {
			t.Fatalf("UpdateAppInTenant: err = %v, want the store failure", err)
		}
		requireResolvedCertificateRecords(t, log.take(), AuditOutcomeFailure)
	})

	t.Run("update lost then won", func(t *testing.T) {
		t.Parallel()
		log := &recordingAuditLogger{}
		memory := NewMemoryStorage()
		app, err := NewAppManager(memory, nil).RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, validClientCert(t, "old")), ""))
		if err != nil {
			t.Fatalf("RegisterApp: %v", err)
		}
		storage := &betweenReadAndWriteStorage{MemoryStorage: memory}
		mgr := NewAppManager(storage, nil, WithAppAuditLogger(log))
		storage.between = func() {
			current, err := storage.MemoryStorage.GetApp(ctx, app.ClientID)
			if err != nil {
				t.Errorf("GetApp between: %v", err)
				return
			}
			current.Name = "renamed meanwhile"
			if err := storage.MemoryStorage.UpdateApp(ctx, current); err != nil {
				t.Errorf("UpdateApp between: %v", err)
			}
		}
		jwks := jwksOf(t, validClientCert(t, "new"))
		if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKS: &jwks}); err != nil {
			t.Fatalf("UpdateAppInTenant: %v", err)
		}
		events := log.take()
		if len(events) != 4 {
			t.Fatalf("recorded %d events, want two attempts, each with its result", len(events))
		}
		requireResolves(t, events[0], events[1], AuditOutcomeFailure)
		requireResolves(t, events[2], events[3], AuditOutcomeSuccess)
	})

	t.Run("update without a record", func(t *testing.T) {
		t.Parallel()
		log := &recordingAuditLogger{}
		kv := newMockKVStore()
		mgr := NewAppManager(NewBackendStorage(kv), nil, WithAppAuditLogger(log))
		app, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, validClientCert(t, "old")), ""))
		if err != nil {
			t.Fatalf("RegisterApp: %v", err)
		}
		log.take()
		// What an older build stored: the whole application under the client
		// ID alone, and no record of the tenant.
		appCtx, record := appTenantContext(ctx, "tenant-1"), appKey("tenant-1", app.ClientID)
		stored, err := kv.Get(appCtx, record)
		if err != nil {
			t.Fatalf("Get the record: %v", err)
		}
		putRaw(t, kv, "tenant-1", legacyAppKey(app.ClientID), stored)
		if err := kv.Delete(appCtx, record); err != nil {
			t.Fatalf("Delete the record: %v", err)
		}
		jwks := jwksOf(t, validClientCert(t, "new"))
		if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKS: &jwks}); !dberrors.IsNotFound(err) {
			t.Fatalf("UpdateAppInTenant: err = %v, want not found", err)
		}
		events := log.take()
		requireResolvedCertificateRecords(t, events, AuditOutcomeFailure)
		if got := events[1].Details["failure"]; got != "the application has no record" {
			t.Errorf("failure = %v, want that the application has no record", got)
		}
	})
}

// A result record the sink refuses neither undoes the committed change nor
// reports it as failed.
func TestClientCertificatesAudit_RefusedResultKeepsTheChange(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	log := &recordingAuditLogger{}
	storage := NewMemoryStorage()
	mgr := NewAppManager(storage, nil, WithAppAuditLogger(log))
	app, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, validClientCert(t, "old")), ""))
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	log.take()

	log.mu.Lock()
	log.failResolutions = true
	log.mu.Unlock()
	jwks := jwksOf(t, validClientCert(t, "new"))
	if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{JWKS: &jwks}); err != nil {
		t.Fatalf("UpdateAppInTenant with the result refused: %v", err)
	}
	stored, err := storage.GetApp(ctx, app.ClientID)
	if err != nil || stored.JWKS != jwks {
		t.Fatalf("the committed change was not kept: %v", err)
	}
	if events := log.take(); len(events) != 1 || events[0].Outcome != AuditOutcomePending {
		t.Fatalf("recorded %d events, want the attempt alone", len(events))
	}
}
