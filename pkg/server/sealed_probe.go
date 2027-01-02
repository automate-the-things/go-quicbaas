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
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsdkserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"
)

// serverSealedProbe is the single sealed-window probe that drives the
// sealed-window gates on the REST routes, the gRPC methods (served on TCP and
// on the Unix socket), the MCP tools and the tenant DEK servicer, and, on
// seal-disabled boots, on the embedded qrdb node's native listeners. Every
// probe reads the state of the one server, so the gates can never disagree
// about the sealed state.
//
// Seal-enabled boots (embedded qrdb node owns the barrier): the probe is
// the node's IsSealed — true from construction until Unseal completes the
// boot, and true again if the barrier is sealed post-boot.
//
// Seal-disabled boots (cfg.Seal.Enabled=false): the node carries no barrier,
// so the probe follows the persistent data-plane barrier built by
// buildDataPlaneBarrierService (the same strategy-aware barrier that backs
// the `barrier` CLI verbs). An INITIALIZED barrier that is sealed gates the
// surface; an uninitialized barrier (fresh data dir, nothing protected yet)
// reports unsealed so the bootstrap-window behaviour is unchanged.
type serverSealedProbe struct {
	server *Server
}

// IsSealed implements qrdbsdkserver.SealedWindowProbe (and, structurally, the
// probe contracts in pkg/api/{mcp,sealedwindow}).
func (p *serverSealedProbe) IsSealed() bool {
	s := p.server

	// Node-owned barrier (seal-enabled boots). IsSealed is false when the
	// node has no barrier (seal disabled), so this never gates the
	// seal-disabled path.
	if node := s.getQRDBNode(); node != nil && node.IsSealed() {
		return true
	}

	// Data-plane barrier (seal-disabled boots with a persistent DataDir).
	// Only an initialized barrier can meaningfully be sealed: a fresh,
	// never-initialized barrier reports state "sealed" internally but
	// protects nothing, and gating it would lock every first boot out of
	// the full surface.
	//
	// Until startService publishes that barrier the probe fails closed (see
	// dataPlaneBarrierPending).
	if s.dataPlaneBarrierPending.Load() {
		return true
	}
	if barrier := s.dataPlaneBarrier.Load(); barrier != nil {
		// Initialized reads the persisted metadata, so a restarted barrier
		// answers correctly; a read error means the state is unknown and
		// the probe fails closed.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		initialized, err := barrier.Initialized(ctx)
		if err != nil {
			return true
		}
		if initialized {
			if st := barrier.Status(); st == nil || st.Sealed {
				return true
			}
		}
	}

	return false
}

// Compile-time check that the probe satisfies the SDK contract used by the
// REST middleware and the gRPC interceptors.
var _ qrdbsdkserver.SealedWindowProbe = (*serverSealedProbe)(nil)

// SealedWindowProbe returns the server's canonical sealed-window probe. Each
// call returns a new probe over the same server state; it is cheap (atomic
// loads and a barrier metadata read bounded at two seconds) and safe to call at any lifecycle phase.
func (s *Server) SealedWindowProbe() qrdbsdkserver.SealedWindowProbe {
	return &serverSealedProbe{server: s}
}

// publishDataPlaneBarrier stores the persistent data-plane barrier and only
// then clears dataPlaneBarrierPending, so the probe never observes the window
// between the two as "no barrier, unsealed".
func (s *Server) publishDataPlaneBarrier(barrier *qrdbsdk.StorageBarrier) {
	s.dataPlaneBarrier.Store(barrier)
	s.dataPlaneBarrierPending.Store(false)
}
