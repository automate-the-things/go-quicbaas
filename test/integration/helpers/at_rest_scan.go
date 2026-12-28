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

//go:build integration

package helpers

import "encoding/base64"

// AtRestNeedles returns the byte strings to look for in a data directory to
// prove that canary is not stored in the clear: the canary itself, and the
// base64 forms it takes inside a larger encoded value. A secret is stored as
// the base64 text of its whole payload, so the canary's text depends on its
// position in that payload. There is one form for each position modulo 3, cut
// to the characters that the canary's own bytes decide.
func AtRestNeedles(canary string) [][]byte {
	needles := [][]byte{[]byte(canary)}
	// A character holds 6 bits: with 1 or 2 bytes in front, the first 2 or 3
	// characters also hold bits of those bytes.
	for before, shared := range []int{0, 2, 3} {
		text := base64.RawStdEncoding.EncodeToString(append(make([]byte, before), canary...))
		text = text[shared:]
		if (before+len(canary))%3 != 0 {
			// The last character also holds bits of the byte that follows.
			text = text[:len(text)-1]
		}
		needles = append(needles, []byte(text))
	}
	return needles
}
