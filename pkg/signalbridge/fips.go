// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

package signalbridge

import (
	"crypto/fips140"
	"fmt"
)

// fipsOnlyRefusal returns an ErrKindUnavailableInFIPSOnlyMode error for op
// when the process runs in FIPS 140-only mode, and nil otherwise. what names
// the non-approved primitive op needs (for example X25519/XEdDSA, or the
// SHA-1 of the RFC 6455 websocket handshake), which FIPS 140-only mode
// refuses, in the X25519 case with a panic.
func fipsOnlyRefusal(op, what string) error {
	if !fips140.Enforced() {
		return nil
	}
	return newError(op, ErrKindUnavailableInFIPSOnlyMode,
		fmt.Sprintf("%s is not allowed in FIPS 140-only mode", what))
}
