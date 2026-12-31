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
)

// ErrPlaintextBearer is wrapped by the error a request returns when the
// transport refuses to send a credential header (any header
// transport.HasCredentialHeader names) on a hop that is not https, the first hop
// included: transport.PlaintextCredentialGuard wraps it, so the refusal is
// the shared policy's. WithInsecurePlaintextCredentials turns it off (#3200).
var ErrPlaintextBearer = stderrors.New("mcp: refusing to send credentials over plaintext http")
