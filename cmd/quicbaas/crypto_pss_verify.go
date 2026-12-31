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
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

// checkPSSReply refuses a sign reply to an RSA-PSS request unless the reply
// confirms RSA-PSS with the requested salt length. A server that predates
// the confirmation signs PKCS#1 v1.5 and leaves it empty, and the CLI must
// not print that as a PSS signature. The reply itself confirms the scheme,
// so no public-key lookup (keys:get) follows the signature, and requests
// with any other padding are returned unchanged.
func checkPSSReply(op string, req *service.SignRequest, resp *service.SignResponse) error {
	if req.Padding != service.SignaturePaddingPSS {
		return nil
	}
	if resp.Padding != service.SignaturePaddingPSS || resp.PSSSaltLength != req.PSSSaltLength {
		return sdkerrors.NewInternal(op, "server did not confirm RSA-PSS with the requested salt length")
	}
	return nil
}
