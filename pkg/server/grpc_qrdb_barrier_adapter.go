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
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/clusterseal"
	"github.com/jeremyhahn/go-qrdb/pkg/seal"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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
		Initialized:     resp.Initialized,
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

// errQRDBBarrierAdapterUnsupported is returned, fail closed, for a
// BarrierServicer operation the data-plane transport.BarrierClient has no
// verb for (an initialize precondition probe, a recovery-domain officer list,
// or an unknown quorum domain). The qrdb gRPC handlers surface it as
// codes.Unimplemented.
var errQRDBBarrierAdapterUnsupported = status.Error(codes.Unimplemented, "operation is not supported by the data-plane barrier client")

// BarrierChangePassphrase re-wraps the data-plane barrier's root key under
// next once current opens it. Both secrets are borrowed for the call.
func (s *qrdbBarrierClientServicer) BarrierChangePassphrase(ctx context.Context, current, next []byte) error {
	return s.client.BarrierChangePassphrase(ctx, &transport.BarrierChangePassphraseRequest{Current: current, Next: next})
}

// BarrierClusterUnseal clears a cluster-wide seal of the data-plane node
// barrier, converting the wire cluster seal state back to the service report.
func (s *qrdbBarrierClientServicer) BarrierClusterUnseal(ctx context.Context) (*clusterseal.Report, error) {
	cs, err := s.client.BarrierClusterUnseal(ctx)
	if err != nil {
		return nil, err
	}
	if cs == nil {
		return nil, errors.New("barrier cluster unseal: empty response")
	}
	report := &clusterseal.Report{
		Active:          cs.Active,
		Sealed:          cs.Sealed,
		Epoch:           cs.Epoch,
		Principal:       cs.Principal,
		PrincipalTenant: cs.PrincipalTenant,
		Node:            cs.Node,
		Local:           clusterseal.Local(cs.Local),
	}
	if cs.At != "" {
		if t, parseErr := time.Parse(time.RFC3339Nano, cs.At); parseErr == nil {
			report.At = t
		}
	}
	return report, nil
}

// BarrierInitializePrecondition has no data-plane client verb: the adapter
// cannot probe the remote barrier without writing, so it refuses (fail
// closed) rather than reporting that an initialize would be attempted.
func (s *qrdbBarrierClientServicer) BarrierInitializePrecondition(context.Context) error {
	return errQRDBBarrierAdapterUnsupported
}

// BarrierInitializeShamir initializes the data-plane barrier under Shamir
// custody, splitting the unseal key to the holders enrolled in the unseal
// domain. Share material is never returned; holders claim their envelopes via
// the share-claim flow. The servicer carries no PINs, so none are sent; the
// data-plane node's PIN check decides.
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

// BarrierGenerateRecoveryKeys creates the recovery-key domain, split to the
// holders enrolled in the recovery domain. No PIN is sent (see
// BarrierInitializeShamir).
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

// BarrierDeleteRecoveryKeys removes recovery key metadata.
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

// BarrierOfficerRegister enrols a share holder of domain on the data-plane
// node: the unseal domain through OfficerRegister, the recovery domain
// through RecoveryOfficerRegister. The signed certificate in the result must
// be delivered to the holder out of band.
func (s *qrdbBarrierClientServicer) BarrierOfficerRegister(ctx context.Context, domain seal.QuorumDomain, req *qrdbservice.BarrierOfficerRegisterRequest) (*qrdbservice.BarrierOfficerRegisterResult, error) {
	if req == nil {
		return nil, errors.New("barrier officer register: nil request")
	}
	factors := make([]transport.HolderFactorEnrolment, 0, len(req.Factors))
	for _, f := range req.Factors {
		factors = append(factors, transport.HolderFactorEnrolment{Name: f.Name, Params: f.Params})
	}
	wire := &transport.OfficerRegisterRequest{
		Username:      req.Username,
		Role:          string(req.Role),
		CSRPEM:        string(req.CSRPEM),
		EncryptionKEM: req.EncryptionKEM,
		EncryptionKey: req.EncryptionKey,
		Factors:       factors,
		Designated:    req.Designated,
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
		return nil, errQRDBBarrierAdapterUnsupported
	}
	if err != nil {
		return nil, err
	}
	return &qrdbservice.BarrierOfficerRegisterResult{
		CertPEM:       []byte(resp.CertPEM),
		Role:          seal.HolderRole(resp.Role),
		Designated:    resp.Designated,
		EncryptionKEM: resp.EncryptionKEM,
		Factors:       resp.Factors,
	}, nil
}

// BarrierOfficerList returns the unseal domain's holders on the data-plane
// node. The client has no recovery-domain list verb, so any other domain is
// refused (fail closed). Only non-secret metadata is carried.
func (s *qrdbBarrierClientServicer) BarrierOfficerList(ctx context.Context, domain seal.QuorumDomain) ([]*qrdbsdk.BarrierOfficerStatus, error) {
	if domain != seal.DomainUnseal {
		return nil, errQRDBBarrierAdapterUnsupported
	}
	officers, err := s.client.OfficerList(ctx)
	if err != nil {
		return nil, err
	}
	return officerStatusesToService(officers), nil
}

// BarrierShareClaimBegin issues a challenge nonce to the named holder of
// domain on the data-plane node. The callerCertThumbprint argument is not
// forwarded on the wire: the qrdb node re-derives the caller identity from
// the data-plane connection's client certificate and fails the claim closed
// on any mismatch (defense in depth — quicbaas never vouches for SO identity).
func (s *qrdbBarrierClientServicer) BarrierShareClaimBegin(ctx context.Context, domain seal.QuorumDomain, username, _ string) (*qrdbsdk.BarrierShareClaimChallenge, error) {
	wire := &transport.ShareClaimBeginRequest{Username: username}
	var (
		resp *transport.ShareClaimBeginResponse
		err  error
	)
	switch domain {
	case seal.DomainUnseal:
		resp, err = s.client.ShareClaimBegin(ctx, wire)
	case seal.DomainRecovery:
		resp, err = s.client.RecoveryShareClaimBegin(ctx, wire)
	default:
		return nil, errQRDBBarrierAdapterUnsupported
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
// data-plane node and returns its share envelope exactly once. As with
// BarrierShareClaimBegin, the caller thumbprint is re-derived remotely from
// the data-plane connection's client certificate, never trusted from here.
func (s *qrdbBarrierClientServicer) BarrierShareClaimComplete(ctx context.Context, domain seal.QuorumDomain, username, nonceHex string, signature []byte, _ string) (*qrdbsdk.BarrierShareClaimResult, error) {
	wire := &transport.ShareClaimCompleteRequest{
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
		resp, err = s.client.ShareClaimComplete(ctx, wire)
	case seal.DomainRecovery:
		resp, err = s.client.RecoveryShareClaimComplete(ctx, wire)
	default:
		return nil, errQRDBBarrierAdapterUnsupported
	}
	if err != nil {
		return nil, err
	}
	return &qrdbsdk.BarrierShareClaimResult{
		ShareIndex: resp.ShareIndex,
		Envelope:   resp.Envelope,
	}, nil
}

// BarrierQuorumBegin issues the factor challenge a holder answers to submit a
// share to the data-plane barrier's quorum.
func (s *qrdbBarrierClientServicer) BarrierQuorumBegin(ctx context.Context, req *qrdbservice.QuorumBeginRequest) (*qrdbservice.QuorumChallengeInfo, error) {
	if req == nil {
		return nil, errors.New("barrier quorum begin: nil request")
	}
	c, err := s.client.BarrierQuorumBegin(ctx, &transport.QuorumBeginRequest{
		Domain:   string(req.Domain),
		Op:       string(req.Op),
		Username: req.Username,
		Factor:   req.Factor,
	})
	if err != nil {
		return nil, err
	}
	return &qrdbservice.QuorumChallengeInfo{
		ChallengeID: c.ChallengeID,
		Domain:      seal.QuorumDomain(c.Domain),
		Op:          seal.QuorumOp(c.Op),
		Holder:      c.Username,
		Factor:      c.Factor,
		Nonce:       c.Nonce,
		MethodData:  c.MethodData,
		ExpiresAt:   c.ExpiresAt,
	}, nil
}

// BarrierQuorumSubmit submits one authenticated holder's share toward the
// data-plane barrier's open round. The peer thumbprint is not forwarded: the
// data-plane node reads it from its own connection's TLS state.
func (s *qrdbBarrierClientServicer) BarrierQuorumSubmit(ctx context.Context, req *qrdbservice.QuorumSubmitRequest) (*qrdbservice.QuorumOutcomeInfo, error) {
	if req == nil {
		return nil, errors.New("barrier quorum submit: nil request")
	}
	o, err := s.client.BarrierQuorumSubmit(ctx, &transport.QuorumSubmitRequest{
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
	out := &qrdbservice.QuorumOutcomeInfo{
		Domain:    seal.QuorumDomain(o.Domain),
		Op:        seal.QuorumOp(o.Op),
		Required:  o.Required,
		Submitted: o.Submitted,
		Complete:  o.Complete,
	}
	if o.RootToken != "" {
		out.RootToken = &qrdbservice.RootTokenInfo{Token: o.RootToken, CreatedAt: o.RootTokenCreatedAt}
	}
	if o.Complete && seal.QuorumOp(o.Op) == seal.OpRekey {
		out.Rekey = &qrdbservice.ShamirInitInfo{
			Threshold:   o.Threshold,
			TotalShares: o.TotalShares,
			ShareCount:  o.ShareCount,
		}
	}
	return out, nil
}

// BarrierRekeyStart opens a rekey round for domain on the data-plane barrier.
// soPIN is forwarded as given; the data-plane node verifies it.
func (s *qrdbBarrierClientServicer) BarrierRekeyStart(ctx context.Context, domain seal.QuorumDomain, threshold int, policy seal.FactorPolicy, soPIN string) (*qrdbservice.QuorumRoundInfo, error) {
	r, err := s.client.BarrierRekeyStart(ctx, &transport.RekeyStartRequest{
		Domain:    string(domain),
		Threshold: threshold,
		Policy:    string(policy),
		SOPin:     transport.Secret(soPIN),
	})
	if err != nil {
		return nil, err
	}
	return quorumRoundToService(r), nil
}

// BarrierOfficerRevoke revokes a holder of domain through a quorum-gated
// rekey on the data-plane barrier. soPIN is forwarded as given; the
// data-plane node verifies it.
func (s *qrdbBarrierClientServicer) BarrierOfficerRevoke(ctx context.Context, domain seal.QuorumDomain, username string, threshold int, soPIN string) (*qrdbservice.QuorumRoundInfo, error) {
	r, err := s.client.BarrierOfficerRevoke(ctx, &transport.OfficerRevokeRequest{
		Domain:    string(domain),
		Username:  username,
		Threshold: threshold,
		SOPin:     transport.Secret(soPIN),
	})
	if err != nil {
		return nil, err
	}
	return quorumRoundToService(r), nil
}

// quorumRoundToService converts a wire QuorumRound to the service-layer
// round info.
func quorumRoundToService(r *transport.QuorumRound) *qrdbservice.QuorumRoundInfo {
	if r == nil {
		return nil
	}
	return &qrdbservice.QuorumRoundInfo{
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
