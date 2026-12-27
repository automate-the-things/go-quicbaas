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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestQRDBClusterServicers_NilWithoutNode proves the rebalance, lease, watch
// and MVCC getters return nil, not a panic, before the qrdb node exists.
func TestQRDBClusterServicers_NilWithoutNode(t *testing.T) {
	srv := &Server{}
	assert.Nil(t, srv.GetQRDBRebalanceServicer())
	assert.Nil(t, srv.GetQRDBLeaseServicer())
	assert.Nil(t, srv.GetQRDBWatchServicer())
	assert.Nil(t, srv.GetQRDBMVCCServicer())
}

// TestQRDBClusterServicers_ServeNodeServices proves the getters return the
// embedded qrdb node's own rebalance, lease, watch and MVCC services, the
// ones the SDK's embedded transport serves QRDBRebalance and QRDBMembership
// from.
func TestQRDBClusterServicers_ServeNodeServices(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })

	svcs := srv.qrdbNodeServices()
	require.NotNil(t, svcs, "the embedded node must expose its services")

	require.NotNil(t, srv.GetQRDBRebalanceServicer(), "rebalance")
	require.NotNil(t, srv.GetQRDBLeaseServicer(), "lease")
	require.NotNil(t, srv.GetQRDBWatchServicer(), "watch")
	require.NotNil(t, srv.GetQRDBMVCCServicer(), "MVCC")
	assert.Equal(t, svcs.Rebalance, srv.GetQRDBRebalanceServicer())
	assert.Equal(t, svcs.Lease, srv.GetQRDBLeaseServicer())
	assert.Equal(t, svcs.Watch, srv.GetQRDBWatchServicer())
	assert.Equal(t, svcs.MVCC, srv.GetQRDBMVCCServicer())
}
