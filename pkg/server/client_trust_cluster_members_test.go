//go:build !integration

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

package server

import (
	"context"
	"encoding/pem"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// A cluster's TLS handshake trusts the platform CAs its current members
// published. The application authenticators take the same set, read at each
// verification: a client issued by another member, including one that joined
// after the authenticator was built, is accepted.
func TestApplicationClientTrustPool_TrustsTheCurrentClusterMemberCAs(t *testing.T) {
	local := newTestAnchorCA(t, "local platform CA")
	member := newTestAnchorCA(t, "member platform CA")
	s, fake := nodeLinkTrustTestServer(t, config.ServerModeCluster)
	fake.bundlePEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: local.cert.Raw})

	// Building the pool starts a background refresh when none ran within the
	// refresh interval. The cache counts as checked for the whole test, however
	// slowly it runs, so the only refresh is the one this test runs.
	s.clusterClientCAs.mu.Lock()
	s.clusterClientCAs.checked = time.Now().Add(time.Hour)
	s.clusterClientCAs.mu.Unlock()

	pool := s.applicationClientTrustPool()
	require.NotNil(t, pool)
	ctx := context.Background()
	storage := iam.NewMemoryStorage()
	auth := iam.NewPKIClientAuthFromSource(pool, s.applicationClientTrustPool, storage)

	leaf := member.issueClient(t, "fleet-agent").Leaf
	app := &iam.Application{
		ClientID:                "app_member",
		TenantID:                "tenant1",
		GrantTypes:              []string{iam.GrantTypeClientCredentials},
		TokenEndpointAuthMethod: iam.AuthMethodTLSClientAuth,
		MTLSSubjectDN:           leaf.Subject.String(),
	}
	require.NoError(t, storage.CreateApp(ctx, app))
	_, err := auth.AuthenticateClient(ctx, leaf, app.ClientID)
	var verifyErr *iam.MTLSCertVerificationError
	require.ErrorAs(t, err, &verifyErr, "no member has published that CA yet")

	// The member publishes its platform CA; the refresh admits it.
	const memberID = 2
	src, ok := s.clusterClientCAs.source.(*fakeClusterClientCASource)
	require.True(t, ok)
	src.set(func(f *fakeClusterClientCASource) {
		f.entries[clusterClientCAKey(memberID)] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: member.cert.Raw})
		f.ids[memberID] = true
	})
	require.NoError(t, s.refreshClusterClientCAs(ctx))

	got, err := auth.AuthenticateClient(ctx, leaf, app.ClientID)
	require.NoError(t, err, "a client the handshake accepts from a member CA is accepted")
	require.Equal(t, app.ClientID, got.ClientID)
}
