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

// Package main provides the QuicBaaS command-line interface.
package main

import (
	"context"
	"crypto"
	"crypto/rsa"
	_ "crypto/sha256"
	_ "crypto/sha512"
	"crypto/x509"
	"fmt"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	kmsclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/kms"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

// verifyPSSSignatureDER checks that sig is an RSA-PSS signature over message
// by the PKIX DER public key der. The hash is SHA256 when empty; SHA384 and
// SHA512 are accepted and any other hash is an error. message is hashed
// first unless preHashed. The salt length is auto-detected.
func verifyPSSSignatureDER(der, message []byte, preHashed bool, hash service.HashAlgorithm, saltLength int, sig []byte) error {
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

// checkPSSReply refuses a sign reply to an RSA-PSS request unless it is an
// RSA-PSS signature by the key at the version the server reports. A server
// that ignores padding signs PKCS#1 v1.5, and the CLI must not print that
// as a PSS signature. Requests with any other padding make no extra call.
func checkPSSReply(ctx context.Context, tr quicbaas.Transport, op string, req *service.SignRequest, resp *service.SignResponse) error {
	if req.Padding != service.SignaturePaddingPSS {
		return nil
	}
	kc := kmsclient.NewClient(tr)
	var (
		pub *kmsclient.GetPublicKeyResponse
		err error
	)
	if resp.KeyVersion >= 1 {
		vg, ok := kc.(kmsclient.PublicKeyVersionGetter)
		if !ok {
			return sdkerrors.NewInternal(op, "KMS client cannot look up a public key version")
		}
		pub, err = vg.GetPublicKeyVersion(ctx, req.KeyID, int(resp.KeyVersion))
	} else {
		pub, err = kc.GetPublicKey(ctx, req.KeyID)
	}
	if err != nil {
		return fmt.Errorf("%s: public key lookup for RSA-PSS verification: %w", op, err)
	}
	if err := verifyPSSSignatureDER(pub.PublicKey, req.Message, req.PreHashed, req.HashAlgorithm, req.PSSSaltLength, resp.Signature); err != nil {
		return sdkerrors.NewInternal(op, "server did not return an RSA-PSS signature: "+err.Error())
	}
	return nil
}
