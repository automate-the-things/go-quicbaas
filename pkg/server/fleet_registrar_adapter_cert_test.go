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

package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

func issueAdapterTestFleetNodeCert(t *testing.T, tenantID, cn string) *service.IssuedFleetNodeCertificate {
	t.Helper()
	issuer, err := service.NewXKMSFleetNodeCertIssuer(xkmsca.New(t, "fleet registrar adapter CA "+t.Name()))
	require.NoError(t, err)
	issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &service.FleetNodeCertificateRequest{
		TenantID: tenantID,
		Hostname: cn,
		Subject:  service.FleetNodeCertificateSubject{CommonName: cn},
	})
	require.NoError(t, err)
	t.Cleanup(issued.PrivateKey.Destroy)
	return issued
}

func TestFleetRegistrarAdapter_RecordsAndFindsAFleetNodeCert(t *testing.T) {
	a := newFleetRegistrarAdapter(orchestration.NewInMemoryFleetRegistry())
	ctx := context.Background()
	cert := issueAdapterTestFleetNodeCert(t, "acme", "agent01").ParsedCert

	found, err := a.FleetNodeCertRecorded(ctx, "acme", cert)
	require.NoError(t, err)
	assert.False(t, found, "nothing is recorded before the CA signs")

	require.NoError(t, a.RecordFleetNodeCert(ctx, "acme", cert))
	found, err = a.FleetNodeCertRecorded(ctx, "acme", cert)
	require.NoError(t, err)
	assert.True(t, found)

	found, err = a.FleetNodeCertRecorded(ctx, "other", cert)
	require.NoError(t, err)
	assert.False(t, found, "a certificate recorded in one tenant is not found from another")

	other := issueAdapterTestFleetNodeCert(t, "acme", "agent02").ParsedCert
	found, err = a.FleetNodeCertRecorded(ctx, "acme", other)
	require.NoError(t, err)
	assert.False(t, found, "another key's certificate is not recorded")
}

func TestFleetRegistrarAdapter_FleetNodeCertFailsClosed(t *testing.T) {
	ctx := context.Background()
	cert := issueAdapterTestFleetNodeCert(t, "acme", "agent01").ParsedCert

	none := newFleetRegistrarAdapter(nil)
	assert.ErrorIs(t, none.RecordFleetNodeCert(ctx, "acme", cert), errNoFleetNodeCertRegistry)
	_, err := none.FleetNodeCertRecorded(ctx, "acme", cert)
	assert.ErrorIs(t, err, errNoFleetNodeCertRegistry)

	a := newFleetRegistrarAdapter(orchestration.NewInMemoryFleetRegistry())
	assert.ErrorIs(t, a.RecordFleetNodeCert(ctx, "acme", nil), errNilFleetNodeCert)
	_, err = a.FleetNodeCertRecorded(ctx, "acme", nil)
	assert.ErrorIs(t, err, errNilFleetNodeCert)
}
