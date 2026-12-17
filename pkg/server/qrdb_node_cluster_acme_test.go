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

//go:build raft

package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clusterenroll "github.com/jeremyhahn/go-qrdb/sdk/go/clusterenroll"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"

	clustercasdk "github.com/jeremyhahn/go-xkms/sdk/go/clusterca"
)

// TestClusterACME_BadEnrollmentMaterialStopsAdvertiser: when the material
// Provision returned is refused, the Noise advertiser Provision started is
// stopped rather than left running with no owner.
func TestClusterACME_BadEnrollmentMaterialStopsAdvertiser(t *testing.T) {
	var stopped []*clusterenroll.Advertiser
	orig := stopClusterAdvertiser
	stopClusterAdvertiser = func(adv *clusterenroll.Advertiser) { stopped = append(stopped, adv) }
	t.Cleanup(func() { stopClusterAdvertiser = orig })
	srv := withTempServer(t)
	ctx := context.Background()

	adv := &clusterenroll.Advertiser{}
	mtls, got, err := srv.acceptClusterACMEResult(ctx, &clustercasdk.Result{
		MTLS:       &qrdbnode.RaftMTLSConfig{},
		Advertiser: adv,
	})
	require.ErrorIs(t, err, errClusterEnrollmentNoAnchor)
	assert.Nil(t, mtls)
	assert.Nil(t, got, "the caller owns no advertiser on an error")
	assert.Equal(t, []*clusterenroll.Advertiser{adv}, stopped, "the advertiser is stopped")
	assert.Nil(t, srv.clusterEnrollment)

	stopped = nil
	_, _, err = srv.acceptClusterACMEResult(ctx, &clustercasdk.Result{MTLS: &qrdbnode.RaftMTLSConfig{}})
	require.ErrorIs(t, err, errClusterEnrollmentNoAnchor)
	assert.Empty(t, stopped, "a node with no advertiser has nothing to stop")
}
