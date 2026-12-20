// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/seal"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// stubBarrierClient is a fully-controllable transport.BarrierClient for testing
// the qrdbBarrierClientServicer adapter. Each method returns the pre-seeded
// response/error and records the request it received.
type stubBarrierClient struct {
	initErr error

	unsealErr error

	changePassErr error

	sealErr error

	statusResp *transport.BarrierStatusResponse
	statusErr  error

	clusterUnsealResp *transport.ClusterSeal
	clusterUnsealErr  error

	shamirResp *transport.BarrierInitializeShamirResponse
	shamirErr  error

	recoveryResp *transport.BarrierRecoveryKeysResponse
	recoveryErr  error

	deleteRecoveryErr error

	hasRecoveryResp *transport.BarrierHasRecoveryKeysResponse
	hasRecoveryErr  error

	officerRegisterResp *transport.OfficerRegisterResponse
	officerRegisterErr  error

	officerListResp []*transport.OfficerStatus
	officerListErr  error

	claimBeginResp *transport.ShareClaimBeginResponse
	claimBeginErr  error

	claimCompleteResp *transport.ShareClaimCompleteResponse
	claimCompleteErr  error

	quorumRoundResp *transport.QuorumRound
	quorumRoundErr  error

	recoveryRegisterResp *transport.OfficerRegisterResponse
	recoveryRegisterErr  error

	recoveryClaimBeginResp *transport.ShareClaimBeginResponse
	recoveryClaimBeginErr  error

	recoveryClaimCompleteResp *transport.ShareClaimCompleteResponse
	recoveryClaimCompleteErr  error

	lastInitSecret       string
	lastUnsealSecret     string
	lastChangePass       *transport.BarrierChangePassphraseRequest
	lastShamir           *transport.BarrierInitializeShamirRequest
	lastRecoveryKeys     *transport.BarrierGenerateRecoveryKeysRequest
	lastOfficerRegister  *transport.OfficerRegisterRequest
	lastClaimBegin       *transport.ShareClaimBeginRequest
	lastClaimComplete    *transport.ShareClaimCompleteRequest
	lastRekeyStart       *transport.RekeyStartRequest
	lastOfficerRevoke    *transport.OfficerRevokeRequest
	lastRecoveryRegister *transport.OfficerRegisterRequest
	lastRecoveryBegin    *transport.ShareClaimBeginRequest
	lastRecoveryComplete *transport.ShareClaimCompleteRequest
}

func (s *stubBarrierClient) BarrierInitialize(_ context.Context, req *transport.BarrierInitializeRequest) error {
	s.lastInitSecret = string(req.Secret)
	return s.initErr
}

func (s *stubBarrierClient) BarrierUnseal(_ context.Context, req *transport.BarrierUnsealRequest) error {
	s.lastUnsealSecret = string(req.Secret)
	return s.unsealErr
}

func (s *stubBarrierClient) BarrierChangePassphrase(_ context.Context, req *transport.BarrierChangePassphraseRequest) error {
	s.lastChangePass = req
	return s.changePassErr
}

func (s *stubBarrierClient) BarrierSeal(_ context.Context) error { return s.sealErr }

func (s *stubBarrierClient) BarrierStatus(_ context.Context) (*transport.BarrierStatusResponse, error) {
	return s.statusResp, s.statusErr
}

func (s *stubBarrierClient) BarrierClusterUnseal(_ context.Context) (*transport.ClusterSeal, error) {
	return s.clusterUnsealResp, s.clusterUnsealErr
}

func (s *stubBarrierClient) BarrierEnableEncryption(_ context.Context, _ *transport.BarrierEnableEncryptionRequest) (*transport.BarrierEnableEncryptionResponse, error) {
	return &transport.BarrierEnableEncryptionResponse{Status: "migration_started"}, nil
}

func (s *stubBarrierClient) BarrierInitializeShamir(_ context.Context, req *transport.BarrierInitializeShamirRequest) (*transport.BarrierInitializeShamirResponse, error) {
	s.lastShamir = req
	return s.shamirResp, s.shamirErr
}

func (s *stubBarrierClient) BarrierGenerateRecoveryKeys(_ context.Context, req *transport.BarrierGenerateRecoveryKeysRequest) (*transport.BarrierRecoveryKeysResponse, error) {
	s.lastRecoveryKeys = req
	return s.recoveryResp, s.recoveryErr
}

func (s *stubBarrierClient) BarrierDeleteRecoveryKeys(_ context.Context) error {
	return s.deleteRecoveryErr
}

func (s *stubBarrierClient) BarrierHasRecoveryKeys(_ context.Context) (*transport.BarrierHasRecoveryKeysResponse, error) {
	return s.hasRecoveryResp, s.hasRecoveryErr
}

func (s *stubBarrierClient) OfficerRegister(_ context.Context, req *transport.OfficerRegisterRequest) (*transport.OfficerRegisterResponse, error) {
	s.lastOfficerRegister = req
	return s.officerRegisterResp, s.officerRegisterErr
}

func (s *stubBarrierClient) OfficerList(_ context.Context) ([]*transport.OfficerStatus, error) {
	return s.officerListResp, s.officerListErr
}

func (s *stubBarrierClient) ShareClaimBegin(_ context.Context, req *transport.ShareClaimBeginRequest) (*transport.ShareClaimBeginResponse, error) {
	s.lastClaimBegin = req
	return s.claimBeginResp, s.claimBeginErr
}

func (s *stubBarrierClient) ShareClaimComplete(_ context.Context, req *transport.ShareClaimCompleteRequest) (*transport.ShareClaimCompleteResponse, error) {
	s.lastClaimComplete = req
	return s.claimCompleteResp, s.claimCompleteErr
}

func (s *stubBarrierClient) BarrierQuorumBegin(_ context.Context, _ *transport.QuorumBeginRequest) (*transport.QuorumChallenge, error) {
	return &transport.QuorumChallenge{}, nil
}

func (s *stubBarrierClient) BarrierQuorumSubmit(_ context.Context, _ *transport.QuorumSubmitRequest) (*transport.QuorumOutcome, error) {
	return &transport.QuorumOutcome{}, nil
}

func (s *stubBarrierClient) BarrierRekeyStart(_ context.Context, req *transport.RekeyStartRequest) (*transport.QuorumRound, error) {
	s.lastRekeyStart = req
	return s.quorumRoundResp, s.quorumRoundErr
}

func (s *stubBarrierClient) BarrierOfficerRevoke(_ context.Context, req *transport.OfficerRevokeRequest) (*transport.QuorumRound, error) {
	s.lastOfficerRevoke = req
	return s.quorumRoundResp, s.quorumRoundErr
}

func (s *stubBarrierClient) RecoveryOfficerRegister(_ context.Context, req *transport.OfficerRegisterRequest) (*transport.OfficerRegisterResponse, error) {
	s.lastRecoveryRegister = req
	return s.recoveryRegisterResp, s.recoveryRegisterErr
}

func (s *stubBarrierClient) RecoveryShareClaimBegin(_ context.Context, req *transport.ShareClaimBeginRequest) (*transport.ShareClaimBeginResponse, error) {
	s.lastRecoveryBegin = req
	return s.recoveryClaimBeginResp, s.recoveryClaimBeginErr
}

func (s *stubBarrierClient) RecoveryShareClaimComplete(_ context.Context, req *transport.ShareClaimCompleteRequest) (*transport.ShareClaimCompleteResponse, error) {
	s.lastRecoveryComplete = req
	return s.recoveryClaimCompleteResp, s.recoveryClaimCompleteErr
}

func TestQRDBBarrierClientServicer_Initialize(t *testing.T) {
	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		c := &stubBarrierClient{}
		s := newQRDBBarrierClientServicer(c)
		if err := s.BarrierInitialize(ctx, []byte("secret")); err != nil {
			t.Fatalf("BarrierInitialize: %v", err)
		}
		if c.lastInitSecret != "secret" {
			t.Fatalf("secret not propagated: %q", c.lastInitSecret)
		}
	})

	t.Run("already initialized treated as success", func(t *testing.T) {
		c := &stubBarrierClient{initErr: qrdbsdk.ErrAlreadyInitialized}
		s := newQRDBBarrierClientServicer(c)
		if err := s.BarrierInitialize(ctx, []byte("x")); err != nil {
			t.Fatalf("expected nil for already-initialized, got %v", err)
		}
	})

	t.Run("error propagated", func(t *testing.T) {
		want := errors.New("boom")
		c := &stubBarrierClient{initErr: want}
		s := newQRDBBarrierClientServicer(c)
		if err := s.BarrierInitialize(ctx, []byte("x")); !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
	})
}

func TestQRDBBarrierClientServicer_UnsealSeal(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{}
	s := newQRDBBarrierClientServicer(c)
	if err := s.BarrierUnseal(ctx, []byte("k")); err != nil {
		t.Fatalf("BarrierUnseal: %v", err)
	}
	if c.lastUnsealSecret != "k" {
		t.Fatalf("unseal secret not propagated")
	}
	if err := s.BarrierSeal(ctx); err != nil {
		t.Fatalf("BarrierSeal: %v", err)
	}

	want := errors.New("seal fail")
	c2 := &stubBarrierClient{unsealErr: want, sealErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if err := s2.BarrierUnseal(ctx, []byte("k")); !errors.Is(err, want) {
		t.Fatalf("unseal err: %v", err)
	}
	if err := s2.BarrierSeal(ctx); !errors.Is(err, want) {
		t.Fatalf("seal err: %v", err)
	}
}

func TestQRDBBarrierClientServicer_Status(t *testing.T) {
	ctx := context.Background()

	t.Run("parses rfc3339", func(t *testing.T) {
		ts := "2026-01-02T15:04:05Z"
		c := &stubBarrierClient{statusResp: &transport.BarrierStatusResponse{
			Sealed: true, Strategy: "shamir", HardwareBacked: true, InitializedAt: ts,
		}}
		s := newQRDBBarrierClientServicer(c)
		info, err := s.BarrierStatus(ctx)
		if err != nil {
			t.Fatalf("BarrierStatus: %v", err)
		}
		if !info.Sealed || info.Strategy != "shamir" || !info.HardwareBacked {
			t.Fatalf("status mapping wrong: %+v", info)
		}
		want, _ := time.Parse(time.RFC3339, ts)
		if !info.InitializedAt.Equal(want) {
			t.Fatalf("timestamp not parsed: %v", info.InitializedAt)
		}
	})

	t.Run("parses rfc3339nano fallback", func(t *testing.T) {
		ts := "2026-01-02T15:04:05.123456789Z"
		c := &stubBarrierClient{statusResp: &transport.BarrierStatusResponse{InitializedAt: ts}}
		s := newQRDBBarrierClientServicer(c)
		info, err := s.BarrierStatus(ctx)
		if err != nil {
			t.Fatalf("BarrierStatus: %v", err)
		}
		if info.InitializedAt.IsZero() {
			t.Fatalf("nano timestamp not parsed")
		}
	})

	t.Run("invalid timestamp ignored", func(t *testing.T) {
		c := &stubBarrierClient{statusResp: &transport.BarrierStatusResponse{InitializedAt: "not-a-time"}}
		s := newQRDBBarrierClientServicer(c)
		info, err := s.BarrierStatus(ctx)
		if err != nil {
			t.Fatalf("BarrierStatus: %v", err)
		}
		if !info.InitializedAt.IsZero() {
			t.Fatalf("invalid timestamp should be zero")
		}
	})

	t.Run("error", func(t *testing.T) {
		want := errors.New("nope")
		c := &stubBarrierClient{statusErr: want}
		s := newQRDBBarrierClientServicer(c)
		if _, err := s.BarrierStatus(ctx); !errors.Is(err, want) {
			t.Fatalf("expected err, got %v", err)
		}
	})
}

func TestQRDBBarrierClientServicer_Shamir(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{shamirResp: &transport.BarrierInitializeShamirResponse{
		Threshold: 2, TotalShares: 3, ShareCount: 3,
	}}
	s := newQRDBBarrierClientServicer(c)
	info, err := s.BarrierInitializeShamir(ctx, 2, 3, seal.FactorPolicyDesignated)
	if err != nil {
		t.Fatalf("BarrierInitializeShamir: %v", err)
	}
	if info.Threshold != 2 || info.TotalShares != 3 || info.ShareCount != 3 {
		t.Fatalf("shamir mapping wrong: %+v", info)
	}
	if c.lastShamir.Threshold != 2 || c.lastShamir.TotalShares != 3 || c.lastShamir.Policy != string(seal.FactorPolicyDesignated) {
		t.Fatalf("shamir request not propagated: %+v", c.lastShamir)
	}

	want := errors.New("shamir fail")
	c2 := &stubBarrierClient{shamirErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierInitializeShamir(ctx, 1, 1, seal.FactorPolicyDesignated); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_ChangePassphrase(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{}
	s := newQRDBBarrierClientServicer(c)
	if err := s.BarrierChangePassphrase(ctx, []byte("old"), []byte("new")); err != nil {
		t.Fatalf("BarrierChangePassphrase: %v", err)
	}
	if string(c.lastChangePass.Current) != "old" || string(c.lastChangePass.Next) != "new" {
		t.Fatalf("change passphrase request not propagated: %+v", c.lastChangePass)
	}

	want := errors.New("change fail")
	c2 := &stubBarrierClient{changePassErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if err := s2.BarrierChangePassphrase(ctx, nil, nil); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_ClusterUnseal(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{clusterUnsealResp: &transport.ClusterSeal{
		Active: true, Epoch: 7, Principal: "admin", Node: "n1",
		At: "2026-03-04T05:06:07.5Z", Local: "serving",
	}}
	s := newQRDBBarrierClientServicer(c)
	rep, err := s.BarrierClusterUnseal(ctx)
	if err != nil {
		t.Fatalf("BarrierClusterUnseal: %v", err)
	}
	if !rep.Active || rep.Epoch != 7 || rep.Principal != "admin" || rep.Node != "n1" || rep.At.IsZero() {
		t.Fatalf("cluster seal mapping wrong: %+v", rep)
	}

	want := errors.New("cluster fail")
	c2 := &stubBarrierClient{clusterUnsealErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierClusterUnseal(ctx); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_RecoveryKeys(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{recoveryResp: &transport.BarrierRecoveryKeysResponse{
		Threshold: 2, Total: 3, ShareCount: 3,
	}}
	s := newQRDBBarrierClientServicer(c)
	info, err := s.BarrierGenerateRecoveryKeys(ctx, 2, seal.FactorPolicyDesignated)
	if err != nil {
		t.Fatalf("BarrierGenerateRecoveryKeys: %v", err)
	}
	if info.Threshold != 2 || info.Total != 3 || info.ShareCount != 3 {
		t.Fatalf("recovery mapping wrong: %+v", info)
	}
	if c.lastRecoveryKeys.Threshold != 2 || c.lastRecoveryKeys.Policy != string(seal.FactorPolicyDesignated) {
		t.Fatalf("recovery request not propagated: %+v", c.lastRecoveryKeys)
	}

	want := errors.New("rec fail")
	c2 := &stubBarrierClient{recoveryErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierGenerateRecoveryKeys(ctx, 1, seal.FactorPolicyDesignated); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_DeleteHasRecoveryKeys(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{hasRecoveryResp: &transport.BarrierHasRecoveryKeysResponse{HasKeys: true}}
	s := newQRDBBarrierClientServicer(c)
	if err := s.BarrierDeleteRecoveryKeys(ctx); err != nil {
		t.Fatalf("BarrierDeleteRecoveryKeys: %v", err)
	}
	has, err := s.BarrierHasRecoveryKeys(ctx)
	if err != nil || !has {
		t.Fatalf("BarrierHasRecoveryKeys: has=%v err=%v", has, err)
	}

	want := errors.New("fail")
	c2 := &stubBarrierClient{deleteRecoveryErr: want, hasRecoveryErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if err := s2.BarrierDeleteRecoveryKeys(ctx); !errors.Is(err, want) {
		t.Fatalf("delete err: %v", err)
	}
	if has, err := s2.BarrierHasRecoveryKeys(ctx); err == nil || has {
		t.Fatalf("has err expected, got has=%v err=%v", has, err)
	}
}

func TestQRDBBarrierClientServicer_OfficerRegister(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{officerRegisterResp: &transport.OfficerRegisterResponse{
		CertPEM: "cert", Role: string(seal.RoleSecurityOfficer), Designated: "piv", Factors: []string{"piv"},
	}}
	s := newQRDBBarrierClientServicer(c)
	result, err := s.BarrierOfficerRegister(ctx, seal.DomainUnseal, &qrdbsdk.BarrierOfficerRegisterRequest{
		Username:   "so-1",
		Role:       seal.RoleSecurityOfficer,
		CSRPEM:     []byte("csr"),
		Designated: "piv",
	})
	if err != nil {
		t.Fatalf("BarrierOfficerRegister: %v", err)
	}
	if string(result.CertPEM) != "cert" || result.Role != seal.RoleSecurityOfficer || result.Designated != "piv" {
		t.Fatalf("register mapping wrong: %+v", result)
	}
	req := c.lastOfficerRegister
	if req.Username != "so-1" || req.CSRPEM != "csr" || req.Role != string(seal.RoleSecurityOfficer) || req.Designated != "piv" {
		t.Fatalf("register request not propagated: %+v", req)
	}
	if c.lastRecoveryRegister != nil {
		t.Fatalf("unseal-domain register reached the recovery route")
	}

	if _, err := s.BarrierOfficerRegister(ctx, seal.QuorumDomain("bogus"), &qrdbsdk.BarrierOfficerRegisterRequest{Username: "x"}); err == nil {
		t.Fatal("expected unknown domain to be refused")
	}

	want := errors.New("register fail")
	c2 := &stubBarrierClient{officerRegisterErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierOfficerRegister(ctx, seal.DomainUnseal, &qrdbsdk.BarrierOfficerRegisterRequest{Username: "x"}); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_OfficerList(t *testing.T) {
	ctx := context.Background()

	enrolled := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	claimed := enrolled.Add(time.Hour)
	officers := []*transport.OfficerStatus{
		nil, // nil entries are skipped, never dereferenced
		{
			Username:       "so-1",
			CertThumbprint: "thumb",
			ShareIndex:     1,
			Factors:        []string{"piv"},
			EnrolledAt:     enrolled,
			ClaimedAt:      claimed,
			SharePending:   true,
		},
	}

	c := &stubBarrierClient{officerListResp: officers}
	s := newQRDBBarrierClientServicer(c)
	got, err := s.BarrierOfficerList(ctx, seal.DomainUnseal)
	if err != nil {
		t.Fatalf("BarrierOfficerList: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected nil entry skipped, got %d entries", len(got))
	}
	o := got[0]
	if o.Username != "so-1" || o.CertThumbprint != "thumb" || o.ShareIndex != 1 ||
		len(o.Factors) != 1 || o.Factors[0] != "piv" || !o.EnrolledAt.Equal(enrolled) ||
		!o.ClaimedAt.Equal(claimed) || !o.SharePending {
		t.Fatalf("list mapping wrong: %+v", o)
	}
	if _, err := s.BarrierOfficerList(ctx, seal.DomainRecovery); err == nil {
		t.Fatal("expected the recovery domain list to be refused")
	}

	want := errors.New("list fail")
	c2 := &stubBarrierClient{officerListErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierOfficerList(ctx, seal.DomainUnseal); !errors.Is(err, want) {
		t.Fatalf("list err: %v", err)
	}
}

func TestQRDBBarrierClientServicer_ShareClaimBegin(t *testing.T) {
	ctx := context.Background()

	expires := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	c := &stubBarrierClient{claimBeginResp: &transport.ShareClaimBeginResponse{
		NonceHex: "abcd", ExpiresAt: expires,
	}}
	s := newQRDBBarrierClientServicer(c)
	challenge, err := s.BarrierShareClaimBegin(ctx, seal.DomainUnseal, "so-1", "local-thumbprint-ignored")
	if err != nil {
		t.Fatalf("BarrierShareClaimBegin: %v", err)
	}
	if challenge.NonceHex != "abcd" || !challenge.ExpiresAt.Equal(expires) {
		t.Fatalf("claim begin mapping wrong: %+v", challenge)
	}
	if c.lastClaimBegin.Username != "so-1" {
		t.Fatalf("username not propagated: %+v", c.lastClaimBegin)
	}

	want := errors.New("begin fail")
	c2 := &stubBarrierClient{claimBeginErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierShareClaimBegin(ctx, seal.DomainUnseal, "so-1", ""); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_ShareClaimComplete(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{claimCompleteResp: &transport.ShareClaimCompleteResponse{
		ShareIndex: 3, Envelope: []byte("envelope"),
	}}
	s := newQRDBBarrierClientServicer(c)
	result, err := s.BarrierShareClaimComplete(ctx, seal.DomainUnseal, "so-1", "abcd", []byte("sig"), "local-thumbprint-ignored")
	if err != nil {
		t.Fatalf("BarrierShareClaimComplete: %v", err)
	}
	if result.ShareIndex != 3 || string(result.Envelope) != "envelope" {
		t.Fatalf("claim complete mapping wrong: %+v", result)
	}
	req := c.lastClaimComplete
	if req.Username != "so-1" || req.NonceHex != "abcd" || string(req.Signature) != "sig" {
		t.Fatalf("claim complete request not propagated: %+v", req)
	}

	want := errors.New("complete fail")
	c2 := &stubBarrierClient{claimCompleteErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierShareClaimComplete(ctx, seal.DomainUnseal, "so-1", "n", nil, ""); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_RekeyStartAndRevoke(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{quorumRoundResp: &transport.QuorumRound{
		Domain: string(seal.DomainUnseal), Required: 2, Submitted: 0, NewThreshold: 3,
	}}
	s := newQRDBBarrierClientServicer(c)
	round, err := s.BarrierRekeyStart(ctx, seal.DomainUnseal, 3, seal.FactorPolicyDesignated, "so-pin")
	if err != nil {
		t.Fatalf("BarrierRekeyStart: %v", err)
	}
	if round.Domain != seal.DomainUnseal || round.Required != 2 || round.NewThreshold != 3 {
		t.Fatalf("rekey round mapping wrong: %+v", round)
	}
	if c.lastRekeyStart.Threshold != 3 || string(c.lastRekeyStart.SOPin) != "so-pin" {
		t.Fatalf("rekey request not propagated: %+v", c.lastRekeyStart)
	}
	if _, err := s.BarrierOfficerRevoke(ctx, seal.DomainUnseal, "so-2", 2, "so-pin"); err != nil {
		t.Fatalf("BarrierOfficerRevoke: %v", err)
	}
	if c.lastOfficerRevoke.Username != "so-2" || c.lastOfficerRevoke.Threshold != 2 {
		t.Fatalf("revoke request not propagated: %+v", c.lastOfficerRevoke)
	}

	want := errors.New("round fail")
	c2 := &stubBarrierClient{quorumRoundErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierRekeyStart(ctx, seal.DomainUnseal, 1, seal.FactorPolicyDesignated, ""); !errors.Is(err, want) {
		t.Fatalf("rekey err: %v", err)
	}
	if _, err := s2.BarrierOfficerRevoke(ctx, seal.DomainUnseal, "x", 1, ""); !errors.Is(err, want) {
		t.Fatalf("revoke err: %v", err)
	}
}

func TestQRDBBarrierClientServicer_RecoveryOfficerRegister(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{recoveryRegisterResp: &transport.OfficerRegisterResponse{
		CertPEM: "rcert", Role: string(seal.RoleSecurityOfficer),
	}}
	s := newQRDBBarrierClientServicer(c)
	result, err := s.BarrierOfficerRegister(ctx, seal.DomainRecovery, &qrdbsdk.BarrierOfficerRegisterRequest{
		Username: "ro-1", CSRPEM: []byte("rcsr"),
	})
	if err != nil {
		t.Fatalf("BarrierOfficerRegister(recovery): %v", err)
	}
	if string(result.CertPEM) != "rcert" {
		t.Fatalf("recovery register mapping wrong: %+v", result)
	}
	if c.lastRecoveryRegister.Username != "ro-1" || c.lastRecoveryRegister.CSRPEM != "rcsr" {
		t.Fatalf("recovery register request not propagated: %+v", c.lastRecoveryRegister)
	}
	if c.lastOfficerRegister != nil {
		t.Fatalf("recovery-domain register reached the unseal route")
	}

	want := errors.New("rr fail")
	c2 := &stubBarrierClient{recoveryRegisterErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierOfficerRegister(ctx, seal.DomainRecovery, &qrdbsdk.BarrierOfficerRegisterRequest{Username: "x"}); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_RecoveryShareClaim(t *testing.T) {
	ctx := context.Background()

	expires := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	c := &stubBarrierClient{
		recoveryClaimBeginResp: &transport.ShareClaimBeginResponse{
			NonceHex: "ef01", ExpiresAt: expires,
		},
		recoveryClaimCompleteResp: &transport.ShareClaimCompleteResponse{
			ShareIndex: 5, Envelope: []byte("renvelope"),
		},
	}
	s := newQRDBBarrierClientServicer(c)

	challenge, err := s.BarrierShareClaimBegin(ctx, seal.DomainRecovery, "ro-1", "local-thumbprint-ignored")
	if err != nil {
		t.Fatalf("BarrierShareClaimBegin(recovery): %v", err)
	}
	if challenge.NonceHex != "ef01" || !challenge.ExpiresAt.Equal(expires) {
		t.Fatalf("recovery begin mapping wrong: %+v", challenge)
	}
	if c.lastRecoveryBegin.Username != "ro-1" {
		t.Fatalf("recovery begin username not propagated: %+v", c.lastRecoveryBegin)
	}

	result, err := s.BarrierShareClaimComplete(ctx, seal.DomainRecovery, "ro-1", "ef01", []byte("rsig"), "local-thumbprint-ignored")
	if err != nil {
		t.Fatalf("BarrierShareClaimComplete(recovery): %v", err)
	}
	if result.ShareIndex != 5 || string(result.Envelope) != "renvelope" {
		t.Fatalf("recovery complete mapping wrong: %+v", result)
	}
	req := c.lastRecoveryComplete
	if req.Username != "ro-1" || req.NonceHex != "ef01" || string(req.Signature) != "rsig" {
		t.Fatalf("recovery complete request not propagated: %+v", req)
	}

	if _, err := s.BarrierShareClaimBegin(ctx, seal.QuorumDomain("bogus"), "ro-1", ""); err == nil {
		t.Fatal("expected unknown domain claim begin to be refused")
	}
	if _, err := s.BarrierShareClaimComplete(ctx, seal.QuorumDomain("bogus"), "ro-1", "n", nil, ""); err == nil {
		t.Fatal("expected unknown domain claim complete to be refused")
	}

	want := errors.New("recovery claim fail")
	c2 := &stubBarrierClient{recoveryClaimBeginErr: want, recoveryClaimCompleteErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierShareClaimBegin(ctx, seal.DomainRecovery, "ro-1", ""); !errors.Is(err, want) {
		t.Fatalf("recovery begin err: %v", err)
	}
	if _, err := s2.BarrierShareClaimComplete(ctx, seal.DomainRecovery, "ro-1", "n", nil, ""); !errors.Is(err, want) {
		t.Fatalf("recovery complete err: %v", err)
	}
}
