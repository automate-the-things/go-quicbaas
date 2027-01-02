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
	"context"
	"strings"
	"time"

	"google.golang.org/grpc"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	apigrpc "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// cryptoServicePrefix is the gRPC-style service identifier the SDK crypto
// client routes through. The server exposes it as the Crypto proto service.
const cryptoServicePrefix = "quicbaas.Crypto"

// isCryptoService reports whether svc targets the quicbaas.Crypto surface. The
// crypto SDK client already converts its inputs to the canonical service.*
// request types before calling the transport, but those still do not implement
// proto.Message, so they must be relayed through the generated Crypto proto
// service rather than the untyped conn.Invoke path.
func isCryptoService(svc string) bool {
	return strings.HasPrefix(svc, cryptoServicePrefix)
}

// cryptoHandler relays the crypto SDK client's canonical service.* requests to
// the generated Crypto proto service. It delegates the struct<->protobuf
// conversion and RPC to the pkg/api/grpc Client, which wraps the transport's
// existing connection via NewClientWithConn so no second connection is dialed
// and no conversion logic is forked.
type cryptoHandler struct {
	conn   *grpc.ClientConn
	client *apigrpc.Client
}

// newCryptoHandler creates a new crypto handler bound to conn.
func newCryptoHandler(conn *grpc.ClientConn) (*cryptoHandler, error) {
	client, err := apigrpc.NewClientWithConn(conn)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "grpc.newCryptoHandler",
			"failed to wrap connection")
	}
	return &cryptoHandler{conn: conn, client: client}, nil
}

// cryptoHandlerFunc handles a single crypto method.
type cryptoHandlerFunc func(h *cryptoHandler, ctx context.Context, req interface{}) (interface{}, error)

// cryptoHandlerMap maps method names to handler functions for O(1) dispatch.
// It holds every verb of the crypto SDK client. An unknown verb returns a clear
// unimplemented error rather than falling through to the untyped conn.Invoke
// path.
var cryptoHandlerMap = map[string]cryptoHandlerFunc{
	"Encrypt":         (*cryptoHandler).handleEncrypt,
	"Decrypt":         (*cryptoHandler).handleDecrypt,
	"Sign":            (*cryptoHandler).handleSign,
	"Verify":          (*cryptoHandler).handleVerify,
	"Rewrap":          (*cryptoHandler).handleRewrap,
	"GenerateDataKey": (*cryptoHandler).handleGenerateDataKey,
	"GenerateHMAC":    (*cryptoHandler).handleGenerateHMAC,
	"VerifyHMAC":      (*cryptoHandler).handleVerifyHMAC,
	"GenerateRandom":  (*cryptoHandler).handleGenerateRandom,
	"Hash":            (*cryptoHandler).handleHash,

	"EncryptBatch":           (*cryptoHandler).handleEncryptBatch,
	"DecryptBatch":           (*cryptoHandler).handleDecryptBatch,
	"GenerateWrappedDataKey": (*cryptoHandler).handleGenerateWrappedDataKey,
}

// handleRequest routes a crypto request to the appropriate handler based on the
// method name.
func (h *cryptoHandler) handleRequest(ctx context.Context, _ string, method string, req interface{}) (interface{}, error) {
	handler, ok := cryptoHandlerMap[method]
	if !ok {
		return nil, errors.NewUnimplemented("cryptoHandler.handleRequest",
			"method not exposed by Crypto gRPC proto: "+method+
				" (use the REST transport for this verb)")
	}
	return handler(h, ctx, req)
}

func (h *cryptoHandler) handleEncrypt(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.EncryptRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleEncrypt",
			"invalid request type, expected *service.EncryptRequest")
	}
	return h.client.KMSEncrypt(ctx, r)
}

func (h *cryptoHandler) handleDecrypt(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.DecryptRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleDecrypt",
			"invalid request type, expected *service.DecryptRequest")
	}
	return h.client.KMSDecrypt(ctx, r)
}

func (h *cryptoHandler) handleSign(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.SignRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleSign",
			"invalid request type, expected *service.SignRequest")
	}
	return h.client.KMSSign(ctx, r)
}

func (h *cryptoHandler) handleVerify(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.VerifyRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleVerify",
			"invalid request type, expected *service.VerifyRequest")
	}
	return h.client.KMSVerify(ctx, r)
}

func (h *cryptoHandler) handleRewrap(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.RewrapRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleRewrap",
			"invalid request type, expected *service.RewrapRequest")
	}
	return h.client.KMSRewrap(ctx, r)
}

func (h *cryptoHandler) handleGenerateDataKey(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.GenerateDataKeyRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleGenerateDataKey",
			"invalid request type, expected *service.GenerateDataKeyRequest")
	}
	return h.client.KMSGenerateDataKey(ctx, r)
}

func (h *cryptoHandler) handleGenerateHMAC(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.HMACRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleGenerateHMAC",
			"invalid request type, expected *service.HMACRequest")
	}
	return h.client.KMSGenerateHMAC(ctx, r)
}

func (h *cryptoHandler) handleVerifyHMAC(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.VerifyHMACRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleVerifyHMAC",
			"invalid request type, expected *service.VerifyHMACRequest")
	}
	return h.client.KMSVerifyHMAC(ctx, r)
}

func (h *cryptoHandler) handleGenerateRandom(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.GenerateRandomRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleGenerateRandom",
			"invalid request type, expected *service.GenerateRandomRequest")
	}
	return h.client.KMSGenerateRandom(ctx, r)
}

func (h *cryptoHandler) handleHash(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.HashRequest)
	if !ok {
		return nil, errors.NewInvalidInput("cryptoHandler.handleHash",
			"invalid request type, expected *service.HashRequest")
	}
	return h.client.KMSHash(ctx, r)
}

// handleEncryptBatch encrypts several items under one key. An item that fails
// carries its error in its own result; the other items keep theirs.
func (h *cryptoHandler) handleEncryptBatch(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.EncryptBatchRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("cryptoHandler.handleEncryptBatch",
			"invalid request type, expected *service.EncryptBatchRequest")
	}
	items := make([]*pb.BatchEncryptItem, len(r.Items))
	for i, item := range r.Items {
		items[i] = &pb.BatchEncryptItem{Plaintext: item.Plaintext, Context: item.Context}
	}
	resp, err := pb.NewCryptoClient(h.conn).EncryptBatch(ctx, &pb.EncryptBatchRequest{KeyId: r.KeyID, Items: items})
	if err != nil {
		return nil, err
	}
	results := make([]service.BatchEncryptResult, len(resp.GetResults()))
	for i, res := range resp.GetResults() {
		results[i] = service.BatchEncryptResult{
			Ciphertext: res.GetCiphertext(),
			Nonce:      res.GetNonce(),
			Error:      res.GetError(),
		}
	}
	return &service.EncryptBatchResponse{
		KeyID:      resp.GetKeyId(),
		KeyVersion: resp.GetKeyVersion(),
		Results:    results,
		Timestamp:  time.Unix(resp.GetTimestamp(), 0),
	}, nil
}

// handleDecryptBatch decrypts several items under one key. An item that fails
// carries its error in its own result; the other items keep theirs.
func (h *cryptoHandler) handleDecryptBatch(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.DecryptBatchRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("cryptoHandler.handleDecryptBatch",
			"invalid request type, expected *service.DecryptBatchRequest")
	}
	items := make([]*pb.BatchDecryptItem, len(r.Items))
	for i, item := range r.Items {
		items[i] = &pb.BatchDecryptItem{Ciphertext: item.Ciphertext, Context: item.Context, Nonce: item.Nonce}
	}
	resp, err := pb.NewCryptoClient(h.conn).DecryptBatch(ctx, &pb.DecryptBatchRequest{KeyId: r.KeyID, Items: items})
	if err != nil {
		return nil, err
	}
	results := make([]service.BatchDecryptResult, len(resp.GetResults()))
	for i, res := range resp.GetResults() {
		results[i] = service.BatchDecryptResult{Plaintext: res.GetPlaintext(), Error: res.GetError()}
	}
	return &service.DecryptBatchResponse{
		KeyID:     resp.GetKeyId(),
		Results:   results,
		Timestamp: time.Unix(resp.GetTimestamp(), 0),
	}, nil
}

func (h *cryptoHandler) handleGenerateWrappedDataKey(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.GenerateWrappedDataKeyRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("cryptoHandler.handleGenerateWrappedDataKey",
			"invalid request type, expected *service.GenerateWrappedDataKeyRequest")
	}
	spec, err := dataKeySpec(r.KeyAttributes)
	if err != nil {
		return nil, err
	}
	resp, err := pb.NewCryptoClient(h.conn).GenerateWrappedDataKey(ctx, &pb.GenerateWrappedDataKeyRequest{
		KeyId:   r.KeyID,
		KeySpec: spec,
		Context: r.Context,
	})
	if err != nil {
		return nil, err
	}
	return &service.GenerateWrappedDataKeyResponse{
		KeyID:          resp.GetKeyId(),
		CiphertextBlob: resp.GetCiphertextBlob(),
		Timestamp:      time.Unix(resp.GetTimestamp(), 0),
	}, nil
}

// dataKeySpec converts data key attributes to the proto KeySpec, which the
// server requires. Without a symmetric algorithm the spec leaves it
// unspecified and the server generates an AES-256 key. The server reads an
// algorithm it does not know the same way, so such a name is refused here.
func dataKeySpec(attrs *xkmssdk.KeyAttributes) (*pb.KeySpec, error) {
	spec := &pb.KeySpec{}
	if attrs == nil {
		return spec, nil
	}
	spec.Exportable = attrs.Exportable
	switch attrs.SymmetricAlgorithm {
	case "":
	case xkmssdk.SymmetricAES128GCM:
		spec.Algorithm = pb.KeyAlgorithm_KEY_ALG_AES_128_GCM
	case xkmssdk.SymmetricAES192GCM:
		spec.Algorithm = pb.KeyAlgorithm_KEY_ALG_AES_192_GCM
	case xkmssdk.SymmetricAES256GCM:
		spec.Algorithm = pb.KeyAlgorithm_KEY_ALG_AES_256_GCM
	case xkmssdk.SymmetricChaCha20Poly1305:
		spec.Algorithm = pb.KeyAlgorithm_KEY_ALG_CHACHA20_POLY1305
	case xkmssdk.SymmetricXChaCha20Poly1305:
		spec.Algorithm = pb.KeyAlgorithm_KEY_ALG_XCHACHA20_POLY1305
	default:
		return nil, errors.NewInvalidInput("cryptoHandler.handleGenerateWrappedDataKey",
			"unsupported data key algorithm: "+string(attrs.SymmetricAlgorithm))
	}
	return spec, nil
}
