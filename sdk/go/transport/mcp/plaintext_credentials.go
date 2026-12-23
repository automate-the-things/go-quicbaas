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

package mcp

import (
	stderrors "errors"
	"fmt"
	"net/http"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// ErrPlaintextBearer is wrapped by the error a request returns when the
// transport refuses to send a credential header (any header
// transport.HasCredentialHeader names) on a hop that is not https, the first hop
// included. WithInsecurePlaintextCredentials turns the refusal off (#3200).
var ErrPlaintextBearer = stderrors.New("mcp: refusing to send credentials over plaintext http")

// plaintextCredentialRoundTripper refuses, before anything is sent, every
// hop that is not https and carries a credential header. It sits beneath
// the SO PIN and PIN-hop guards, so their typed refusals come first, and is
// left out entirely when the caller sets WithInsecurePlaintextCredentials.
type plaintextCredentialRoundTripper struct {
	base http.RoundTripper
}

func (p plaintextCredentialRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" && transport.HasCredentialHeader(req.Header) {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("%w: %s", ErrPlaintextBearer, req.URL.Redacted())
	}
	return p.base.RoundTrip(req)
}
