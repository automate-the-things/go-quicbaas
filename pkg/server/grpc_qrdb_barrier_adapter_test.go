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
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// stubBarrierClient is a fully-controllable transport.BarrierClient for testing
// the qrdbBarrierClientServicer adapter. Each method returns the pre-seeded
// response/error and records the request it received.
type stubBarrierClient struct {
	initErr   error
	unsealErr error
	sealErr   error

	statusResp *transport.BarrierStatusResponse
	statusErr  error

	changePassphraseErr error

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

	recoveryRegisterResp *transport.OfficerRegisterResponse
	recoveryRegisterErr  error

	recoveryClaimBeginResp *transport.ShareClaimBeginResponse
	recoveryClaimBeginErr  error

	recoveryClaimCompleteResp *transport.ShareClaimCompleteResponse
	recoveryClaimCompleteErr  error

	quorumBeginResp *transport.QuorumChallenge
	quorumBeginErr  error

	quorumSubmitResp *transport.QuorumOutcome
	quorumSubmitErr  error

	rekeyStartResp *transport.QuorumRound
	rekeyStartErr  error

	officerRevokeResp *transport.QuorumRound
	officerRevokeErr  error

	lastInitSecret       string
	lastUnsealSecret     string
	lastChangePassphrase *transport.BarrierChangePassphraseRequest
	lastShamir           *transport.BarrierInitializeShamirRequest
	lastRecoveryKeys     *transport.BarrierGenerateRecoveryKeysRequest
	lastOfficerRegister  *transport.OfficerRegisterRequest
	lastClaimBegin       *transport.ShareClaimBeginRequest
	lastClaimComplete    *transport.ShareClaimCompleteRequest
	lastRecoveryRegister *transport.OfficerRegisterRequest
	lastRecoveryBegin    *transport.ShareClaimBeginRequest
	lastRecoveryComplete *transport.ShareClaimCompleteRequest
	lastQuorumBegin      *transport.QuorumBeginRequest
	lastQuorumSubmit     *transport.QuorumSubmitRequest
	lastRekeyStart       *transport.RekeyStartRequest
	lastOfficerRevoke    *transport.OfficerRevokeRequest
}

var _ transport.BarrierClient = (*stubBarrierClient)(nil)

func (s *stubBarrierClient) BarrierInitialize(_ context.Context, req *transport.BarrierInitializeRequest) error {
	s.lastInitSecret = string(req.Secret)
	return s.initErr
}

func (s *stubBarrierClient) BarrierUnseal(_ context.Context, req *transport.BarrierUnsealRequest) error {
	s.lastUnsealSecret = string(req.Secret)
	return s.unsealErr
}

func (s *stubBarrierClient) BarrierChangePassphrase(_ context.Context, req *transport.BarrierChangePassphraseRequest) error {
	s.lastChangePassphrase = req
	return s.changePassphraseErr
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

func (s *stubBarrierClient) BarrierQuorumBegin(_ context.Context, req *transport.QuorumBeginRequest) (*transport.QuorumChallenge, error) {
	s.lastQuorumBegin = req
	return s.quorumBeginResp, s.quorumBeginErr
}

func (s *stubBarrierClient) BarrierQuorumSubmit(_ context.Context, req *transport.QuorumSubmitRequest) (*transport.QuorumOutcome, error) {
	s.lastQuorumSubmit = req
	return s.quorumSubmitResp, s.quorumSubmitErr
}

func (s *stubBarrierClient) BarrierRekeyStart(_ context.Context, req *transport.RekeyStartRequest) (*transport.QuorumRound, error) {
	s.lastRekeyStart = req
	return s.rekeyStartResp, s.rekeyStartErr
}

func (s *stubBarrierClient) BarrierOfficerRevoke(_ context.Context, req *transport.OfficerRevokeRequest) (*transport.QuorumRound, error) {
	s.lastOfficerRevoke = req
	return s.officerRevokeResp, s.officerRevokeErr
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

	t.Run("precondition refused fail closed", func(t *testing.T) {
		s := newQRDBBarrierClientServicer(&stubBarrierClient{})
		if err := s.BarrierInitializePrecondition(ctx); !errors.Is(err, errQRDBBarrierAdapterUnsupported) {
			t.Fatalf("expected unsupported, got %v", err)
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

func TestQRDBBarrierClientServicer_ChangePassphrase(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{}
	s := newQRDBBarrierClientServicer(c)
	if err := s.BarrierChangePassphrase(ctx, []byte("old"), []byte("new")); err != nil {
		t.Fatalf("BarrierChangePassphrase: %v", err)
	}
	if string(c.lastChangePassphrase.Current) != "old" || string(c.lastChangePassphrase.Next) != "new" {
		t.Fatalf("passphrases not propagated: %+v", c.lastChangePassphrase)
	}

	want := errors.New("change fail")
	s2 := newQRDBBarrierClientServicer(&stubBarrierClient{changePassphraseErr: want})
	if err := s2.BarrierChangePassphrase(ctx, nil, nil); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_ClusterUnseal(t *testing.T) {
	ctx := context.Background()

	at := "2026-01-02T15:04:05.5Z"
	c := &stubBarrierClient{clusterUnsealResp: &transport.ClusterSeal{
		Active: true, Sealed: false, Epoch: 7, Principal: "so-1", Node: "n1", At: at,
	}}
	s := newQRDBBarrierClientServicer(c)
	report, err := s.BarrierClusterUnseal(ctx)
	if err != nil {
		t.Fatalf("BarrierClusterUnseal: %v", err)
	}
	if !report.Active || report.Sealed || report.Epoch != 7 || report.Principal != "so-1" || report.Node != "n1" {
		t.Fatalf("cluster seal mapping wrong: %+v", report)
	}
	if report.At.IsZero() {
		t.Fatalf("timestamp not parsed")
	}

	if _, err := newQRDBBarrierClientServicer(&stubBarrierClient{}).BarrierClusterUnseal(ctx); err == nil {
		t.Fatalf("expected an error for an empty response")
	}

	want := errors.New("cluster fail")
	s2 := newQRDBBarrierClientServicer(&stubBarrierClient{clusterUnsealErr: want})
	if _, err := s2.BarrierClusterUnseal(ctx); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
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

	t.Run("sealed reply carries the initialized flag without a time", func(t *testing.T) {
		c := &stubBarrierClient{statusResp: &transport.BarrierStatusResponse{
			Initialized: true, Sealed: true,
		}}
		s := newQRDBBarrierClientServicer(c)
		info, err := s.BarrierStatus(ctx)
		if err != nil {
			t.Fatalf("BarrierStatus: %v", err)
		}
		if !info.Initialized {
			t.Fatalf("initialized flag dropped: %+v", info)
		}
		if !info.InitializedAt.IsZero() {
			t.Fatalf("timestamp should be zero: %v", info.InitializedAt)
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
	info, err := s.BarrierInitializeShamir(ctx, 2, 3, seal.FactorPolicy("any"))
	if err != nil {
		t.Fatalf("BarrierInitializeShamir: %v", err)
	}
	if info.Threshold != 2 || info.TotalShares != 3 || info.ShareCount != 3 {
		t.Fatalf("shamir mapping wrong: %+v", info)
	}
	if c.lastShamir.Threshold != 2 || c.lastShamir.TotalShares != 3 || c.lastShamir.Policy != "any" {
		t.Fatalf("shamir request not propagated: %+v", c.lastShamir)
	}

	want := errors.New("shamir fail")
	c2 := &stubBarrierClient{shamirErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierInitializeShamir(ctx, 1, 1, ""); !errors.Is(err, want) {
		t.Fatalf("expected err, got %v", err)
	}
}

func TestQRDBBarrierClientServicer_RecoveryKeys(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{recoveryResp: &transport.BarrierRecoveryKeysResponse{
		Threshold: 2, Total: 3, ShareCount: 3,
	}}
	s := newQRDBBarrierClientServicer(c)
	info, err := s.BarrierGenerateRecoveryKeys(ctx, 2, seal.FactorPolicy("any"))
	if err != nil {
		t.Fatalf("BarrierGenerateRecoveryKeys: %v", err)
	}
	if info.Threshold != 2 || info.Total != 3 || info.ShareCount != 3 {
		t.Fatalf("recovery mapping wrong: %+v", info)
	}
	if c.lastRecoveryKeys.Threshold != 2 || c.lastRecoveryKeys.Policy != "any" {
		t.Fatalf("recovery request not propagated: %+v", c.lastRecoveryKeys)
	}

	want := errors.New("rec fail")
	c2 := &stubBarrierClient{recoveryErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierGenerateRecoveryKeys(ctx, 1, ""); !errors.Is(err, want) {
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

	resp := &transport.OfficerRegisterResponse{CertPEM: "cert"}
	c := &stubBarrierClient{officerRegisterResp: resp, recoveryRegisterResp: &transport.OfficerRegisterResponse{CertPEM: "rcert"}}
	s := newQRDBBarrierClientServicer(c)

	result, err := s.BarrierOfficerRegister(ctx, seal.DomainUnseal, &qrdbservice.BarrierOfficerRegisterRequest{
		Username: "so-1",
		CSRPEM:   []byte("csr"),
	})
	if err != nil {
		t.Fatalf("BarrierOfficerRegister: %v", err)
	}
	if string(result.CertPEM) != "cert" {
		t.Fatalf("register mapping wrong: %+v", result)
	}
	if req := c.lastOfficerRegister; req.Username != "so-1" || req.CSRPEM != "csr" {
		t.Fatalf("register request not propagated: %+v", req)
	}

	result, err = s.BarrierOfficerRegister(ctx, seal.DomainRecovery, &qrdbservice.BarrierOfficerRegisterRequest{Username: "ro-1"})
	if err != nil {
		t.Fatalf("recovery BarrierOfficerRegister: %v", err)
	}
	if string(result.CertPEM) != "rcert" || c.lastRecoveryRegister.Username != "ro-1" {
		t.Fatalf("recovery register not routed: %+v", result)
	}

	if _, err := s.BarrierOfficerRegister(ctx, seal.QuorumDomain("bogus"), &qrdbservice.BarrierOfficerRegisterRequest{}); !errors.Is(err, errQRDBBarrierAdapterUnsupported) {
		t.Fatalf("unknown domain: expected unsupported, got %v", err)
	}
	if _, err := s.BarrierOfficerRegister(ctx, seal.DomainUnseal, nil); err == nil {
		t.Fatalf("nil request: expected an error")
	}

	want := errors.New("register fail")
	c2 := &stubBarrierClient{officerRegisterErr: want}
	s2 := newQRDBBarrierClientServicer(c2)
	if _, err := s2.BarrierOfficerRegister(ctx, seal.DomainUnseal, &qrdbservice.BarrierOfficerRegisterRequest{Username: "x"}); !errors.Is(err, want) {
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
		!o.EnrolledAt.Equal(enrolled) || !o.ClaimedAt.Equal(claimed) || !o.SharePending {
		t.Fatalf("officer mapping wrong: %+v", o)
	}

	if _, err := s.BarrierOfficerList(ctx, seal.DomainRecovery); !errors.Is(err, errQRDBBarrierAdapterUnsupported) {
		t.Fatalf("recovery list: expected unsupported, got %v", err)
	}

	want := errors.New("list fail")
	s2 := newQRDBBarrierClientServicer(&stubBarrierClient{officerListErr: want})
	if _, err := s2.BarrierOfficerList(ctx, seal.DomainUnseal); !errors.Is(err, want) {
		t.Fatalf("list err: %v", err)
	}
}

func TestQRDBBarrierClientServicer_ShareClaim(t *testing.T) {
	ctx := context.Background()

	expires := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	c := &stubBarrierClient{
		claimBeginResp:            &transport.ShareClaimBeginResponse{NonceHex: "abcd", ExpiresAt: expires},
		claimCompleteResp:         &transport.ShareClaimCompleteResponse{ShareIndex: 3},
		recoveryClaimBeginResp:    &transport.ShareClaimBeginResponse{NonceHex: "ef01", ExpiresAt: expires},
		recoveryClaimCompleteResp: &transport.ShareClaimCompleteResponse{ShareIndex: 5},
	}
	s := newQRDBBarrierClientServicer(c)

	challenge, err := s.BarrierShareClaimBegin(ctx, seal.DomainUnseal, "so-1", "local-thumbprint-ignored")
	if err != nil {
		t.Fatalf("BarrierShareClaimBegin: %v", err)
	}
	if challenge.NonceHex != "abcd" || !challenge.ExpiresAt.Equal(expires) || c.lastClaimBegin.Username != "so-1" {
		t.Fatalf("claim begin mapping wrong: %+v", challenge)
	}
	result, err := s.BarrierShareClaimComplete(ctx, seal.DomainUnseal, "so-1", "abcd", []byte("sig"), "local-thumbprint-ignored")
	if err != nil {
		t.Fatalf("BarrierShareClaimComplete: %v", err)
	}
	if result.ShareIndex != 3 {
		t.Fatalf("claim complete mapping wrong: %+v", result)
	}
	if req := c.lastClaimComplete; req.Username != "so-1" || req.NonceHex != "abcd" || string(req.Signature) != "sig" {
		t.Fatalf("claim complete request not propagated: %+v", req)
	}

	challenge, err = s.BarrierShareClaimBegin(ctx, seal.DomainRecovery, "ro-1", "")
	if err != nil || challenge.NonceHex != "ef01" || c.lastRecoveryBegin.Username != "ro-1" {
		t.Fatalf("recovery claim begin not routed: %+v %v", challenge, err)
	}
	result, err = s.BarrierShareClaimComplete(ctx, seal.DomainRecovery, "ro-1", "ef01", []byte("rsig"), "")
	if err != nil || result.ShareIndex != 5 || c.lastRecoveryComplete.Username != "ro-1" {
		t.Fatalf("recovery claim complete not routed: %+v %v", result, err)
	}

	bogus := seal.QuorumDomain("bogus")
	if _, err := s.BarrierShareClaimBegin(ctx, bogus, "x", ""); !errors.Is(err, errQRDBBarrierAdapterUnsupported) {
		t.Fatalf("unknown domain begin: %v", err)
	}
	if _, err := s.BarrierShareClaimComplete(ctx, bogus, "x", "n", nil, ""); !errors.Is(err, errQRDBBarrierAdapterUnsupported) {
		t.Fatalf("unknown domain complete: %v", err)
	}

	want := errors.New("claim fail")
	s2 := newQRDBBarrierClientServicer(&stubBarrierClient{claimBeginErr: want, claimCompleteErr: want})
	if _, err := s2.BarrierShareClaimBegin(ctx, seal.DomainUnseal, "so-1", ""); !errors.Is(err, want) {
		t.Fatalf("begin err: %v", err)
	}
	if _, err := s2.BarrierShareClaimComplete(ctx, seal.DomainUnseal, "so-1", "n", nil, ""); !errors.Is(err, want) {
		t.Fatalf("complete err: %v", err)
	}
}

func TestQRDBBarrierClientServicer_Quorum(t *testing.T) {
	ctx := context.Background()

	c := &stubBarrierClient{
		quorumBeginResp: &transport.QuorumChallenge{
			ChallengeID: "ch-1", Domain: string(seal.DomainUnseal), Op: string(seal.OpRekey), Username: "so-1", Factor: "piv",
		},
		quorumSubmitResp: &transport.QuorumOutcome{
			Domain: string(seal.DomainUnseal), Op: string(seal.OpRekey), Required: 2, Submitted: 2, Complete: true,
			Threshold: 2, TotalShares: 3, ShareCount: 3,
		},
	}
	s := newQRDBBarrierClientServicer(c)

	ch, err := s.BarrierQuorumBegin(ctx, &qrdbservice.QuorumBeginRequest{
		Domain: seal.DomainUnseal, Op: seal.OpRekey, Username: "so-1", Factor: "piv",
	})
	if err != nil {
		t.Fatalf("BarrierQuorumBegin: %v", err)
	}
	if ch.ChallengeID != "ch-1" || ch.Holder != "so-1" || ch.Domain != seal.DomainUnseal {
		t.Fatalf("challenge mapping wrong: %+v", ch)
	}
	if c.lastQuorumBegin.Username != "so-1" || c.lastQuorumBegin.Domain != string(seal.DomainUnseal) {
		t.Fatalf("begin request not propagated: %+v", c.lastQuorumBegin)
	}

	out, err := s.BarrierQuorumSubmit(ctx, &qrdbservice.QuorumSubmitRequest{
		Domain: seal.DomainUnseal, Op: seal.OpRekey, Username: "so-1", ChallengeID: "ch-1",
	})
	if err != nil {
		t.Fatalf("BarrierQuorumSubmit: %v", err)
	}
	if !out.Complete || out.Rekey == nil || out.Rekey.Threshold != 2 || out.RootToken != nil {
		t.Fatalf("outcome mapping wrong: %+v", out)
	}
	if c.lastQuorumSubmit.ChallengeID != "ch-1" {
		t.Fatalf("submit request not propagated: %+v", c.lastQuorumSubmit)
	}

	if _, err := s.BarrierQuorumBegin(ctx, nil); err == nil {
		t.Fatalf("nil begin request: expected an error")
	}
	if _, err := s.BarrierQuorumSubmit(ctx, nil); err == nil {
		t.Fatalf("nil submit request: expected an error")
	}

	want := errors.New("quorum fail")
	s2 := newQRDBBarrierClientServicer(&stubBarrierClient{quorumBeginErr: want, quorumSubmitErr: want})
	if _, err := s2.BarrierQuorumBegin(ctx, &qrdbservice.QuorumBeginRequest{}); !errors.Is(err, want) {
		t.Fatalf("begin err: %v", err)
	}
	if _, err := s2.BarrierQuorumSubmit(ctx, &qrdbservice.QuorumSubmitRequest{}); !errors.Is(err, want) {
		t.Fatalf("submit err: %v", err)
	}
}

func TestQRDBBarrierClientServicer_RekeyStartOfficerRevoke(t *testing.T) {
	ctx := context.Background()

	round := &transport.QuorumRound{Domain: string(seal.DomainUnseal), Op: string(seal.OpRekey), Required: 2, NewThreshold: 2}
	c := &stubBarrierClient{rekeyStartResp: round, officerRevokeResp: round}
	s := newQRDBBarrierClientServicer(c)

	got, err := s.BarrierRekeyStart(ctx, seal.DomainUnseal, 2, seal.FactorPolicy("any"), "so-pin")
	if err != nil {
		t.Fatalf("BarrierRekeyStart: %v", err)
	}
	if got.Required != 2 || got.NewThreshold != 2 || got.Domain != seal.DomainUnseal {
		t.Fatalf("round mapping wrong: %+v", got)
	}
	if c.lastRekeyStart.Threshold != 2 || c.lastRekeyStart.Policy != "any" || string(c.lastRekeyStart.SOPin) != "so-pin" {
		t.Fatalf("rekey start request not propagated: %+v", c.lastRekeyStart)
	}

	if _, err := s.BarrierOfficerRevoke(ctx, seal.DomainUnseal, "so-2", 2, "so-pin"); err != nil {
		t.Fatalf("BarrierOfficerRevoke: %v", err)
	}
	if c.lastOfficerRevoke.Username != "so-2" || c.lastOfficerRevoke.Threshold != 2 {
		t.Fatalf("revoke request not propagated: %+v", c.lastOfficerRevoke)
	}

	want := errors.New("round fail")
	s2 := newQRDBBarrierClientServicer(&stubBarrierClient{rekeyStartErr: want, officerRevokeErr: want})
	if _, err := s2.BarrierRekeyStart(ctx, seal.DomainUnseal, 1, "", ""); !errors.Is(err, want) {
		t.Fatalf("rekey start err: %v", err)
	}
	if _, err := s2.BarrierOfficerRevoke(ctx, seal.DomainUnseal, "x", 1, ""); !errors.Is(err, want) {
		t.Fatalf("revoke err: %v", err)
	}
}
