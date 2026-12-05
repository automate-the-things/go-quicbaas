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
	"github.com/jeremyhahn/go-qrdb/pkg/server/lifecycle"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
)

// qrdbNodeServices returns the embedded qrdb node's service graph, or nil
// when the node is absent.
func (s *Server) qrdbNodeServices() *lifecycle.Node {
	node := s.getQRDBNode()
	if node == nil {
		return nil
	}
	return node.Services()
}

// GetQRDBRebalanceServicer returns the embedded qrdb node's rebalance
// service, which serves QRDBRebalance() on the SDK's embedded transport, or
// nil when the node is absent or sealed.
func (s *Server) GetQRDBRebalanceServicer() qrdbservice.RebalanceServicer {
	if svcs := s.qrdbNodeServices(); svcs != nil {
		return svcs.Rebalance
	}
	return nil
}

// GetQRDBLeaseServicer returns the embedded qrdb node's lease service, one of
// the three QRDBMembership() needs on the SDK's embedded transport, or nil
// when the node is absent or sealed.
func (s *Server) GetQRDBLeaseServicer() qrdbservice.LeaseServicer {
	if svcs := s.qrdbNodeServices(); svcs != nil {
		return svcs.Lease
	}
	return nil
}

// GetQRDBWatchServicer returns the embedded qrdb node's watch service (see
// GetQRDBLeaseServicer), or nil when the node is absent or sealed.
func (s *Server) GetQRDBWatchServicer() qrdbservice.WatchServicer {
	if svcs := s.qrdbNodeServices(); svcs != nil {
		return svcs.Watch
	}
	return nil
}

// GetQRDBMVCCServicer returns the embedded qrdb node's MVCC key-value service
// (see GetQRDBLeaseServicer), or nil when the node is absent or sealed.
func (s *Server) GetQRDBMVCCServicer() qrdbservice.MVCCKVServicer {
	if svcs := s.qrdbNodeServices(); svcs != nil {
		return svcs.MVCC
	}
	return nil
}
