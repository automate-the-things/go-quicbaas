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
	"errors"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-qrdb/pkg/clusterseal"
	"github.com/jeremyhahn/go-qrdb/pkg/seal"
	"github.com/jeremyhahn/go-qrdb/pkg/service"
)

// errQRDBBarrierNotConfigured is the answer every barrier RPC gives while the
// node has no barrier servicer wired. go-qrdb classifies delegate errors
// (errclass), so a raw gRPC status would come out as Internal; the typed
// BarrierManagerNotConfiguredError maps to Unimplemented on every transport.
var errQRDBBarrierNotConfigured error = &service.BarrierManagerNotConfiguredError{}

// qrdbBarrierServicerProxy is the qrdb.v1 barrier servicer registered on the
// node's transports when its seal is disabled, and on the Unix-socket gRPC
// server. It loads the direct servicer published on s.barrierServicer on
// every call: the listeners are registered before the sealed-window
// services or the bootstrap ceremony stack are wired, so a servicer
// captured at registration time would be nil and the barrier surface would
// never come online.
type qrdbBarrierServicerProxy struct {
	s *Server
}

var _ qrdbsdk.BarrierServicer = (*qrdbBarrierServicerProxy)(nil)

func newQRDBBarrierServicerProxy(s *Server) *qrdbBarrierServicerProxy {
	return &qrdbBarrierServicerProxy{s: s}
}

// servicer returns the barrier servicer wired at the time of the call, or
// errQRDBBarrierNotConfigured when there is none.
func (p *qrdbBarrierServicerProxy) servicer() (qrdbsdk.BarrierServicer, error) {
	if p.s == nil {
		return nil, errQRDBBarrierNotConfigured
	}
	if ref := p.s.barrierServicer.Load(); ref != nil && ref.servicer != nil {
		return ref.servicer, nil
	}
	return nil, errQRDBBarrierNotConfigured
}

// barrierServicerRef boxes the published barrier servicer so it can sit in
// an atomic.Pointer.
type barrierServicerRef struct {
	servicer qrdbsdk.BarrierServicer
}

// publishBarrierServicer makes bs the servicer the barrier proxy serves; a
// nil bs clears it. Only a direct servicer is published -- never the
// newQRDBBarrierClientServicer adapter, which drops the verified SO PIN
// and the Shamir counts.
func (s *Server) publishBarrierServicer(bs qrdbsdk.BarrierServicer) {
	if bs == nil {
		s.barrierServicer.Store(nil)
		return
	}
	s.barrierServicer.Store(&barrierServicerRef{servicer: bs})
}

func (p *qrdbBarrierServicerProxy) BarrierInitialize(ctx context.Context, secret []byte) error {
	bs, err := p.servicer()
	if err != nil {
		return err
	}
	// Keep the idempotent-init contract of the client adapter this proxy
	// replaced (qrdbBarrierClientServicer.BarrierInitialize): hardware and
	// cloud KMS strategies auto-initialise the barrier on first boot, so an
	// explicit init afterwards answers ErrAlreadyInitialized, which is success.
	if err := bs.BarrierInitialize(ctx, secret); err != nil {
		if errors.Is(err, qrdbsdk.ErrAlreadyInitialized) {
			return nil
		}
		return err
	}
	return nil
}

func (p *qrdbBarrierServicerProxy) BarrierUnseal(ctx context.Context, secret []byte) error {
	bs, err := p.servicer()
	if err != nil {
		return err
	}
	return bs.BarrierUnseal(ctx, secret)
}

func (p *qrdbBarrierServicerProxy) BarrierSeal(ctx context.Context) error {
	bs, err := p.servicer()
	if err != nil {
		return err
	}
	return bs.BarrierSeal(ctx)
}

func (p *qrdbBarrierServicerProxy) BarrierStatus(ctx context.Context) (*qrdbsdk.BarrierStatusInfo, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierStatus(ctx)
}

func (p *qrdbBarrierServicerProxy) BarrierChangePassphrase(ctx context.Context, current, next []byte) error {
	bs, err := p.servicer()
	if err != nil {
		return err
	}
	return bs.BarrierChangePassphrase(ctx, current, next)
}

func (p *qrdbBarrierServicerProxy) BarrierClusterUnseal(ctx context.Context) (*clusterseal.Report, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierClusterUnseal(ctx)
}

func (p *qrdbBarrierServicerProxy) BarrierInitializePrecondition(ctx context.Context) error {
	bs, err := p.servicer()
	if err != nil {
		return err
	}
	return bs.BarrierInitializePrecondition(ctx)
}

func (p *qrdbBarrierServicerProxy) BarrierInitializeShamir(ctx context.Context, threshold, totalShares int, policy seal.FactorPolicy) (*service.ShamirInitInfo, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierInitializeShamir(ctx, threshold, totalShares, policy)
}

func (p *qrdbBarrierServicerProxy) BarrierGenerateRecoveryKeys(ctx context.Context, threshold int, policy seal.FactorPolicy) (*service.RecoveryKeysInfo, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierGenerateRecoveryKeys(ctx, threshold, policy)
}

func (p *qrdbBarrierServicerProxy) BarrierDeleteRecoveryKeys(ctx context.Context) error {
	bs, err := p.servicer()
	if err != nil {
		return err
	}
	return bs.BarrierDeleteRecoveryKeys(ctx)
}

func (p *qrdbBarrierServicerProxy) BarrierHasRecoveryKeys(ctx context.Context) (bool, error) {
	bs, err := p.servicer()
	if err != nil {
		return false, err
	}
	return bs.BarrierHasRecoveryKeys(ctx)
}

func (p *qrdbBarrierServicerProxy) BarrierOfficerRegister(ctx context.Context, domain seal.QuorumDomain, req *service.BarrierOfficerRegisterRequest) (*service.BarrierOfficerRegisterResult, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierOfficerRegister(ctx, domain, req)
}

func (p *qrdbBarrierServicerProxy) BarrierOfficerList(ctx context.Context, domain seal.QuorumDomain) ([]*service.BarrierOfficerStatus, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierOfficerList(ctx, domain)
}

func (p *qrdbBarrierServicerProxy) BarrierShareClaimBegin(ctx context.Context, domain seal.QuorumDomain, username, callerCertThumbprint string) (*service.BarrierShareClaimChallenge, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierShareClaimBegin(ctx, domain, username, callerCertThumbprint)
}

func (p *qrdbBarrierServicerProxy) BarrierShareClaimComplete(ctx context.Context, domain seal.QuorumDomain, username, nonceHex string, signature []byte, callerCertThumbprint string) (*service.BarrierShareClaimResult, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierShareClaimComplete(ctx, domain, username, nonceHex, signature, callerCertThumbprint)
}

func (p *qrdbBarrierServicerProxy) BarrierQuorumBegin(ctx context.Context, req *service.QuorumBeginRequest) (*service.QuorumChallengeInfo, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierQuorumBegin(ctx, req)
}

func (p *qrdbBarrierServicerProxy) BarrierQuorumSubmit(ctx context.Context, req *service.QuorumSubmitRequest) (*service.QuorumOutcomeInfo, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierQuorumSubmit(ctx, req)
}

func (p *qrdbBarrierServicerProxy) BarrierRekeyStart(ctx context.Context, domain seal.QuorumDomain, threshold int, policy seal.FactorPolicy, soPIN string) (*service.QuorumRoundInfo, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierRekeyStart(ctx, domain, threshold, policy, soPIN)
}

func (p *qrdbBarrierServicerProxy) BarrierOfficerRevoke(ctx context.Context, domain seal.QuorumDomain, username string, threshold int, soPIN string) (*service.QuorumRoundInfo, error) {
	bs, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return bs.BarrierOfficerRevoke(ctx, domain, username, threshold, soPIN)
}
