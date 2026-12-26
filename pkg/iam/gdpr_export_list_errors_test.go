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

package iam

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errInjectedConsentList is the storage failure injected into an export's
// consent listing.
var errInjectedConsentList = errors.New("injected consent list failure")

// failingConsentListStorage cannot list a user's consents.
type failingConsentListStorage struct {
	ConsentStorage
}

func (s *failingConsentListStorage) GetUserConsents(context.Context, string, uint64) ([]*Consent, error) {
	return nil, errInjectedConsentList
}

// exportListingFailure makes one of the listings an export reads fail.
type exportListingFailure struct {
	name   string
	inject func(manager *GDPRManager)
	cause  error
}

func exportListingFailures() []exportListingFailure {
	return []exportListingFailure{
		{
			name: "sessions",
			inject: func(manager *GDPRManager) {
				manager.deps.SessionStorage = &failingSessionListStorage{SessionStorage: manager.deps.SessionStorage}
			},
			cause: errInjectedSessionList,
		},
		{
			name: "consents",
			inject: func(manager *GDPRManager) {
				manager.deps.ConsentStorage = &failingConsentListStorage{ConsentStorage: manager.deps.ConsentStorage}
			},
			cause: errInjectedConsentList,
		},
	}
}

// newStoredExportRequest stores a pending export request for a new user,
// without the background worker RequestExport starts.
func newStoredExportRequest(t *testing.T, manager *GDPRManager, excludeCategories ...string) *DataExportRequest {
	t.Helper()

	const (
		tenantID = "tenant-export-listing"
		userID   = uint64(61)
	)
	createTestUser(t, manager.deps.UserStorage, tenantID, userID)
	request, err := manager.deps.DataExportStorage.CreateExportRequest(context.Background(), CreateDataExportOptions{
		UserID: userID, TenantID: tenantID, RequestedBy: userID, Format: DataExportFormatJSON,
		ExcludeCategories: excludeCategories,
	})
	require.NoError(t, err)
	return request
}

// TestGenerateExport_ListingFailureFailsExport: an export whose sessions or
// consents cannot be listed ends failed with the cause, not completed with
// that data missing.
func TestGenerateExport_ListingFailureFailsExport(t *testing.T) {
	t.Parallel()
	for _, tc := range exportListingFailures() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			manager, _ := createTestGDPRManager(t)
			ctx := context.Background()
			request := newStoredExportRequest(t, manager)
			tc.inject(manager)

			export, err := manager.GenerateExport(ctx, request.ID)
			require.ErrorIs(t, err, tc.cause)
			assert.Nil(t, export)

			stored, err := manager.deps.DataExportStorage.GetExportRequest(ctx, request.ID)
			require.NoError(t, err)
			assert.Equal(t, DataExportStatusFailed, stored.Status)
			assert.Contains(t, stored.ErrorMessage, tc.cause.Error())
			assert.Empty(t, stored.DownloadURL)
		})
	}
}

// TestGenerateExport_CompletedExportListingFailure: reading a completed export
// again while a listing fails returns the error and no partial data, and
// leaves the export completed.
func TestGenerateExport_CompletedExportListingFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range exportListingFailures() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			manager, _ := createTestGDPRManager(t)
			ctx := context.Background()
			request := newStoredExportRequest(t, manager)

			export, err := manager.GenerateExport(ctx, request.ID)
			require.NoError(t, err)
			require.NotNil(t, export)

			tc.inject(manager)
			export, err = manager.GenerateExport(ctx, request.ID)
			require.ErrorIs(t, err, tc.cause)
			assert.Nil(t, export)

			stored, err := manager.deps.DataExportStorage.GetExportRequest(ctx, request.ID)
			require.NoError(t, err)
			assert.Equal(t, DataExportStatusCompleted, stored.Status)
		})
	}
}

// TestGenerateExport_ExcludedCategoryNotListed: a category the request
// excludes is not listed, so its listing failure does not fail the export.
func TestGenerateExport_ExcludedCategoryNotListed(t *testing.T) {
	t.Parallel()
	manager, _ := createTestGDPRManager(t)
	ctx := context.Background()
	request := newStoredExportRequest(t, manager, "sessions")
	manager.deps.SessionStorage = &failingSessionListStorage{SessionStorage: manager.deps.SessionStorage}

	export, err := manager.GenerateExport(ctx, request.ID)
	require.NoError(t, err)
	require.NotNil(t, export)
	assert.Nil(t, export.Sessions)

	stored, err := manager.deps.DataExportStorage.GetExportRequest(ctx, request.ID)
	require.NoError(t, err)
	assert.Equal(t, DataExportStatusCompleted, stored.Status)
}
