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

// Package seedguard checks a node's top-level `bootstrap` block (the signed
// seed path and the public key pinned to verify it) before any path that can
// initialise a node writes state: the daemon's start-up validation,
// `quicbaasd init` and the server's construction and start.
//
// It is internal on purpose: the start-up refusal of a configured seed is a
// temporary policy of this build (a later slice applies the seed at first
// boot), so it is shared inside the module without publishing an API for it.
// It takes the block's fields rather than the config type, so pkg/config can
// use it without an import cycle.
package seedguard

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
)

// Typed errors returned by Validate, CheckStartup and TrustKey.
var (
	// ErrSeedWithoutTrust is returned when bootstrap.seed names a seed and
	// bootstrap.seed_trust pins no public key to check its signature against.
	ErrSeedWithoutTrust = errors.New("config: bootstrap.seed is set without bootstrap.seed_trust")

	// ErrSeedTrustNotPublicKey is returned when a supplied
	// bootstrap.seed_trust is not exactly one PEM "PUBLIC KEY" block: a
	// private key, a second block or a blank value is refused.
	ErrSeedTrustNotPublicKey = errors.New("config: bootstrap.seed_trust is not a PEM public key")

	// ErrSeedBlank is returned when bootstrap.seed is present but empty or
	// only whitespace: it names no seed, so it is refused rather than read as
	// "no seed".
	ErrSeedBlank = errors.New("config: bootstrap.seed is blank")

	// ErrSeedNotApplied is returned by CheckStartup for any configured
	// bootstrap.seed: this build checks the seed's pinned key but does not
	// apply a seed at first boot yet, so it refuses to start rather than
	// initialise a cluster without the seed.
	ErrSeedNotApplied = errors.New("config: bootstrap.seed is set, but this build does not apply a seed at first boot yet")
)

// trustPEMType is the PEM block type of a PKIX SubjectPublicKeyInfo. The
// key's algorithm is not checked here: the seed's signature scheme is
// identified inside its signed envelope, and verification resolves it.
const trustPEMType = "PUBLIC KEY"

// Validate checks the bootstrap block. seed and trust are nil when their key
// is absent. A seed that is present but blank returns ErrSeedBlank; a seed
// without a pinned key returns ErrSeedWithoutTrust; a supplied trust that is
// not exactly one PEM "PUBLIC KEY" block, a blank one included, returns
// ErrSeedTrustNotPublicKey. A block with neither key is valid.
func Validate(seed, trust *string) error {
	if seed != nil && strings.TrimSpace(*seed) == "" {
		return ErrSeedBlank
	}
	if trust == nil || strings.TrimSpace(*trust) == "" {
		if seed != nil {
			return ErrSeedWithoutTrust
		}
		if trust != nil {
			// A supplied pin holds zero PEM blocks: it is not "no pin".
			return ErrSeedTrustNotPublicKey
		}
		return nil
	}
	_, err := TrustKey(*trust)
	return err
}

// CheckStartup is the guard every path that can initialise a node runs
// before it writes state. It returns Validate's typed errors, and
// ErrSeedNotApplied for any configured seed: this build checks the seed's
// pinned key but does not apply a seed at first boot yet, so it refuses
// rather than initialise a cluster that silently ignores the seed.
func CheckStartup(seed, trust *string) error {
	if err := Validate(seed, trust); err != nil {
		return err
	}
	if seed != nil {
		return ErrSeedNotApplied
	}
	return nil
}

// TrustKey returns the DER bytes of the pinned public key, or
// ErrSeedTrustNotPublicKey when trust is not exactly one PEM "PUBLIC KEY"
// block whose bytes parse as one PKIX public key. Nothing but whitespace may
// precede the block's BEGIN line: pem.Decode skips any text before it, so
// that is checked here.
func TrustKey(trust string) ([]byte, error) {
	trust = strings.TrimSpace(trust)
	// pem.Decode passes over a BEGIN/END pair it cannot decode and returns
	// the next block, so a broken first block would be skipped. Exactly one
	// BEGIN line, at the first byte, means the decoded block is that one.
	if !strings.HasPrefix(trust, "-----BEGIN "+trustPEMType+"-----") ||
		strings.Count(trust, "-----BEGIN") != 1 {
		return nil, ErrSeedTrustNotPublicKey
	}
	block, rest := pem.Decode([]byte(trust))
	if block == nil || block.Type != trustPEMType || len(block.Bytes) == 0 ||
		len(block.Headers) != 0 || len(strings.TrimSpace(string(rest))) != 0 {
		return nil, ErrSeedTrustNotPublicKey
	}
	if _, err := x509.ParsePKIXPublicKey(block.Bytes); err != nil {
		return nil, ErrSeedTrustNotPublicKey
	}
	return block.Bytes, nil
}
