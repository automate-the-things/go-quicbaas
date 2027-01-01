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

// Package pinnedkey reads the public keys a configuration pins to check a
// signature against: one PEM public key, or two for a hybrid pair.
//
// The key's algorithm is not judged here. A signature scheme is named inside
// what is signed, and verification resolves it.
package pinnedkey

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"slices"
	"strings"

	"github.com/opencontainers/go-digest"
)

// Typed errors returned by Parse. None carries any part of the value parsed.
var (
	// ErrNotPublicKey is returned when the value is blank, holds anything but
	// PEM "PUBLIC KEY" blocks and the whitespace between them, or holds a
	// block that is not one PKIX public key.
	ErrNotPublicKey = errors.New("pinned key: not a PEM public key")

	// ErrPrivateKey is returned when the value holds a private key.
	ErrPrivateKey = errors.New("pinned key: a private key is given where a public key is pinned")

	// ErrTooManyKeys is returned when the value holds more than maxKeys keys.
	ErrTooManyKeys = errors.New("pinned key: more than two public keys")

	// ErrRepeatedKey is returned when both keys of a pair are the same key.
	ErrRepeatedKey = errors.New("pinned key: the two keys of a hybrid pair are the same key")
)

const (
	// maxKeys is the size of a hybrid pair, one classical and one
	// post-quantum key: no signature scheme has more parts.
	maxKeys = 2

	// pemType is the PEM block type of a PKIX SubjectPublicKeyInfo.
	pemType = "PUBLIC KEY"

	pemBegin         = "-----BEGIN "
	pemPrivateSuffix = "PRIVATE KEY-----"
)

// Keys is the public keys of one pin, in the order they were given. The zero
// value pins nothing; Parse never returns it without an error.
type Keys struct {
	der [][]byte
}

// Parse reads text as one PEM public key, or two for a hybrid pair. Only
// whitespace may stand before, between and after the blocks.
func Parse(text string) (Keys, error) {
	if strings.Contains(text, pemPrivateSuffix) {
		return Keys{}, ErrPrivateKey
	}
	var keys Keys
	for rest := strings.TrimSpace(text); rest != "" || len(keys.der) == 0; {
		if len(keys.der) == maxKeys {
			return Keys{}, ErrTooManyKeys
		}
		der, after, err := next(rest)
		if err != nil {
			return Keys{}, err
		}
		if slices.ContainsFunc(keys.der, func(k []byte) bool { return bytes.Equal(k, der) }) {
			return Keys{}, ErrRepeatedKey
		}
		keys.der = append(keys.der, der)
		rest = after
	}
	return keys, nil
}

// next reads the block text starts with, and returns its key and the text
// after it.
func next(text string) (der []byte, rest string, err error) {
	if !strings.HasPrefix(text, pemBegin+pemType+"-----") {
		return nil, "", ErrNotPublicKey
	}
	block, after := pem.Decode([]byte(text))
	if block == nil || block.Type != pemType || len(block.Headers) != 0 {
		return nil, "", ErrNotPublicKey
	}
	// pem.Decode passes over a block it cannot decode and returns the next
	// one. One BEGIN line in what it read means it read the first block.
	if strings.Count(text[:len(text)-len(after)], pemBegin) != 1 {
		return nil, "", ErrNotPublicKey
	}
	if _, err := x509.ParsePKIXPublicKey(block.Bytes); err != nil {
		return nil, "", ErrNotPublicKey
	}
	return block.Bytes, strings.TrimSpace(string(after)), nil
}

// DER returns a copy of the PKIX encoding of each key, in the order given.
func (k Keys) DER() [][]byte {
	out := make([][]byte, len(k.der))
	for i, der := range k.der {
		out[i] = bytes.Clone(der)
	}
	return out
}

// Digest returns the digest of the pinned keys, "<algorithm>:<hex>", over
// their PKIX encodings in byte order: the two keys of a pair give one digest
// whichever is written first. An encoding carries its own length, so one
// key's bytes cannot run into the next one's.
func (k Keys) Digest() string {
	sorted := slices.SortedFunc(slices.Values(k.der), bytes.Compare)
	return digest.FromBytes(bytes.Join(sorted, nil)).String()
}
