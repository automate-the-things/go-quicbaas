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

package pluginadmission

import (
	"bytes"
	_ "embed"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
)

// anchorPEM is the build's anchor file: the public keys our releases are
// signed under. It is fixed in the build and no configuration, document or
// caller adds to it. It holds two keys while the release key changes, and
// while it holds none no package is ours.
//
//go:embed anchor.pem
var anchorPEM []byte

// errAnchors is an anchor file that cannot be read; nothing is admitted then.
var errAnchors = errors.New("plugin admission: the anchor file is not valid")

// publicKeyInfo is the shape of a DER SubjectPublicKeyInfo. The algorithm is
// not looked at: go-xkms verifies under the key, this package compares it.
type publicKeyInfo struct {
	Algorithm asn1.RawValue
	PublicKey asn1.BitString
}

// parseAnchors reads the DER public keys of an anchor file: PUBLIC KEY blocks
// and comment lines. A block that is cut short, of another type or listed
// twice fails the whole file, so a damaged file is never read as fewer keys.
func parseAnchors(raw []byte) ([][]byte, error) {
	var keys [][]byte
	for rest := raw; ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			break
		}
		if block.Type != "PUBLIC KEY" || len(block.Headers) > 0 {
			return nil, fmt.Errorf("%w: a block is not a plain PUBLIC KEY", errAnchors)
		}
		var info publicKeyInfo
		if after, err := asn1.Unmarshal(block.Bytes, &info); err != nil || len(after) > 0 {
			return nil, fmt.Errorf("%w: a block holds no public key", errAnchors)
		}
		if holds(keys, block.Bytes) {
			return nil, fmt.Errorf("%w: a key is listed twice", errAnchors)
		}
		keys = append(keys, block.Bytes)
	}
	if bytes.Count(raw, []byte("-----BEGIN ")) != len(keys) {
		return nil, fmt.Errorf("%w: a block cannot be read", errAnchors)
	}
	return keys, nil
}
