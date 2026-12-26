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

package orchestration

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fleetNodeCertTestRegistry(t *testing.T) FleetNodeCertRegistry {
	t.Helper()
	reg, ok := NewInMemoryFleetRegistry().(FleetNodeCertRegistry)
	require.True(t, ok, "the fleet registry records fleet node certificates")
	return reg
}

func TestFleetNodeCert_RecordThenLookup(t *testing.T) {
	t.Parallel()
	reg := fleetNodeCertTestRegistry(t)
	ctx := context.Background()
	rec := &FleetNodeCertRecord{TenantID: "acme", Thumbprint: "thumb-1", CommonName: "agent01", NotAfter: 2, IssuedAt: 1}

	require.NoError(t, reg.RecordFleetNodeCert(ctx, rec))
	got, found, err := reg.LookupFleetNodeCert(ctx, "acme", "thumb-1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, rec, got)

	require.NoError(t, reg.RecordFleetNodeCert(ctx, rec), "recording the same record again is a no-op")
}

func TestFleetNodeCert_LookupIsTenantScoped(t *testing.T) {
	t.Parallel()
	reg := fleetNodeCertTestRegistry(t)
	ctx := context.Background()
	require.NoError(t, reg.RecordFleetNodeCert(ctx, &FleetNodeCertRecord{TenantID: "acme", Thumbprint: "thumb-1"}))

	_, found, err := reg.LookupFleetNodeCert(ctx, "other", "thumb-1")
	require.NoError(t, err)
	assert.False(t, found, "a record in one tenant is not found from another")

	_, found, err = reg.LookupFleetNodeCert(ctx, "acme", "thumb-2")
	require.NoError(t, err)
	assert.False(t, found)
}

func TestFleetNodeCert_RefusesAConflictingRecord(t *testing.T) {
	t.Parallel()
	reg := fleetNodeCertTestRegistry(t)
	ctx := context.Background()
	require.NoError(t, reg.RecordFleetNodeCert(ctx, &FleetNodeCertRecord{TenantID: "acme", Thumbprint: "thumb-1", CommonName: "agent01"}))

	err := reg.RecordFleetNodeCert(ctx, &FleetNodeCertRecord{TenantID: "acme", Thumbprint: "thumb-1", CommonName: "agent02"})
	assert.ErrorIs(t, err, ErrFleetRegistryInvalidInput)
	got, _, err := reg.LookupFleetNodeCert(ctx, "acme", "thumb-1")
	require.NoError(t, err)
	assert.Equal(t, "agent01", got.CommonName, "the first record stays")
}

func TestFleetNodeCert_RefusesInvalidInput(t *testing.T) {
	t.Parallel()
	reg := fleetNodeCertTestRegistry(t)
	ctx := context.Background()

	assert.ErrorIs(t, reg.RecordFleetNodeCert(ctx, nil), ErrFleetRegistryInvalidInput)
	assert.ErrorIs(t, reg.RecordFleetNodeCert(ctx, &FleetNodeCertRecord{TenantID: "a/b", Thumbprint: "t"}), ErrFleetRegistryInvalidInput)
	_, _, err := reg.LookupFleetNodeCert(ctx, "acme", "")
	assert.ErrorIs(t, err, ErrFleetRegistryInvalidInput)
}

func TestFleetNodeCert_NilStoreFailsClosed(t *testing.T) {
	t.Parallel()
	reg, ok := NewFleetRegistry(nil).(FleetNodeCertRegistry)
	require.True(t, ok)
	ctx := context.Background()

	assert.ErrorIs(t, reg.RecordFleetNodeCert(ctx, &FleetNodeCertRecord{TenantID: "acme", Thumbprint: "t"}), ErrFleetRegistryRequired)
	_, _, err := reg.LookupFleetNodeCert(ctx, "acme", "t")
	assert.ErrorIs(t, err, ErrFleetRegistryRequired)
}
