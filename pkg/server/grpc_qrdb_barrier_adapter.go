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
	"fmt"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/clusterseal"
	"github.com/jeremyhahn/go-qrdb/pkg/seal"
	"github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// =============================================================================
// qrdb gRPC barrier servicer — data-plane client adapter
// =============================================================================
//
// The qrdb.v1.QRDBService gRPC barrier handlers expect a
// qrdbsdk.BarrierServicer. go-qrdb's only concrete implementation
// (qrdbsdk.NewBarrierService) wraps a *seal.StorageBarrier — the live
// barrier object — which quicbaasd does not hold: quicbaasd composes go-qrdb
// as a client, reaching the data-plane barrier through the qrdb SDK
// transport.BarrierClient bound to the platform shard.
//
// This adapter bridges that gap. It implements qrdbsdk.BarrierServicer by
// delegating every operation to a transport.BarrierClient — the EXACT same
// backend that the MCP, QUIC, and REST barrier servers use (they consume the
// quicbaas service.BarrierService facade over the same client). Routing the
// gRPC and Unix transports through this adapter guarantees all five transports
// operate the single platform-shard data-plane barrier, with no split-brain
// state.
//
// The adapter carries no barrier state of its own; it is a pure protocol
// shim. Wire responses (RFC3339 timestamp strings) are converted to the
// service-layer types (time.Time) the qrdb gRPC handlers expect.
// =============================================================================

// qrdbBarrierClientServicer adapts a qrdb SDK transport.BarrierClient to the
// qrdbsdk.BarrierServicer interface consumed by qrdb's gRPC barrier
// handlers. The client reaches the platform-shard data-plane barrier, the same
// instance the other transports operate, so barrier state stays consistent
// across gRPC, Unix, MCP, QUIC, and REST.
type qrdbBarrierClientServicer struct {
	client transport.BarrierClient
}

// Compile-time interface check.
var _ qrdbsdk.BarrierServicer = (*qrdbBarrierClientServicer)(nil)

// newQRDBBarrierClientServicer wraps the supplied qrdb BarrierClient in a
// qrdbsdk.BarrierServicer. The client MUST be non-nil; callers gate
// construction on a live platform-shard client so the qrdb gRPC barrier RPCs
// fall back to codes.Unimplemented only when no client is wired at all.
func newQRDBBarrierClientServicer(client transport.BarrierClient) *qrdbBarrierClientServicer {
	return &qrdbBarrierClientServicer{client: client}
}

// BarrierInitialize initializes the data-plane barrier with a single secret.
// For hardware-backed and cloud KMS strategies the daemon auto-initialises the
// barrier on first boot, so a subsequent explicit init call from the CLI is
// idempotent — ErrAlreadyInitialized is treated as success.
func (s *qrdbBarrierClientServicer) BarrierInitialize(ctx context.Context, secret []byte) error {
	if err := s.client.BarrierInitialize(ctx, &transport.BarrierInitializeRequest{Secret: secret}); err != nil {
		if errors.Is(err, qrdbsdk.ErrAlreadyInitialized) {
			return nil
		}
		return err
	}
	return nil
}

// BarrierUnseal unseals the data-plane barrier with a single secret.
func (s *qrdbBarrierClientServicer) BarrierUnseal(ctx context.Context, secret []byte) error {
	return s.client.BarrierUnseal(ctx, &transport.BarrierUnsealRequest{Secret: secret})
}

// BarrierSeal transitions the data-plane barrier to the sealed state.
func (s *qrdbBarrierClientServicer) BarrierSeal(ctx context.Context) error {
	return s.client.BarrierSeal(ctx)
}

// BarrierStatus returns the current data-plane barrier status, parsing the
// RFC3339 wire timestamp into the time.Time the qrdb gRPC handler re-encodes.
func (s *qrdbBarrierClientServicer) BarrierStatus(ctx context.Context) (*qrdbsdk.BarrierStatusInfo, error) {
	resp, err := s.client.BarrierStatus(ctx)
	if err != nil {
		return nil, err
	}
	info := &qrdbsdk.BarrierStatusInfo{
		Sealed:          resp.Sealed,
		Strategy:        resp.Strategy,
		HardwareBacked:  resp.HardwareBacked,
		ShamirThreshold: resp.ShamirThreshold,
		ShamirTotal:     resp.ShamirTotal,
	}
	if resp.InitializedAt != "" {
		if t, parseErr := time.Parse(time.RFC3339, resp.InitializedAt); parseErr == nil {
			info.InitializedAt = t
		} else if t, parseErr := time.Parse(time.RFC3339Nano, resp.InitializedAt); parseErr == nil {
			info.InitializedAt = t
		}
	}
	return info, nil
}

// BarrierChangePassphrase replaces the data-plane barrier's passphrase.
func (s *qrdbBarrierClientServicer) BarrierChangePassphrase(ctx context.Context, current, next []byte) error {
	return s.client.BarrierChangePassphrase(ctx, &transport.BarrierChangePassphraseRequest{Current: current, Next: next})
}

// BarrierClusterUnseal clears a cluster-wide seal of the data-plane barrier
// and returns its cluster seal state.
func (s *qrdbBarrierClientServicer) BarrierClusterUnseal(ctx context.Context) (*clusterseal.Report, error) {
	resp, err := s.client.BarrierClusterUnseal(ctx)
	if err != nil {
		return nil, err
	}
	return clusterSealToReport(resp), nil
}

// BarrierInitializePrecondition reports whether the data-plane barrier can be
// initialised. The wire offers no separate probe: the initialise verb itself
// checks the precondition on the node, so this adapter answers nil.
func (s *qrdbBarrierClientServicer) BarrierInitializePrecondition(context.Context) error {
	return nil
}

// BarrierInitializeShamir initializes the data-plane barrier under Shamir
// custody. Share material is never returned; the enrolled holders claim their
// envelopes via the qrdb share-claim flow.
func (s *qrdbBarrierClientServicer) BarrierInitializeShamir(ctx context.Context, threshold, totalShares int, policy seal.FactorPolicy) (*qrdbsdk.ShamirInitInfo, error) {
	resp, err := s.client.BarrierInitializeShamir(ctx, &transport.BarrierInitializeShamirRequest{
		Threshold:   threshold,
		TotalShares: totalShares,
		Policy:      string(policy),
	})
	if err != nil {
		return nil, err
	}
	return &qrdbsdk.ShamirInitInfo{
		Threshold:   resp.Threshold,
		TotalShares: resp.TotalShares,
		ShareCount:  resp.ShareCount,
	}, nil
}

// BarrierGenerateRecoveryKeys generates the recovery key set on the
// data-plane node.
func (s *qrdbBarrierClientServicer) BarrierGenerateRecoveryKeys(ctx context.Context, threshold int, policy seal.FactorPolicy) (*qrdbsdk.RecoveryKeysInfo, error) {
	resp, err := s.client.BarrierGenerateRecoveryKeys(ctx, &transport.BarrierGenerateRecoveryKeysRequest{
		Threshold: threshold,
		Policy:    string(policy),
	})
	if err != nil {
		return nil, err
	}
	return &qrdbsdk.RecoveryKeysInfo{
		Threshold:  resp.Threshold,
		Total:      resp.Total,
		ShareCount: resp.ShareCount,
	}, nil
}

// BarrierDeleteRecoveryKeys removes the recovery key metadata.
func (s *qrdbBarrierClientServicer) BarrierDeleteRecoveryKeys(ctx context.Context) error {
	return s.client.BarrierDeleteRecoveryKeys(ctx)
}

// BarrierHasRecoveryKeys reports whether recovery key metadata exists.
func (s *qrdbBarrierClientServicer) BarrierHasRecoveryKeys(ctx context.Context) (bool, error) {
	resp, err := s.client.BarrierHasRecoveryKeys(ctx)
	if err != nil {
		return false, err
	}
	return resp.HasKeys, nil
}

// errUnknownQuorumDomain refuses a quorum domain the wire does not route.
func errUnknownQuorumDomain(domain seal.QuorumDomain) error {
	return fmt.Errorf("barrier: unknown quorum domain %q", domain)
}

// BarrierOfficerRegister enrols a holder in the named quorum domain on the
// data-plane node. The signed certificate in the result must be delivered to
// the holder out of band.
func (s *qrdbBarrierClientServicer) BarrierOfficerRegister(ctx context.Context, domain seal.QuorumDomain, req *qrdbsdk.BarrierOfficerRegisterRequest) (*qrdbsdk.BarrierOfficerRegisterResult, error) {
	wire := &transport.OfficerRegisterRequest{
		Username:      req.Username,
		Role:          string(req.Role),
		CSRPEM:        string(req.CSRPEM),
		EncryptionKEM: req.EncryptionKEM,
		EncryptionKey: req.EncryptionKey,
		Designated:    req.Designated,
	}
	for _, f := range req.Factors {
		wire.Factors = append(wire.Factors, transport.HolderFactorEnrolment{Name: f.Name, Params: f.Params})
	}
	var (
		resp *transport.OfficerRegisterResponse
		err  error
	)
	switch domain {
	case seal.DomainUnseal:
		resp, err = s.client.OfficerRegister(ctx, wire)
	case seal.DomainRecovery:
		resp, err = s.client.RecoveryOfficerRegister(ctx, wire)
	default:
		return nil, errUnknownQuorumDomain(domain)
	}
	if err != nil {
		return nil, err
	}
	return &qrdbsdk.BarrierOfficerRegisterResult{
		CertPEM:       []byte(resp.CertPEM),
		Role:          seal.HolderRole(resp.Role),
		Designated:    resp.Designated,
		EncryptionKEM: resp.EncryptionKEM,
		Factors:       resp.Factors,
	}, nil
}

// BarrierOfficerList returns the holders enrolled in the unseal domain of the
// data-plane barrier. Only non-secret metadata is carried; the wire lists the
// unseal domain only.
func (s *qrdbBarrierClientServicer) BarrierOfficerList(ctx context.Context, domain seal.QuorumDomain) ([]*qrdbsdk.BarrierOfficerStatus, error) {
	if domain != seal.DomainUnseal {
		return nil, errUnknownQuorumDomain(domain)
	}
	officers, err := s.client.OfficerList(ctx)
	if err != nil {
		return nil, err
	}
	return officerStatusesToService(officers), nil
}

// BarrierShareClaimBegin issues a challenge nonce to the named holder on the
// data-plane node. The callerCertThumbprint argument is not forwarded on the
// wire: the qrdb node re-derives the caller identity from the data-plane
// connection's client certificate and fails the claim closed on any mismatch
// (defense in depth: quicbaas never vouches for a holder's identity).
func (s *qrdbBarrierClientServicer) BarrierShareClaimBegin(ctx context.Context, domain seal.QuorumDomain, username, _ string) (*qrdbsdk.BarrierShareClaimChallenge, error) {
	req := &transport.ShareClaimBeginRequest{Username: username}
	var (
		resp *transport.ShareClaimBeginResponse
		err  error
	)
	switch domain {
	case seal.DomainUnseal:
		resp, err = s.client.ShareClaimBegin(ctx, req)
	case seal.DomainRecovery:
		resp, err = s.client.RecoveryShareClaimBegin(ctx, req)
	default:
		return nil, errUnknownQuorumDomain(domain)
	}
	if err != nil {
		return nil, err
	}
	return &qrdbsdk.BarrierShareClaimChallenge{
		NonceHex:  resp.NonceHex,
		ExpiresAt: resp.ExpiresAt,
	}, nil
}

// BarrierShareClaimComplete verifies the holder's nonce signature on the
// data-plane node and returns the sealed envelope exactly once. As with
// BarrierShareClaimBegin, the caller thumbprint is re-derived remotely from
// the data-plane connection's client certificate, never trusted from here.
func (s *qrdbBarrierClientServicer) BarrierShareClaimComplete(ctx context.Context, domain seal.QuorumDomain, username, nonceHex string, signature []byte, _ string) (*qrdbsdk.BarrierShareClaimResult, error) {
	req := &transport.ShareClaimCompleteRequest{
		Username:  username,
		NonceHex:  nonceHex,
		Signature: signature,
	}
	var (
		resp *transport.ShareClaimCompleteResponse
		err  error
	)
	switch domain {
	case seal.DomainUnseal:
		resp, err = s.client.ShareClaimComplete(ctx, req)
	case seal.DomainRecovery:
		resp, err = s.client.RecoveryShareClaimComplete(ctx, req)
	default:
		return nil, errUnknownQuorumDomain(domain)
	}
	if err != nil {
		return nil, err
	}
	return &qrdbsdk.BarrierShareClaimResult{
		ShareIndex: resp.ShareIndex,
		Envelope:   resp.Envelope,
	}, nil
}

// BarrierQuorumBegin opens a quorum challenge on the data-plane node.
func (s *qrdbBarrierClientServicer) BarrierQuorumBegin(ctx context.Context, req *service.QuorumBeginRequest) (*service.QuorumChallengeInfo, error) {
	resp, err := s.client.BarrierQuorumBegin(ctx, &transport.QuorumBeginRequest{
		Domain:   string(req.Domain),
		Op:       string(req.Op),
		Username: req.Username,
		Factor:   req.Factor,
	})
	if err != nil {
		return nil, err
	}
	return &service.QuorumChallengeInfo{
		ChallengeID: resp.ChallengeID,
		Domain:      seal.QuorumDomain(resp.Domain),
		Op:          seal.QuorumOp(resp.Op),
		Holder:      resp.Username,
		Factor:      resp.Factor,
		Nonce:       resp.Nonce,
		MethodData:  resp.MethodData,
		ExpiresAt:   resp.ExpiresAt,
	}, nil
}

// BarrierQuorumSubmit submits one holder's answer to an open quorum challenge
// on the data-plane node. The peer certificate thumbprint is re-derived
// remotely from the data-plane connection, never forwarded from here.
func (s *qrdbBarrierClientServicer) BarrierQuorumSubmit(ctx context.Context, req *service.QuorumSubmitRequest) (*service.QuorumOutcomeInfo, error) {
	resp, err := s.client.BarrierQuorumSubmit(ctx, &transport.QuorumSubmitRequest{
		Domain:           string(req.Domain),
		Op:               string(req.Op),
		Username:         req.Username,
		ChallengeID:      req.ChallengeID,
		Factor:           req.Factor,
		Response:         req.Response,
		ResponseMetadata: req.ResponseMetadata,
		Share:            req.Share,
	})
	if err != nil {
		return nil, err
	}
	out := &service.QuorumOutcomeInfo{
		Domain:    seal.QuorumDomain(resp.Domain),
		Op:        seal.QuorumOp(resp.Op),
		Required:  resp.Required,
		Submitted: resp.Submitted,
		Complete:  resp.Complete,
	}
	if resp.RootToken != "" {
		out.RootToken = &qrdbsdk.RootTokenInfo{Token: resp.RootToken, CreatedAt: resp.RootTokenCreatedAt}
	}
	if resp.Threshold != 0 || resp.TotalShares != 0 || resp.ShareCount != 0 {
		out.Rekey = &qrdbsdk.ShamirInitInfo{
			Threshold:   resp.Threshold,
			TotalShares: resp.TotalShares,
			ShareCount:  resp.ShareCount,
		}
	}
	return out, nil
}

// BarrierRekeyStart opens a rekey round on the data-plane node.
func (s *qrdbBarrierClientServicer) BarrierRekeyStart(ctx context.Context, domain seal.QuorumDomain, threshold int, policy seal.FactorPolicy, soPIN string) (*service.QuorumRoundInfo, error) {
	req := &transport.RekeyStartRequest{
		Domain:    string(domain),
		Threshold: threshold,
		Policy:    string(policy),
		SOPin:     transport.Secret(soPIN),
	}
	resp, err := s.client.BarrierRekeyStart(ctx, req)
	if err != nil {
		return nil, err
	}
	return quorumRoundToService(resp), nil
}

// BarrierOfficerRevoke opens a round that revokes a holder on the data-plane
// node.
func (s *qrdbBarrierClientServicer) BarrierOfficerRevoke(ctx context.Context, domain seal.QuorumDomain, username string, threshold int, soPIN string) (*service.QuorumRoundInfo, error) {
	req := &transport.OfficerRevokeRequest{
		Domain:    string(domain),
		Username:  username,
		Threshold: threshold,
		SOPin:     transport.Secret(soPIN),
	}
	resp, err := s.client.BarrierOfficerRevoke(ctx, req)
	if err != nil {
		return nil, err
	}
	return quorumRoundToService(resp), nil
}

// quorumRoundToService converts a wire quorum round to the service type.
func quorumRoundToService(r *transport.QuorumRound) *service.QuorumRoundInfo {
	if r == nil {
		return nil
	}
	return &service.QuorumRoundInfo{
		Domain:       seal.QuorumDomain(r.Domain),
		Op:           seal.QuorumOp(r.Op),
		Required:     r.Required,
		Submitted:    r.Submitted,
		ExpiresAt:    r.ExpiresAt,
		NewThreshold: r.NewThreshold,
		Policy:       seal.FactorPolicy(r.Policy),
		Remove:       r.Remove,
	}
}

// clusterSealToReport converts the wire cluster seal state to the report the
// service layer carries, parsing its RFC3339 timestamp.
func clusterSealToReport(c *transport.ClusterSeal) *clusterseal.Report {
	if c == nil {
		return nil
	}
	r := &clusterseal.Report{
		Active:          c.Active,
		Sealed:          c.Sealed,
		Epoch:           c.Epoch,
		Principal:       c.Principal,
		PrincipalTenant: c.PrincipalTenant,
		Node:            c.Node,
		Local:           clusterseal.Local(c.Local),
	}
	if c.At != "" {
		if t, err := time.Parse(time.RFC3339Nano, c.At); err == nil {
			r.At = t
		}
	}
	return r
}

// officerStatusesToService converts wire OfficerStatus entries to the
// service-layer BarrierOfficerStatus the qrdb gRPC handlers expect.
func officerStatusesToService(in []*transport.OfficerStatus) []*qrdbsdk.BarrierOfficerStatus {
	out := make([]*qrdbsdk.BarrierOfficerStatus, 0, len(in))
	for _, o := range in {
		if o == nil {
			continue
		}
		out = append(out, &qrdbsdk.BarrierOfficerStatus{
			Username:       o.Username,
			Role:           seal.HolderRole(o.Role),
			CertThumbprint: o.CertThumbprint,
			ShareIndex:     o.ShareIndex,
			Designated:     o.Designated,
			Factors:        o.Factors,
			EncryptionKEM:  o.EncryptionKEM,
			EnrolledAt:     o.EnrolledAt,
			ClaimedAt:      o.ClaimedAt,
			SharePending:   o.SharePending,
		})
	}
	return out
}
