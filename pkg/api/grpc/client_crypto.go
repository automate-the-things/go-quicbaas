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
	"crypto"
	"crypto/rsa"
	_ "crypto/sha256" // registers SHA-256 for crypto.Hash.New
	_ "crypto/sha512" // registers SHA-384 and SHA-512 for crypto.Hash.New
	"crypto/x509"
	stderrors "errors"
	"fmt"
	"math"
	"time"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// KMSSign creates a digital signature of data using a named signing key.
func (c *Client) KMSSign(ctx context.Context, req *service.SignRequest) (*service.SignResponse, error) {
	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Client.KMSSign",
			Err:  ErrRequestNil,
		}
	}

	if err := validateSignPaddingFields(req); err != nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Client.KMSSign",
			Err:  err,
		}
	}

	if err := c.ensureConnected(ctx); err != nil {
		return nil, err
	}

	cryptoClient := pb.NewCryptoClient(c.conn)

	pbReq := &pb.SignRequest{
		KeyId:         req.KeyID,
		Message:       req.Message,
		HashAlgorithm: convertServiceHashAlgorithmToProto(req.HashAlgorithm),
		PreHashed:     req.PreHashed,
		Padding:       convertServiceSignaturePaddingToProto(req.Padding),
		PssSaltLength: pssSaltLengthToProto(req.PSSSaltLength),
		Mgf1Hash:      convertServiceMGF1HashToProto(req.MGF1Hash),
	}

	pbResp, err := cryptoClient.Sign(ctx, pbReq)
	if err != nil {
		return nil, convertError(err)
	}

	// A server that predates the padding field signs PKCS#1 v1.5; never
	// return such a signature for a PSS request.
	if req.Padding == service.SignaturePaddingPSS {
		pub, err := c.KMSGetPublicKey(ctx, &service.GetPublicKeyRequest{KeyID: req.KeyID, Version: pbResp.KeyVersion})
		if err != nil {
			// The lookup error already carries its converted code; keep it.
			code := errors.ErrInternal
			var qbErr *errors.QBError
			if stderrors.As(err, &qbErr) {
				code = qbErr.Code
			}
			return nil, &errors.QBError{
				Code: code,
				Op:   "Client.KMSSign",
				Err:  fmt.Errorf("public key lookup for RSA-PSS verification: %w", err),
			}
		}
		if err := verifyPSSSignature(pub.PublicKey, req.Message, req.PreHashed, req.HashAlgorithm, req.PSSSaltLength, pbResp.Signature); err != nil {
			return nil, &errors.QBError{
				Code: errors.ErrInternal,
				Op:   "Client.KMSSign",
				Err:  fmt.Errorf("server did not return an RSA-PSS signature: %w", err),
			}
		}
	}

	return &service.SignResponse{
		KeyID:         pbResp.KeyId,
		KeyVersion:    pbResp.KeyVersion,
		Signature:     pbResp.Signature,
		HashAlgorithm: convertProtoToServiceHashAlgorithm(pbResp.HashAlgorithm),
		Timestamp:     time.Unix(pbResp.Timestamp, 0),
	}, nil
}

// verifyPSSSignature checks that sig is an RSA-PSS signature (any salt
// length) over message by the PKIX DER public key der. message is the digest
// itself when preHashed; otherwise it is hashed with hash (empty means
// SHA256). Only SHA256, SHA384 and SHA512 are accepted.
func verifyPSSSignature(der, message []byte, preHashed bool, hash service.HashAlgorithm, saltLength int, sig []byte) error {
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return err
	}
	pub, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return fmt.Errorf("public key is %T, not RSA", parsed)
	}
	var h crypto.Hash
	switch hash {
	case "", service.HashAlgSHA256:
		h = crypto.SHA256
	case service.HashAlgSHA384:
		h = crypto.SHA384
	case service.HashAlgSHA512:
		h = crypto.SHA512
	default:
		return fmt.Errorf("unsupported RSA-PSS hash %q", hash)
	}
	digest := message
	if !preHashed {
		hasher := h.New()
		hasher.Write(message)
		digest = hasher.Sum(nil)
	}
	// saltLength is the wire value the request asked for; the signature must
	// carry it.
	return rsa.VerifyPSS(pub, h, digest, sig, &rsa.PSSOptions{SaltLength: service.PSSVerifySaltLength(saltLength), Hash: h})
}

// KMSVerify verifies a digital signature against data using a named key.
func (c *Client) KMSVerify(ctx context.Context, req *service.VerifyRequest) (*service.VerifyResponse, error) {
	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Client.KMSVerify",
			Err:  ErrRequestNil,
		}
	}

	if err := c.ensureConnected(ctx); err != nil {
		return nil, err
	}

	cryptoClient := pb.NewCryptoClient(c.conn)

	pbReq := &pb.VerifyRequest{
		KeyId:         req.KeyID,
		Message:       req.Message,
		Signature:     req.Signature,
		HashAlgorithm: convertServiceHashAlgorithmToProto(req.HashAlgorithm),
		KeyVersion:    req.KeyVersion,
	}

	pbResp, err := cryptoClient.Verify(ctx, pbReq)
	if err != nil {
		return nil, convertError(err)
	}

	return &service.VerifyResponse{
		KeyID:      pbResp.KeyId,
		KeyVersion: pbResp.KeyVersion,
		Valid:      pbResp.Valid,
		Timestamp:  time.Unix(pbResp.Timestamp, 0),
	}, nil
}

// KMSHash computes a cryptographic hash of data.
func (c *Client) KMSHash(ctx context.Context, req *service.HashRequest) (*service.HashResponse, error) {
	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Client.KMSHash",
			Err:  ErrRequestNil,
		}
	}

	if err := c.ensureConnected(ctx); err != nil {
		return nil, err
	}

	cryptoClient := pb.NewCryptoClient(c.conn)

	pbReq := &pb.HashRequest{
		Data:      req.Data,
		Algorithm: convertServiceHashAlgorithmToProto(req.Algorithm),
	}

	pbResp, err := cryptoClient.Hash(ctx, pbReq)
	if err != nil {
		return nil, convertError(err)
	}

	return &service.HashResponse{
		Algorithm: convertProtoToServiceHashAlgorithm(pbResp.Algorithm),
		Hash:      pbResp.Hash,
		Timestamp: time.Unix(pbResp.Timestamp, 0),
	}, nil
}

// KMSGenerateHMAC generates an HMAC of data using a named key.
func (c *Client) KMSGenerateHMAC(ctx context.Context, req *service.HMACRequest) (*service.HMACResponse, error) {
	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Client.KMSGenerateHMAC",
			Err:  ErrRequestNil,
		}
	}

	if err := c.ensureConnected(ctx); err != nil {
		return nil, err
	}

	cryptoClient := pb.NewCryptoClient(c.conn)

	pbReq := &pb.HMACRequest{
		KeyId:         req.KeyID,
		Message:       req.Message,
		HashAlgorithm: convertServiceHashAlgorithmToProto(req.HashAlgorithm),
	}

	pbResp, err := cryptoClient.GenerateHMAC(ctx, pbReq)
	if err != nil {
		return nil, convertError(err)
	}

	return &service.HMACResponse{
		KeyID:         pbResp.KeyId,
		KeyVersion:    pbResp.KeyVersion,
		HMAC:          pbResp.Hmac,
		HashAlgorithm: convertProtoToServiceHashAlgorithm(pbResp.HashAlgorithm),
		Timestamp:     time.Unix(pbResp.Timestamp, 0),
	}, nil
}

// KMSVerifyHMAC verifies an HMAC against data using a named key.
func (c *Client) KMSVerifyHMAC(ctx context.Context, req *service.VerifyHMACRequest) (*service.VerifyHMACResponse, error) {
	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Client.KMSVerifyHMAC",
			Err:  ErrRequestNil,
		}
	}

	if err := c.ensureConnected(ctx); err != nil {
		return nil, err
	}

	cryptoClient := pb.NewCryptoClient(c.conn)

	pbReq := &pb.VerifyHMACRequest{
		KeyId:         req.KeyID,
		Message:       req.Message,
		Hmac:          req.HMAC,
		HashAlgorithm: convertServiceHashAlgorithmToProto(req.HashAlgorithm),
		KeyVersion:    req.KeyVersion,
	}

	pbResp, err := cryptoClient.VerifyHMAC(ctx, pbReq)
	if err != nil {
		return nil, convertError(err)
	}

	return &service.VerifyHMACResponse{
		KeyID:      pbResp.KeyId,
		KeyVersion: pbResp.KeyVersion,
		Valid:      pbResp.Valid,
		Timestamp:  time.Unix(pbResp.Timestamp, 0),
	}, nil
}

// KMSRewrap re-encrypts ciphertext with the latest version of the key.
func (c *Client) KMSRewrap(ctx context.Context, req *service.RewrapRequest) (*service.RewrapResponse, error) {
	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Client.KMSRewrap",
			Err:  ErrRequestNil,
		}
	}

	if err := c.ensureConnected(ctx); err != nil {
		return nil, err
	}

	cryptoClient := pb.NewCryptoClient(c.conn)

	pbReq := &pb.RewrapRequest{
		KeyId:      req.KeyID,
		Ciphertext: req.Ciphertext,
		Context:    req.Context,
		Nonce:      req.Nonce,
	}

	pbResp, err := cryptoClient.Rewrap(ctx, pbReq)
	if err != nil {
		return nil, convertError(err)
	}

	return &service.RewrapResponse{
		KeyID:         pbResp.KeyId,
		OldKeyVersion: pbResp.OldKeyVersion,
		NewKeyVersion: pbResp.NewKeyVersion,
		Ciphertext:    pbResp.Ciphertext,
		Nonce:         pbResp.Nonce,
		Timestamp:     time.Unix(pbResp.Timestamp, 0),
	}, nil
}

// KMSGenerateRandom generates high-quality random bytes.
func (c *Client) KMSGenerateRandom(ctx context.Context, req *service.GenerateRandomRequest) (*service.GenerateRandomResponse, error) {
	if req == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "Client.KMSGenerateRandom",
			Err:  ErrRequestNil,
		}
	}

	numBytes, err := clientInt32("num_bytes", req.NumBytes)
	if err != nil {
		return nil, err
	}

	if err := c.ensureConnected(ctx); err != nil {
		return nil, err
	}

	cryptoClient := pb.NewCryptoClient(c.conn)

	pbReq := &pb.GenerateRandomRequest{
		NumBytes: numBytes,
	}

	pbResp, err := cryptoClient.GenerateRandom(ctx, pbReq)
	if err != nil {
		return nil, convertError(err)
	}

	return &service.GenerateRandomResponse{
		RandomBytes: pbResp.RandomBytes,
		Timestamp:   time.Unix(pbResp.Timestamp, 0),
	}, nil
}

// convertServiceHashAlgorithmToProto converts service.HashAlgorithm to pb.HashAlgorithm.
func convertServiceHashAlgorithmToProto(alg service.HashAlgorithm) pb.HashAlgorithm {
	switch alg {
	case service.HashAlgSHA256:
		return pb.HashAlgorithm_HASH_ALG_SHA256
	case service.HashAlgSHA384:
		return pb.HashAlgorithm_HASH_ALG_SHA384
	case service.HashAlgSHA512:
		return pb.HashAlgorithm_HASH_ALG_SHA512
	case service.HashAlgSHA3_256:
		return pb.HashAlgorithm_HASH_ALG_SHA3_256
	case service.HashAlgSHA3_384:
		return pb.HashAlgorithm_HASH_ALG_SHA3_384
	case service.HashAlgSHA3_512:
		return pb.HashAlgorithm_HASH_ALG_SHA3_512
	case service.HashAlgBLAKE2b256:
		return pb.HashAlgorithm_HASH_ALG_BLAKE2B_256
	case service.HashAlgBLAKE2b512:
		return pb.HashAlgorithm_HASH_ALG_BLAKE2B_512
	default:
		return pb.HashAlgorithm_HASH_ALG_SHA256
	}
}

// convertServiceSignaturePaddingToProto maps the service padding to the proto
// padding; empty gives UNSPECIFIED.
func convertServiceSignaturePaddingToProto(p service.SignaturePadding) pb.SignaturePadding {
	switch p {
	case service.SignaturePaddingPKCS1v15:
		return pb.SignaturePadding_SIGNATURE_PADDING_PKCS1V15
	case service.SignaturePaddingPSS:
		return pb.SignaturePadding_SIGNATURE_PADDING_PSS
	default:
		return pb.SignaturePadding_SIGNATURE_PADDING_UNSPECIFIED
	}
}

// validateSignPaddingFields refuses a padding or MGF1 hash the converters
// would otherwise rewrite silently: an unknown padding would go out as
// UNSPECIFIED (PKCS#1 v1.5) and an unknown MGF1 hash as SHA-256.
func validateSignPaddingFields(req *service.SignRequest) error {
	switch req.Padding {
	case "", service.SignaturePaddingPKCS1v15, service.SignaturePaddingPSS:
	default:
		return api.NewInvalidInputError("unsupported signature padding: " + string(req.Padding))
	}
	switch req.MGF1Hash {
	case "",
		service.HashAlgSHA256, service.HashAlgSHA384, service.HashAlgSHA512,
		service.HashAlgSHA3_256, service.HashAlgSHA3_384, service.HashAlgSHA3_512,
		service.HashAlgBLAKE2b256, service.HashAlgBLAKE2b512:
	default:
		return api.NewInvalidInputError("unsupported MGF1 hash: " + string(req.MGF1Hash))
	}
	switch req.HashAlgorithm {
	case "",
		service.HashAlgSHA256, service.HashAlgSHA384, service.HashAlgSHA512,
		service.HashAlgSHA3_256, service.HashAlgSHA3_384, service.HashAlgSHA3_512,
		service.HashAlgBLAKE2b256, service.HashAlgBLAKE2b512:
	default:
		return api.NewInvalidInputError("unsupported hash algorithm: " + string(req.HashAlgorithm))
	}
	return nil
}

// pssSaltLengthToProto narrows the salt length to the wire type; a value out
// of int32 range becomes math.MinInt32 so the server refuses it (not -1, which
// the server reads as the automatic salt length).
func pssSaltLengthToProto(n int) int32 {
	if n < math.MinInt32 || n > math.MaxInt32 {
		return math.MinInt32
	}
	return int32(n)
}

// convertServiceMGF1HashToProto maps the service MGF1 hash; empty gives
// UNSPECIFIED.
func convertServiceMGF1HashToProto(alg service.HashAlgorithm) pb.HashAlgorithm {
	if alg == "" {
		return pb.HashAlgorithm_HASH_ALG_UNSPECIFIED
	}
	return convertServiceHashAlgorithmToProto(alg)
}

// convertProtoToServiceHashAlgorithm converts pb.HashAlgorithm to service.HashAlgorithm.
func convertProtoToServiceHashAlgorithm(alg pb.HashAlgorithm) service.HashAlgorithm {
	switch alg {
	case pb.HashAlgorithm_HASH_ALG_SHA256:
		return service.HashAlgSHA256
	case pb.HashAlgorithm_HASH_ALG_SHA384:
		return service.HashAlgSHA384
	case pb.HashAlgorithm_HASH_ALG_SHA512:
		return service.HashAlgSHA512
	case pb.HashAlgorithm_HASH_ALG_SHA3_256:
		return service.HashAlgSHA3_256
	case pb.HashAlgorithm_HASH_ALG_SHA3_384:
		return service.HashAlgSHA3_384
	case pb.HashAlgorithm_HASH_ALG_SHA3_512:
		return service.HashAlgSHA3_512
	case pb.HashAlgorithm_HASH_ALG_BLAKE2B_256:
		return service.HashAlgBLAKE2b256
	case pb.HashAlgorithm_HASH_ALG_BLAKE2B_512:
		return service.HashAlgBLAKE2b512
	default:
		return service.HashAlgSHA256
	}
}
