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
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestStore_ProjectInUse_ABoundProjectIsInUse proves the store answers the
// engine's in-use question from its bindings: unbound is not in use, bound
// is, and the seal under the delete fence reports the binding too.
func TestStore_ProjectInUse_ABoundProjectIsInUse(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)

	inUse, err := store.ProjectInUse(ctx, testTenant, testProject)
	if err != nil || inUse {
		t.Fatalf("ProjectInUse before a bind = %v, %v; want false, nil", inUse, err)
	}
	if _, err := store.PutBinding(ctx, testTenant, testBinding()); err != nil {
		t.Fatalf("PutBinding: %v", err)
	}
	inUse, err = store.ProjectInUse(ctx, testTenant, testProject)
	if err != nil || !inUse {
		t.Fatalf("ProjectInUse of a bound project = %v, %v; want true, nil", inUse, err)
	}
	if inUse, err := store.ProjectInUse(ctx, "tenant-other", testProject); err != nil || inUse {
		t.Fatalf("ProjectInUse in another tenant = %v, %v; want false, nil", inUse, err)
	}
	sealed, err := store.SealProjectInUse(ctx, testTenant, testProject)
	if err != nil || !sealed {
		t.Fatalf("SealProjectInUse of a bound project = %v, %v; want true, nil", sealed, err)
	}
}

// TestStore_ProjectInUse_UnreadableStoreIsAnError proves a binding store that
// cannot be read never answers "not in use".
func TestStore_ProjectInUse_UnreadableStoreIsAnError(t *testing.T) {
	resolver := newMemoryResolver()
	store, err := NewStore(resolver)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cause := errors.New("tenant barrier sealed")
	resolver.err = cause

	inUse, err := store.ProjectInUse(context.Background(), testTenant, testProject)
	if err == nil || inUse {
		t.Fatalf("ProjectInUse over an unreadable store = %v, %v; want false and an error", inUse, err)
	}
	if errors.Is(err, ErrNotFound) {
		t.Fatalf("an unreadable store was reported as not found: %v", err)
	}
}

// TestFenceProjectDelete_RefusalsSpeakTheEngineVocabulary proves the fence's
// two refusals are the engine's neutral ones, which the project service reads
// without importing this package, and stay the SDLC errors they were.
func TestFenceProjectDelete_RefusalsSpeakTheEngineVocabulary(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)

	if _, err := store.FenceProjectDelete(ctx, fenceTenant, "p1"); err != nil {
		t.Fatalf("FenceProjectDelete: %v", err)
	}
	_, err := store.FenceProjectDelete(ctx, fenceTenant, "p1")
	var inProgress *orchestration.ProjectDeleteInProgressError
	if !errors.As(err, &inProgress) {
		t.Fatalf("second FenceProjectDelete = %v, want *orchestration.ProjectDeleteInProgressError", err)
	}
	if inProgress.TenantID != fenceTenant || inProgress.ProjectID != "p1" {
		t.Fatalf("ProjectDeleteInProgressError = %+v", inProgress)
	}
	if !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("second FenceProjectDelete = %v, want an SDLC version conflict too", err)
	}

	token, err := store.FenceProjectDelete(ctx, fenceTenant, "p2")
	if err != nil {
		t.Fatalf("FenceProjectDelete p2: %v", err)
	}
	if err := store.MarkProjectDeleted(ctx, fenceTenant, "p2", token); err != nil {
		t.Fatalf("MarkProjectDeleted: %v", err)
	}
	_, err = store.FenceProjectDelete(ctx, fenceTenant, "p2")
	if !errors.Is(err, orchestration.ErrProjectNotFound) {
		t.Fatalf("FenceProjectDelete over a tombstone = %v, want orchestration.ErrProjectNotFound", err)
	}
	var notFound *NotFoundError
	if !errors.As(err, &notFound) || !errors.Is(err, ErrNotFound) {
		t.Fatalf("FenceProjectDelete over a tombstone = %v, want an SDLC *NotFoundError too", err)
	}
}
