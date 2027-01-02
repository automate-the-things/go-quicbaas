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

package grpc

import (
	"bytes"
	"context"
	"reflect"
	"testing"
	"time"

	"google.golang.org/grpc"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	apigrpc "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	pkgerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	cryptoclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/crypto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// cryptoHandlerTransport routes the SDK crypto client through a cryptoHandler
// and applies typedError, as Transport.Request does. The embedded interface is
// nil: the client calls Request only.
type cryptoHandlerTransport struct {
	transport.Transport
	h *cryptoHandler
}

func (c cryptoHandlerTransport) Request(ctx context.Context, svc, method string, req interface{}) (interface{}, error) {
	resp, err := c.h.handleRequest(ctx, svc, method, req)
	return resp, typedError(err)
}

// newServedCryptoHandler serves the real Crypto gRPC server over svc and
// returns a handler connected to it.
func newServedCryptoHandler(t *testing.T, svc service.CryptoService) *cryptoHandler {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stderr"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	srv := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterCryptoServer(s, apigrpc.NewCryptoServer(svc, log))
	})
	h, err := newCryptoHandler(srv.dial(t))
	if err != nil {
		t.Fatalf("newCryptoHandler: %v", err)
	}
	return h
}

func TestCryptoHandler_EncryptBatch_RoundTrip(t *testing.T) {
	var got *service.EncryptBatchRequest
	h := newServedCryptoHandler(t, &mocks.MockCryptoService{
		EncryptBatchFunc: func(_ context.Context, req *service.EncryptBatchRequest) (*service.EncryptBatchResponse, error) {
			got = req
			return &service.EncryptBatchResponse{
				KeyID:      req.KeyID,
				KeyVersion: 3,
				Results: []service.BatchEncryptResult{
					{Ciphertext: []byte("sealed-0"), Nonce: []byte("nonce-0")},
					{Error: "item refused"},
					{Ciphertext: []byte("sealed-2"), Nonce: []byte("nonce-2")},
				},
				Timestamp: time.Unix(1700000000, 0),
			}, nil
		},
	})

	resp, err := cryptoclient.NewClient(cryptoHandlerTransport{h: h}).EncryptBatch(context.Background(), &cryptoclient.EncryptBatchRequest{
		KeyID: "key-1",
		Items: []cryptoclient.BatchEncryptItem{
			{Plaintext: []byte("p0"), Context: []byte("aad-0")},
			{Plaintext: []byte("p1")},
			{Plaintext: []byte("p2")},
		},
	})
	if err != nil {
		t.Fatalf("EncryptBatch: %v", err)
	}

	wantReq := &service.EncryptBatchRequest{KeyID: "key-1", Items: []service.BatchEncryptItem{
		{Plaintext: []byte("p0"), Context: []byte("aad-0")},
		{Plaintext: []byte("p1")},
		{Plaintext: []byte("p2")},
	}}
	if !reflect.DeepEqual(got, wantReq) {
		t.Errorf("server received %+v, want %+v", got, wantReq)
	}
	want := &cryptoclient.EncryptBatchResponse{KeyID: "key-1", KeyVersion: 3, Results: []cryptoclient.BatchEncryptResult{
		{Ciphertext: []byte("sealed-0"), Nonce: []byte("nonce-0")},
		{Error: "item refused"},
		{Ciphertext: []byte("sealed-2"), Nonce: []byte("nonce-2")},
	}}
	if !reflect.DeepEqual(resp, want) {
		t.Errorf("EncryptBatch = %+v, want %+v", resp, want)
	}
}

func TestCryptoHandler_DecryptBatch_RoundTrip(t *testing.T) {
	var got *service.DecryptBatchRequest
	h := newServedCryptoHandler(t, &mocks.MockCryptoService{
		DecryptBatchFunc: func(_ context.Context, req *service.DecryptBatchRequest) (*service.DecryptBatchResponse, error) {
			got = req
			return &service.DecryptBatchResponse{
				KeyID: req.KeyID,
				Results: []service.BatchDecryptResult{
					{Error: "item refused"},
					{Plaintext: []byte("p1")},
				},
				Timestamp: time.Unix(1700000000, 0),
			}, nil
		},
	})

	resp, err := cryptoclient.NewClient(cryptoHandlerTransport{h: h}).DecryptBatch(context.Background(), &cryptoclient.DecryptBatchRequest{
		KeyID: "key-1",
		Items: []cryptoclient.BatchDecryptItem{
			{Ciphertext: []byte("sealed-0"), Context: []byte("aad-0"), Nonce: []byte("nonce-0")},
			{Ciphertext: []byte("sealed-1")},
		},
	})
	if err != nil {
		t.Fatalf("DecryptBatch: %v", err)
	}

	wantReq := &service.DecryptBatchRequest{KeyID: "key-1", Items: []service.BatchDecryptItem{
		{Ciphertext: []byte("sealed-0"), Context: []byte("aad-0"), Nonce: []byte("nonce-0")},
		{Ciphertext: []byte("sealed-1")},
	}}
	if !reflect.DeepEqual(got, wantReq) {
		t.Errorf("server received %+v, want %+v", got, wantReq)
	}
	want := &cryptoclient.DecryptBatchResponse{KeyID: "key-1", Results: []cryptoclient.BatchDecryptResult{
		{Error: "item refused"},
		{Plaintext: []byte("p1")},
	}}
	if !reflect.DeepEqual(resp, want) {
		t.Errorf("DecryptBatch = %+v, want %+v", resp, want)
	}
}

func TestCryptoHandler_GenerateWrappedDataKey_RoundTrip(t *testing.T) {
	var got *service.GenerateWrappedDataKeyRequest
	h := newServedCryptoHandler(t, &mocks.MockCryptoService{
		GenerateWrappedDataKeyFunc: func(_ context.Context, req *service.GenerateWrappedDataKeyRequest) (*service.GenerateWrappedDataKeyResponse, error) {
			got = req
			return &service.GenerateWrappedDataKeyResponse{
				KeyID:          req.KeyID,
				CiphertextBlob: []byte("wrapped"),
				Timestamp:      time.Unix(1700000000, 0),
			}, nil
		},
	})

	// Without a key size the client names no key attributes; the server picks the
	// data key type.
	resp, err := cryptoclient.NewClient(cryptoHandlerTransport{h: h}).GenerateWrappedDataKey(context.Background(),
		&cryptoclient.GenerateWrappedDataKeyRequest{KeyID: "key-1", Context: []byte("aad")})
	if err != nil {
		t.Fatalf("GenerateWrappedDataKey: %v", err)
	}
	if resp.KeyID != "key-1" || !bytes.Equal(resp.CiphertextBlob, []byte("wrapped")) {
		t.Errorf("GenerateWrappedDataKey = %+v", resp)
	}
	if got.KeyID != "key-1" || !bytes.Equal(got.Context, []byte("aad")) {
		t.Errorf("server received %+v", got)
	}

	for _, alg := range []xkmssdk.SymmetricAlgorithm{
		xkmssdk.SymmetricAES128GCM,
		xkmssdk.SymmetricAES192GCM,
		xkmssdk.SymmetricAES256GCM,
		xkmssdk.SymmetricChaCha20Poly1305,
		xkmssdk.SymmetricXChaCha20Poly1305,
	} {
		t.Run(string(alg), func(t *testing.T) {
			raw, err := h.handleRequest(context.Background(), cryptoServicePrefix, "GenerateWrappedDataKey",
				&service.GenerateWrappedDataKeyRequest{
					KeyID:         "key-1",
					KeyAttributes: &xkmssdk.KeyAttributes{SymmetricAlgorithm: alg, Exportable: true},
				})
			if err != nil {
				t.Fatalf("GenerateWrappedDataKey: %v", err)
			}
			r, ok := raw.(*service.GenerateWrappedDataKeyResponse)
			if !ok {
				t.Fatalf("response type = %T", raw)
			}
			if !r.Timestamp.Equal(time.Unix(1700000000, 0)) {
				t.Errorf("Timestamp = %v", r.Timestamp)
			}
			if got.KeyAttributes.SymmetricAlgorithm != alg || !got.KeyAttributes.Exportable {
				t.Errorf("server received attributes %+v, want %s and exportable", got.KeyAttributes, alg)
			}
		})
	}

	t.Run("an algorithm the server does not know is refused", func(t *testing.T) {
		got = nil
		_, err := h.handleRequest(context.Background(), cryptoServicePrefix, "GenerateWrappedDataKey",
			&service.GenerateWrappedDataKeyRequest{
				KeyID:         "key-1",
				KeyAttributes: &xkmssdk.KeyAttributes{SymmetricAlgorithm: "des-cbc"},
			})
		if !errors.IsInvalidInput(err) {
			t.Errorf("error = %v, want invalid input", err)
		}
		if got != nil {
			t.Error("the request reached the server")
		}
	})
}

// TestCryptoHandler_GenerateWrappedDataKey_KeySizeReachesServer asks the public
// client for a 128-bit key and reads the algorithm the server was given.
func TestCryptoHandler_GenerateWrappedDataKey_KeySizeReachesServer(t *testing.T) {
	var got *service.GenerateWrappedDataKeyRequest
	h := newServedCryptoHandler(t, &mocks.MockCryptoService{
		GenerateWrappedDataKeyFunc: func(_ context.Context, req *service.GenerateWrappedDataKeyRequest) (*service.GenerateWrappedDataKeyResponse, error) {
			got = req
			return &service.GenerateWrappedDataKeyResponse{KeyID: req.KeyID, CiphertextBlob: []byte("wrapped")}, nil
		},
	})

	if _, err := cryptoclient.NewClient(cryptoHandlerTransport{h: h}).GenerateWrappedDataKey(context.Background(),
		&cryptoclient.GenerateWrappedDataKeyRequest{KeyID: "key-1", KeySize: 128}); err != nil {
		t.Fatalf("GenerateWrappedDataKey: %v", err)
	}
	if got == nil || got.KeyAttributes == nil {
		t.Fatalf("server received %+v, want key attributes", got)
	}
	if got.KeyAttributes.SymmetricAlgorithm != xkmssdk.SymmetricAES128GCM {
		t.Errorf("server received algorithm %q, want %q", got.KeyAttributes.SymmetricAlgorithm, xkmssdk.SymmetricAES128GCM)
	}
}

func TestCryptoHandler_BatchVerbs_Errors(t *testing.T) {
	denied := pkgerrors.New(pkgerrors.ErrForbidden, "crypto", "denied")
	h := newServedCryptoHandler(t, &mocks.MockCryptoService{
		EncryptBatchFunc: func(context.Context, *service.EncryptBatchRequest) (*service.EncryptBatchResponse, error) {
			return nil, denied
		},
		DecryptBatchFunc: func(context.Context, *service.DecryptBatchRequest) (*service.DecryptBatchResponse, error) {
			return nil, denied
		},
		GenerateWrappedDataKeyFunc: func(context.Context, *service.GenerateWrappedDataKeyRequest) (*service.GenerateWrappedDataKeyResponse, error) {
			return nil, denied
		},
	})
	tr := cryptoHandlerTransport{h: h}

	for method, req := range map[string]interface{}{
		"EncryptBatch":           &service.EncryptBatchRequest{KeyID: "k", Items: []service.BatchEncryptItem{{Plaintext: []byte("p")}}},
		"DecryptBatch":           &service.DecryptBatchRequest{KeyID: "k", Items: []service.BatchDecryptItem{{Ciphertext: []byte("c")}}},
		"GenerateWrappedDataKey": &service.GenerateWrappedDataKeyRequest{KeyID: "k"},
	} {
		t.Run(method, func(t *testing.T) {
			if _, err := tr.Request(context.Background(), cryptoServicePrefix, method, req); !errors.IsForbidden(err) {
				t.Errorf("refused call error = %v, want forbidden", err)
			}
			if _, err := tr.Request(context.Background(), cryptoServicePrefix, method, "wrong type"); !errors.IsInvalidInput(err) {
				t.Errorf("wrong request type error = %v, want invalid input", err)
			}
		})
	}
}

// TestCryptoHandler_BatchVerbs_NilRequest passes a nil pointer of the type each
// handler expects: the type check alone lets it through.
func TestCryptoHandler_BatchVerbs_NilRequest(t *testing.T) {
	h := newServedCryptoHandler(t, &mocks.MockCryptoService{})

	tests := []struct {
		method string
		req    interface{}
	}{
		{method: "EncryptBatch", req: (*service.EncryptBatchRequest)(nil)},
		{method: "DecryptBatch", req: (*service.DecryptBatchRequest)(nil)},
		{method: "GenerateWrappedDataKey", req: (*service.GenerateWrappedDataKeyRequest)(nil)},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			resp, err := h.handleRequest(context.Background(), cryptoServicePrefix, tt.method, tt.req)
			if !errors.IsInvalidInput(err) {
				t.Errorf("error = %v, want invalid input", err)
			}
			if resp != nil {
				t.Errorf("response = %+v, want none", resp)
			}
		})
	}
}
