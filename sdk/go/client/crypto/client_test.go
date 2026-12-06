// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC

package crypto

import (
	"context"
	stdcrypto "crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"reflect"
	"testing"

	svc "github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// mockTransport is a mock transport for testing.
type mockTransport struct {
	requestFn       func(ctx context.Context, service, method string, req interface{}) (interface{}, error)
	requestStreamFn func(ctx context.Context, service, method string, req interface{}) (transport.Stream, error)
}

func (m *mockTransport) Request(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
	if m.requestFn != nil {
		return m.requestFn(ctx, service, method, req)
	}
	return nil, nil
}

func (m *mockTransport) RequestStream(ctx context.Context, service, method string, req interface{}) (transport.Stream, error) {
	if m.requestStreamFn != nil {
		return m.requestStreamFn(ctx, service, method, req)
	}
	return nil, nil
}

func (m *mockTransport) Conn() interface{} {
	return nil
}

func (m *mockTransport) Close() error {
	return nil
}

func (m *mockTransport) Healthy() bool {
	return true
}

func TestNewClient(t *testing.T) {
	t.Run("with valid transport", func(t *testing.T) {
		client := NewClient(&mockTransport{})
		if client == nil {
			t.Error("expected non-nil client")
		}
	})

	t.Run("with nil transport", func(t *testing.T) {
		client := NewClient(nil)
		if client != nil {
			t.Error("expected nil client for nil transport")
		}
	})
}

func TestClient_Encrypt_Validation(t *testing.T) {
	mockT := &mockTransport{
		requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			return &EncryptResponse{Ciphertext: []byte("encrypted"), KeyVersion: 1}, nil
		},
	}
	client := NewClient(mockT)
	ctx := context.Background()

	tests := []struct {
		name    string
		req     *EncryptRequest
		wantErr bool
	}{
		{
			name:    "nil request",
			req:     nil,
			wantErr: true,
		},
		{
			name:    "empty key ID",
			req:     &EncryptRequest{Plaintext: []byte("data")},
			wantErr: true,
		},
		{
			name:    "empty plaintext",
			req:     &EncryptRequest{KeyID: "key-1"},
			wantErr: true,
		},
		{
			name:    "valid request",
			req:     &EncryptRequest{KeyID: "key-1", Plaintext: []byte("data")},
			wantErr: false,
		},
		{
			name:    "valid with context",
			req:     &EncryptRequest{KeyID: "key-1", Plaintext: []byte("data"), Context: []byte("aad")},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := client.Encrypt(ctx, tt.req)
			if (err != nil) != tt.wantErr {
				t.Errorf("Encrypt() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && err != nil {
				if !errors.IsInvalidInput(err) {
					t.Errorf("expected InvalidInput error, got %v", err)
				}
			}
		})
	}
}

func TestClient_Encrypt(t *testing.T) {
	tests := []struct {
		name      string
		ctx       context.Context
		transport *mockTransport
		wantErr   bool
		errCode   errors.ErrorCode
	}{
		{
			name: "successful encrypt",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					if service != serviceName {
						t.Errorf("expected service %q, got %q", serviceName, service)
					}
					if method != "Encrypt" {
						t.Errorf("expected method %q, got %q", "Encrypt", method)
					}
					return &EncryptResponse{Ciphertext: []byte("encrypted-data"), KeyVersion: 1}, nil
				},
			},
			wantErr: false,
		},
		{
			name:      "nil context",
			ctx:       nil,
			transport: &mockTransport{},
			wantErr:   true,
			errCode:   errors.CodeInvalidInput,
		},
		{
			name: "nil response",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return nil, nil
				},
			},
			wantErr: true,
			errCode: errors.CodeInternal,
		},
		{
			name: "invalid response type",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return "invalid", nil
				},
			},
			wantErr: true,
			errCode: errors.CodeInternal,
		},
		{
			name: "transport error",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return nil, errors.NewUnavailable("test", "server down")
				},
			},
			wantErr: true,
			errCode: errors.CodeUnavailable,
		},
	}

	validReq := &EncryptRequest{KeyID: "key-1", Plaintext: []byte("data")}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient(tt.transport)
			resp, err := client.Encrypt(tt.ctx, validReq)
			if (err != nil) != tt.wantErr {
				t.Errorf("Encrypt() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && err != nil {
				if errors.Code(err) != tt.errCode {
					t.Errorf("expected error code %v, got %v", tt.errCode, errors.Code(err))
				}
			}
			if !tt.wantErr && resp == nil {
				t.Error("expected non-nil response")
			}
		})
	}
}

func TestClient_Decrypt_Validation(t *testing.T) {
	mockT := &mockTransport{
		requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			return &DecryptResponse{Plaintext: []byte("decrypted")}, nil
		},
	}
	client := NewClient(mockT)
	ctx := context.Background()

	tests := []struct {
		name    string
		req     *DecryptRequest
		wantErr bool
	}{
		{
			name:    "nil request",
			req:     nil,
			wantErr: true,
		},
		{
			name:    "empty key ID",
			req:     &DecryptRequest{Ciphertext: []byte("encrypted")},
			wantErr: true,
		},
		{
			name:    "empty ciphertext",
			req:     &DecryptRequest{KeyID: "key-1"},
			wantErr: true,
		},
		{
			name:    "valid request",
			req:     &DecryptRequest{KeyID: "key-1", Ciphertext: []byte("encrypted")},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := client.Decrypt(ctx, tt.req)
			if (err != nil) != tt.wantErr {
				t.Errorf("Decrypt() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestClient_Decrypt(t *testing.T) {
	tests := []struct {
		name      string
		ctx       context.Context
		transport *mockTransport
		wantErr   bool
		errCode   errors.ErrorCode
	}{
		{
			name: "successful decrypt",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					if method != "Decrypt" {
						t.Errorf("expected method %q, got %q", "Decrypt", method)
					}
					return &DecryptResponse{Plaintext: []byte("decrypted-data")}, nil
				},
			},
			wantErr: false,
		},
		{
			name:      "nil context",
			ctx:       nil,
			transport: &mockTransport{},
			wantErr:   true,
			errCode:   errors.CodeInvalidInput,
		},
		{
			name: "nil response",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return nil, nil
				},
			},
			wantErr: true,
			errCode: errors.CodeInternal,
		},
		{
			name: "invalid response type",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return "invalid", nil
				},
			},
			wantErr: true,
			errCode: errors.CodeInternal,
		},
		{
			name: "transport error",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return nil, errors.NewUnavailable("test", "server down")
				},
			},
			wantErr: true,
			errCode: errors.CodeUnavailable,
		},
	}

	validReq := &DecryptRequest{KeyID: "key-1", Ciphertext: []byte("encrypted")}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient(tt.transport)
			resp, err := client.Decrypt(tt.ctx, validReq)
			if (err != nil) != tt.wantErr {
				t.Errorf("Decrypt() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && err != nil {
				if errors.Code(err) != tt.errCode {
					t.Errorf("expected error code %v, got %v", tt.errCode, errors.Code(err))
				}
			}
			if !tt.wantErr && resp == nil {
				t.Error("expected non-nil response")
			}
		})
	}
}

func TestClient_Sign_Validation(t *testing.T) {
	mockT := &mockTransport{
		requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			return &SignResponse{Signature: []byte("signature"), KeyVersion: 1}, nil
		},
	}
	client := NewClient(mockT)
	ctx := context.Background()

	tests := []struct {
		name    string
		req     *SignRequest
		wantErr bool
	}{
		{
			name:    "nil request",
			req:     nil,
			wantErr: true,
		},
		{
			name:    "empty key ID",
			req:     &SignRequest{Data: []byte("data"), HashAlg: HashSHA256},
			wantErr: true,
		},
		{
			name:    "empty data",
			req:     &SignRequest{KeyID: "key-1", HashAlg: HashSHA256},
			wantErr: true,
		},
		{
			name:    "invalid hash algorithm",
			req:     &SignRequest{KeyID: "key-1", Data: []byte("data"), HashAlg: HashAlgorithm(99)},
			wantErr: true,
		},
		{
			name:    "valid request SHA256",
			req:     &SignRequest{KeyID: "key-1", Data: []byte("data"), HashAlg: HashSHA256},
			wantErr: false,
		},
		{
			name:    "valid request SHA384",
			req:     &SignRequest{KeyID: "key-1", Data: []byte("data"), HashAlg: HashSHA384},
			wantErr: false,
		},
		{
			name:    "valid request SHA512",
			req:     &SignRequest{KeyID: "key-1", Data: []byte("data"), HashAlg: HashSHA512},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := client.Sign(ctx, tt.req)
			if (err != nil) != tt.wantErr {
				t.Errorf("Sign() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestClient_Sign(t *testing.T) {
	tests := []struct {
		name      string
		ctx       context.Context
		transport *mockTransport
		wantErr   bool
		errCode   errors.ErrorCode
	}{
		{
			name: "successful sign",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					if method != "Sign" {
						t.Errorf("expected method %q, got %q", "Sign", method)
					}
					return &SignResponse{Signature: []byte("sig"), KeyVersion: 1}, nil
				},
			},
			wantErr: false,
		},
		{
			name:      "nil context",
			ctx:       nil,
			transport: &mockTransport{},
			wantErr:   true,
			errCode:   errors.CodeInvalidInput,
		},
		{
			name: "nil response",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return nil, nil
				},
			},
			wantErr: true,
			errCode: errors.CodeInternal,
		},
		{
			name: "invalid response type",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return "invalid", nil
				},
			},
			wantErr: true,
			errCode: errors.CodeInternal,
		},
		{
			name: "transport error",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return nil, errors.NewUnavailable("test", "server down")
				},
			},
			wantErr: true,
			errCode: errors.CodeUnavailable,
		},
	}

	validReq := &SignRequest{KeyID: "key-1", Data: []byte("data"), HashAlg: HashSHA256}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient(tt.transport)
			resp, err := client.Sign(tt.ctx, validReq)
			if (err != nil) != tt.wantErr {
				t.Errorf("Sign() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && err != nil {
				if errors.Code(err) != tt.errCode {
					t.Errorf("expected error code %v, got %v", tt.errCode, errors.Code(err))
				}
			}
			if !tt.wantErr && resp == nil {
				t.Error("expected non-nil response")
			}
		})
	}
}

func TestClient_Sign_PSSFields(t *testing.T) {
	tests := []struct {
		name     string
		req      *SignRequest
		wantPad  svc.SignaturePadding
		wantSalt int
		wantMGF1 svc.HashAlgorithm
	}{
		{
			name:     "PSS with salt and MGF1",
			req:      &SignRequest{KeyID: "k", Data: []byte("d"), HashAlg: HashSHA384, Padding: svc.SignaturePaddingPSS, PSSSaltLength: 48, MGF1Hash: ptrHashAlg(HashSHA384)},
			wantPad:  svc.SignaturePaddingPSS,
			wantSalt: 48,
			wantMGF1: svc.HashAlgSHA384,
		},
		{
			name: "defaults stay empty",
			req:  &SignRequest{KeyID: "k", Data: []byte("d"), HashAlg: HashSHA256},
		},
	}

	key := pssTestKey(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var captured *svc.SignRequest
			mockT := &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					if service == "quicbaas.KMS" && method == "GetPublicKey" {
						return pssPublicKeyReply(t, key, 1), nil
					}
					r, ok := req.(*svc.SignRequest)
					if !ok {
						t.Fatalf("expected *service.SignRequest, got %T", req)
					}
					captured = r
					sig := []byte("sig")
					if r.Padding == svc.SignaturePaddingPSS {
						sig = pssSign(t, key, r.HashAlgorithm, r.Message)
					}
					return &SignResponse{Signature: sig, KeyVersion: 1}, nil
				},
			}
			if _, err := NewClient(mockT).Sign(context.Background(), tc.req); err != nil {
				t.Fatalf("Sign: %v", err)
			}
			if captured == nil {
				t.Fatal("transport request was not captured")
			}
			if captured.Padding != tc.wantPad {
				t.Errorf("Padding = %q, want %q", captured.Padding, tc.wantPad)
			}
			if captured.PSSSaltLength != tc.wantSalt {
				t.Errorf("PSSSaltLength = %d, want %d", captured.PSSSaltLength, tc.wantSalt)
			}
			if captured.MGF1Hash != tc.wantMGF1 {
				t.Errorf("MGF1Hash = %q, want %q", captured.MGF1Hash, tc.wantMGF1)
			}
		})
	}
}

// pssTestKey returns a fresh RSA key for the PSS reply checks.
func pssTestKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return key
}

// pssPublicKeyReply is the KMS GetPublicKey answer carrying key's public half.
func pssPublicKeyReply(t *testing.T, key *rsa.PrivateKey, version int) *svc.GetPublicKeyResponse {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	return &svc.GetPublicKeyResponse{KeyID: "k", PublicKey: der, Version: uint64(version)}
}

func pssTestHash(t *testing.T, alg svc.HashAlgorithm) stdcrypto.Hash {
	t.Helper()
	switch alg {
	case "", svc.HashAlgSHA256:
		return stdcrypto.SHA256
	case svc.HashAlgSHA384:
		return stdcrypto.SHA384
	case svc.HashAlgSHA512:
		return stdcrypto.SHA512
	}
	t.Fatalf("unsupported hash %q", alg)
	return 0
}

func pssDigest(t *testing.T, alg svc.HashAlgorithm, msg []byte) (stdcrypto.Hash, []byte) {
	t.Helper()
	h := pssTestHash(t, alg)
	hasher := h.New()
	hasher.Write(msg)
	return h, hasher.Sum(nil)
}

// pssSign signs msg with key as RSA-PSS, as an honest server would.
func pssSign(t *testing.T, key *rsa.PrivateKey, alg svc.HashAlgorithm, msg []byte) []byte {
	t.Helper()
	h, digest := pssDigest(t, alg, msg)
	sig, err := rsa.SignPSS(rand.Reader, key, h, digest, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	if err != nil {
		t.Fatalf("SignPSS: %v", err)
	}
	return sig
}

// requestedKeyVersion reads the Version field of the KMS client's
// GetPublicKey request.
func requestedKeyVersion(t *testing.T, req interface{}) int {
	t.Helper()
	v := reflect.Indirect(reflect.ValueOf(req)).FieldByName("Version")
	if !v.IsValid() {
		t.Fatalf("GetPublicKey request %T has no Version", req)
	}
	return int(v.Int())
}

func TestClient_Sign_PSSRefusesV15Signature(t *testing.T) {
	key := pssTestKey(t)
	mockT := &mockTransport{
		requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			if service == "quicbaas.KMS" && method == "GetPublicKey" {
				return pssPublicKeyReply(t, key, 1), nil
			}
			r := req.(*svc.SignRequest)
			h, digest := pssDigest(t, r.HashAlgorithm, r.Message)
			sig, err := rsa.SignPKCS1v15(rand.Reader, key, h, digest)
			if err != nil {
				t.Fatalf("SignPKCS1v15: %v", err)
			}
			return &SignResponse{Signature: sig, KeyVersion: 1}, nil
		},
	}
	resp, err := NewClient(mockT).Sign(context.Background(), &SignRequest{
		KeyID: "k", Data: []byte("payload"), HashAlg: HashSHA256, Padding: svc.SignaturePaddingPSS,
	})
	if err == nil {
		t.Fatal("Sign accepted a PKCS#1 v1.5 signature for a PSS request")
	}
	if resp != nil {
		t.Fatalf("Sign returned %+v with the error", resp)
	}
	if !errors.IsServerError(err) {
		t.Errorf("expected a server error, got %v", err)
	}
}

func TestClient_Sign_PSSVerifiedAtReportedVersion(t *testing.T) {
	v1 := pssTestKey(t)
	v2 := pssTestKey(t)
	var fetched []int
	mockT := &mockTransport{
		requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			if service == "quicbaas.KMS" && method == "GetPublicKey" {
				version := requestedKeyVersion(t, req)
				fetched = append(fetched, version)
				if version == 2 {
					return pssPublicKeyReply(t, v2, 2), nil
				}
				// The current-version (or version-1) key does not match
				// the signature: verifying against it must fail.
				return pssPublicKeyReply(t, v1, 1), nil
			}
			r := req.(*svc.SignRequest)
			return &SignResponse{Signature: pssSign(t, v2, r.HashAlgorithm, r.Message), KeyVersion: 2}, nil
		},
	}
	resp, err := NewClient(mockT).Sign(context.Background(), &SignRequest{
		KeyID: "k", Data: []byte("payload"), HashAlg: HashSHA512, Padding: svc.SignaturePaddingPSS,
	})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if resp == nil || resp.KeyVersion != 2 || len(resp.Signature) == 0 {
		t.Fatalf("unexpected response %+v", resp)
	}
	if len(fetched) != 1 || fetched[0] != 2 {
		t.Fatalf("public key fetched for versions %v, want [2]", fetched)
	}

	// The same signature does not verify under the version-1 key.
	h, digest := pssDigest(t, svc.HashAlgSHA512, []byte("payload"))
	if err := rsa.VerifyPSS(&v1.PublicKey, h, digest, resp.Signature, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthAuto}); err == nil {
		t.Fatal("the version-2 signature verified under the version-1 key")
	}
}

// TestClient_Sign_PSSRefusesWrongSaltLength: a PSS reply whose salt length
// differs from the requested one is refused, even though it verifies with an
// auto salt length.
func TestClient_Sign_PSSRefusesWrongSaltLength(t *testing.T) {
	key := pssTestKey(t)
	mockT := &mockTransport{
		requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			if service == "quicbaas.KMS" && method == "GetPublicKey" {
				return pssPublicKeyReply(t, key, 1), nil
			}
			r := req.(*svc.SignRequest)
			h, digest := pssDigest(t, r.HashAlgorithm, r.Message)
			sig, err := rsa.SignPSS(rand.Reader, key, h, digest, &rsa.PSSOptions{SaltLength: 32})
			if err != nil {
				t.Fatalf("SignPSS: %v", err)
			}
			return &SignResponse{Signature: sig, KeyVersion: 1}, nil
		},
	}
	resp, err := NewClient(mockT).Sign(context.Background(), &SignRequest{
		KeyID: "k", Data: []byte("payload"), HashAlg: HashSHA256, Padding: svc.SignaturePaddingPSS, PSSSaltLength: 20,
	})
	if err == nil {
		t.Fatalf("Sign accepted a 32-byte salt for a 20-byte request: %+v", resp)
	}
}

// TestClient_Sign_MapResponse proves Sign decodes the generic map the MCP
// transport returns, with the signature base64-encoded.
func TestClient_Sign_MapResponse(t *testing.T) {
	mockT := &mockTransport{
		requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			return map[string]interface{}{
				"key_id":         "k",
				"key_version":    float64(2),
				"signature":      base64.StdEncoding.EncodeToString([]byte("map-sig")),
				"hash_algorithm": "SHA256",
			}, nil
		},
	}
	resp, err := NewClient(mockT).Sign(context.Background(), &SignRequest{KeyID: "k", Data: []byte("d"), HashAlg: HashSHA256})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if string(resp.Signature) != "map-sig" {
		t.Errorf("Signature = %q, want %q", resp.Signature, "map-sig")
	}
	if resp.KeyVersion != 2 {
		t.Errorf("KeyVersion = %d, want 2", resp.KeyVersion)
	}
}

// A response without a signature is an error, never an empty signature.
func TestClient_Sign_RefusesEmptySignature(t *testing.T) {
	responses := map[string]interface{}{
		"map without signature":    map[string]interface{}{"key_id": "k", "key_version": float64(1)},
		"map with nil signature":   map[string]interface{}{"key_id": "k", "signature": nil},
		"map with empty signature": map[string]interface{}{"key_id": "k", "signature": ""},
		"SDK response":             &SignResponse{KeyVersion: 1},
	}
	for name, reply := range responses {
		t.Run(name, func(t *testing.T) {
			mockT := &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return reply, nil
				},
			}
			resp, err := NewClient(mockT).Sign(context.Background(), &SignRequest{KeyID: "k", Data: []byte("d"), HashAlg: HashSHA256})
			if err == nil {
				t.Fatalf("Sign: no error, response %+v", resp)
			}
			if resp != nil {
				t.Errorf("response = %+v, want nil", resp)
			}
		})
	}
}

func TestClient_Sign_RejectsUnknownMGF1Hash(t *testing.T) {
	calls := 0
	key := pssTestKey(t)
	mockT := &mockTransport{
		requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			if service == "quicbaas.KMS" && method == "GetPublicKey" {
				return pssPublicKeyReply(t, key, 1), nil
			}
			calls++
			r := req.(*svc.SignRequest)
			return &SignResponse{Signature: pssSign(t, key, r.HashAlgorithm, r.Message), KeyVersion: 1}, nil
		},
	}
	client := NewClient(mockT)

	_, err := client.Sign(context.Background(), &SignRequest{
		KeyID:    "k",
		Data:     []byte("d"),
		HashAlg:  HashSHA256,
		Padding:  svc.SignaturePaddingPSS,
		MGF1Hash: ptrHashAlg(HashAlgorithm(999)),
	})
	if err == nil {
		t.Fatal("expected an error for an unknown MGF1 hash")
	}
	if !errors.IsInvalidInput(err) {
		t.Errorf("expected an invalid-input error, got %v", err)
	}
	if calls != 0 {
		t.Errorf("transport called %d times, want 0", calls)
	}

	if _, err := client.Sign(context.Background(), &SignRequest{
		KeyID:    "k",
		Data:     []byte("d"),
		HashAlg:  HashSHA256,
		Padding:  svc.SignaturePaddingPSS,
		MGF1Hash: ptrHashAlg(HashSHA384),
	}); err != nil {
		t.Fatalf("Sign with MGF1 SHA-384: %v", err)
	}
	if calls != 1 {
		t.Errorf("transport called %d times, want 1", calls)
	}
}

func ptrHashAlg(h HashAlgorithm) *HashAlgorithm { return &h }

func TestClient_Verify_Validation(t *testing.T) {
	mockT := &mockTransport{
		requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			return &VerifyResponse{Valid: true}, nil
		},
	}
	client := NewClient(mockT)
	ctx := context.Background()

	tests := []struct {
		name    string
		req     *VerifyRequest
		wantErr bool
	}{
		{
			name:    "nil request",
			req:     nil,
			wantErr: true,
		},
		{
			name:    "empty key ID",
			req:     &VerifyRequest{Data: []byte("data"), Signature: []byte("sig"), HashAlg: HashSHA256},
			wantErr: true,
		},
		{
			name:    "empty data",
			req:     &VerifyRequest{KeyID: "key-1", Signature: []byte("sig"), HashAlg: HashSHA256},
			wantErr: true,
		},
		{
			name:    "empty signature",
			req:     &VerifyRequest{KeyID: "key-1", Data: []byte("data"), HashAlg: HashSHA256},
			wantErr: true,
		},
		{
			name:    "invalid hash algorithm",
			req:     &VerifyRequest{KeyID: "key-1", Data: []byte("data"), Signature: []byte("sig"), HashAlg: HashAlgorithm(99)},
			wantErr: true,
		},
		{
			name:    "valid request",
			req:     &VerifyRequest{KeyID: "key-1", Data: []byte("data"), Signature: []byte("sig"), HashAlg: HashSHA256},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := client.Verify(ctx, tt.req)
			if (err != nil) != tt.wantErr {
				t.Errorf("Verify() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestClient_Verify(t *testing.T) {
	tests := []struct {
		name      string
		ctx       context.Context
		transport *mockTransport
		wantErr   bool
		errCode   errors.ErrorCode
		valid     bool
	}{
		{
			name: "valid signature",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					if method != "Verify" {
						t.Errorf("expected method %q, got %q", "Verify", method)
					}
					return &VerifyResponse{Valid: true}, nil
				},
			},
			wantErr: false,
			valid:   true,
		},
		{
			name: "invalid signature",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return &VerifyResponse{Valid: false}, nil
				},
			},
			wantErr: false,
			valid:   false,
		},
		{
			name:      "nil context",
			ctx:       nil,
			transport: &mockTransport{},
			wantErr:   true,
			errCode:   errors.CodeInvalidInput,
		},
		{
			name: "nil response",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return nil, nil
				},
			},
			wantErr: true,
			errCode: errors.CodeInternal,
		},
		{
			name: "invalid response type",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return "invalid", nil
				},
			},
			wantErr: true,
			errCode: errors.CodeInternal,
		},
		{
			name: "transport error",
			ctx:  context.Background(),
			transport: &mockTransport{
				requestFn: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
					return nil, errors.NewUnavailable("test", "server down")
				},
			},
			wantErr: true,
			errCode: errors.CodeUnavailable,
		},
	}

	validReq := &VerifyRequest{KeyID: "key-1", Data: []byte("data"), Signature: []byte("sig"), HashAlg: HashSHA256}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient(tt.transport)
			resp, err := client.Verify(tt.ctx, validReq)
			if (err != nil) != tt.wantErr {
				t.Errorf("Verify() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && err != nil {
				if errors.Code(err) != tt.errCode {
					t.Errorf("expected error code %v, got %v", tt.errCode, errors.Code(err))
				}
			}
			if !tt.wantErr && resp.Valid != tt.valid {
				t.Errorf("expected Valid=%v, got %v", tt.valid, resp.Valid)
			}
		})
	}
}

func TestHashAlgorithm_String(t *testing.T) {
	tests := []struct {
		alg      HashAlgorithm
		expected string
	}{
		{HashSHA256, "SHA-256"},
		{HashSHA384, "SHA-384"},
		{HashSHA512, "SHA-512"},
		{HashAlgorithm(99), "UNKNOWN"},
	}

	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			if got := tt.alg.String(); got != tt.expected {
				t.Errorf("String() = %q, expected %q", got, tt.expected)
			}
		})
	}
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	plaintext := []byte("sensitive data to encrypt")
	ciphertext := []byte("encrypted-ciphertext")

	mockT := &mockTransport{
		requestFn: func(ctx context.Context, svcName, method string, req interface{}) (interface{}, error) {
			switch method {
			case "Encrypt":
				encReq := req.(*svc.EncryptRequest)
				if string(encReq.Plaintext) != string(plaintext) {
					t.Errorf("expected plaintext %q, got %q", plaintext, encReq.Plaintext)
				}
				return &svc.EncryptResponse{Ciphertext: ciphertext, KeyVersion: 1}, nil
			case "Decrypt":
				decReq := req.(*svc.DecryptRequest)
				if string(decReq.Ciphertext) != string(ciphertext) {
					t.Errorf("expected ciphertext %q, got %q", ciphertext, decReq.Ciphertext)
				}
				return &svc.DecryptResponse{Plaintext: plaintext}, nil
			}
			return nil, nil
		},
	}

	client := NewClient(mockT)
	ctx := context.Background()

	// Encrypt
	encResp, err := client.Encrypt(ctx, &EncryptRequest{
		KeyID:     "test-key",
		Plaintext: plaintext,
	})
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}

	// Decrypt
	decResp, err := client.Decrypt(ctx, &DecryptRequest{
		KeyID:      "test-key",
		Ciphertext: encResp.Ciphertext,
	})
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}

	if string(decResp.Plaintext) != string(plaintext) {
		t.Errorf("roundtrip failed: expected %q, got %q", plaintext, decResp.Plaintext)
	}
}
