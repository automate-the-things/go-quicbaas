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

package apimodule

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// countingCryptoService counts, per method, the calls that reach the backend.
func countingCryptoService(calls map[string]int) *mocks.MockCryptoService {
	return &mocks.MockCryptoService{
		SignFunc: func(_ context.Context, req *service.SignRequest) (*service.SignResponse, error) {
			calls["Sign"]++
			return &service.SignResponse{KeyID: req.KeyID}, nil
		},
		VerifyFunc: func(_ context.Context, _ *service.VerifyRequest) (*service.VerifyResponse, error) {
			calls["Verify"]++
			return &service.VerifyResponse{Valid: true}, nil
		},
		GenerateHMACFunc: func(_ context.Context, _ *service.HMACRequest) (*service.HMACResponse, error) {
			calls["GenerateHMAC"]++
			return &service.HMACResponse{}, nil
		},
		VerifyHMACFunc: func(_ context.Context, _ *service.VerifyHMACRequest) (*service.VerifyHMACResponse, error) {
			calls["VerifyHMAC"]++
			return &service.VerifyHMACResponse{}, nil
		},
		RewrapFunc: func(_ context.Context, req *service.RewrapRequest) (*service.RewrapResponse, error) {
			calls["Rewrap"]++
			return &service.RewrapResponse{KeyID: req.KeyID}, nil
		},
		GenerateDataKeyFunc: func(_ context.Context, req *service.GenerateDataKeyRequest) (*service.GenerateDataKeyResponse, error) {
			calls["GenerateDataKey"]++
			return &service.GenerateDataKeyResponse{KeyID: req.KeyID}, nil
		},
		GenerateWrappedDataKeyFunc: func(_ context.Context, req *service.GenerateWrappedDataKeyRequest) (*service.GenerateWrappedDataKeyResponse, error) {
			calls["GenerateWrappedDataKey"]++
			return &service.GenerateWrappedDataKeyResponse{KeyID: req.KeyID}, nil
		},
	}
}

// nodeCrypto binds the module over a counting crypto backend and returns the
// Crypto server it mounts.
func nodeCrypto(t *testing.T, calls map[string]int) pb.CryptoServer {
	t.Helper()
	m, err := NewModule(func() service.QuicBaaS {
		return &mocks.MockQuicBaaS{MockCryptoService: countingCryptoService(calls)}
	}, testLogger(t))
	require.NoError(t, err)
	servers, err := m.bind()
	require.NoError(t, err)
	return servers.crypto
}

type cryptoPeerCase struct {
	name string
	call func(ctx context.Context, s pb.CryptoServer) error
	// tcpCode is the code a TCP peer gets: codes.OK for a method served to
	// it, the refusal code for one that stays local-only (HMAC).
	tcpCode codes.Code
}

func cryptoPeerCases() []cryptoPeerCase {
	msg := []byte("m")
	spec := &pb.KeySpec{KeySize: 256}
	return []cryptoPeerCase{
		{"Sign", func(ctx context.Context, s pb.CryptoServer) error {
			_, err := s.Sign(ctx, &pb.SignRequest{KeyId: "k1", Message: msg})
			return err
		}, codes.OK},
		{"Verify", func(ctx context.Context, s pb.CryptoServer) error {
			_, err := s.Verify(ctx, &pb.VerifyRequest{KeyId: "k1", Message: msg, Signature: msg})
			return err
		}, codes.OK},
		{"GenerateHMAC", func(ctx context.Context, s pb.CryptoServer) error {
			_, err := s.GenerateHMAC(ctx, &pb.HMACRequest{KeyId: "k1", Message: msg})
			return err
		}, codes.Unimplemented},
		{"VerifyHMAC", func(ctx context.Context, s pb.CryptoServer) error {
			_, err := s.VerifyHMAC(ctx, &pb.VerifyHMACRequest{KeyId: "k1", Message: msg, Hmac: msg})
			return err
		}, codes.Unimplemented},
		{"Rewrap", func(ctx context.Context, s pb.CryptoServer) error {
			_, err := s.Rewrap(ctx, &pb.RewrapRequest{KeyId: "k1", Ciphertext: msg})
			return err
		}, codes.OK},
		{"GenerateDataKey", func(ctx context.Context, s pb.CryptoServer) error {
			_, err := s.GenerateDataKey(ctx, &pb.GenerateDataKeyRequest{KeyId: "k1", KeySpec: spec, Context: []byte("aad")})
			return err
		}, codes.OK},
		{"GenerateWrappedDataKey", func(ctx context.Context, s pb.CryptoServer) error {
			_, err := s.GenerateWrappedDataKey(ctx, &pb.GenerateWrappedDataKeyRequest{KeyId: "k1", KeySpec: spec, Context: []byte("aad")})
			return err
		}, codes.OK},
	}
}

var (
	unixCryptoCtx = peer.NewContext(context.Background(), &peer.Peer{Addr: &net.UnixAddr{Name: "s", Net: "unix"}})
	tcpCryptoCtx  = peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4433}})
)

// TestModule_Crypto_UnixPeerServedEveryMethod: a Unix-socket peer is served
// every Crypto method the node withholds from TCP peers, as it was before
// Crypto was mounted for TCP.
func TestModule_Crypto_UnixPeerServedEveryMethod(t *testing.T) {
	for _, tc := range cryptoPeerCases() {
		t.Run(tc.name, func(t *testing.T) {
			calls := map[string]int{}
			require.NoError(t, tc.call(unixCryptoCtx, nodeCrypto(t, calls)))
			assert.Equal(t, 1, calls[tc.name])
		})
	}
}

// TestModule_Crypto_TCPPeerStillRefused: the same methods stay refused to a
// TCP peer and never reach the backend.
func TestModule_Crypto_TCPPeerStillRefused(t *testing.T) {
	refused := 0
	for _, tc := range cryptoPeerCases() {
		if tc.tcpCode == codes.OK {
			continue
		}
		refused++
		t.Run(tc.name, func(t *testing.T) {
			calls := map[string]int{}
			err := tc.call(tcpCryptoCtx, nodeCrypto(t, calls))
			assert.Equal(t, tc.tcpCode, status.Code(err), "got %v", err)
			assert.Zero(t, calls[tc.name])
		})
	}
	assert.Equal(t, 2, refused, "only GenerateHMAC and VerifyHMAC stay refused to TCP peers")
	t.Run("GenerateHMAC without peer", func(t *testing.T) {
		calls := map[string]int{}
		_, err := nodeCrypto(t, calls).GenerateHMAC(context.Background(), &pb.HMACRequest{KeyId: "k1", Message: []byte("m")})
		assert.Equal(t, codes.Unimplemented, status.Code(err), "got %v", err)
		assert.Zero(t, calls["GenerateHMAC"])
	})
}

func TestModule_Crypto_TCPPeerServedSignRewrapAndDataKeys(t *testing.T) {
	served := 0
	for _, tc := range cryptoPeerCases() {
		if tc.tcpCode != codes.OK {
			continue
		}
		served++
		t.Run(tc.name, func(t *testing.T) {
			calls := map[string]int{}
			require.NoError(t, tc.call(tcpCryptoCtx, nodeCrypto(t, calls)))
			assert.Equal(t, 1, calls[tc.name])
		})
	}
	assert.Equal(t, 5, served, "Sign, Verify, Rewrap, GenerateDataKey and GenerateWrappedDataKey are served to TCP peers")
}
