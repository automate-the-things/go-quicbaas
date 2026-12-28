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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// nodeBarrier returns the barrier that encrypts the embedded qrdb node's store,
// or nil when there is no node. A node that runs without a seal has a barrier
// whose strategy is none, which encrypts nothing. The ceremony services are not a
// substitute: with the seal disabled they carry a barrier of their own that
// encrypts none of the node's data.
func (s *Server) nodeBarrier() barrierStatusReader {
	svcs := s.qrdbNodeServices()
	if svcs == nil || svcs.Barrier == nil {
		return nil
	}
	return svcs.Barrier
}

// secretsAtRestEncrypted reports whether barrier, the running node's own,
// encrypts stored secrets: it exists and its active strategy is not none. The
// configuration is not asked, because it can disagree with the node.
func secretsAtRestEncrypted(ctx context.Context, barrier barrierStatusReader) (bool, error) {
	if barrier == nil {
		return false, nil
	}
	status, err := barrier.BarrierStatus(ctx)
	if err != nil {
		return false, err
	}
	if status == nil {
		return false, nil
	}
	return status.Strategy != "" && status.Strategy != string(qrdbsdk.StrategyNone), nil
}
