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

package quicbaas

import dpop "github.com/jeremyhahn/go-quicbaas/pkg/iam/dpop"

// ---------------------------------------------------------------------------
// DPoP (RFC 9449) proof-of-possession primitives
//
// Re-exported so platform consumers that validate platform tokens in-process can
// build the validator's replay cache through the quicbaas SDK rather than
// importing go-quicbaas/pkg/iam/dpop directly (the Layer-5 SDK-only boundary).
// ---------------------------------------------------------------------------

type (
	// DPoPClock is the time source a replay cache uses for jti expiry.
	DPoPClock = dpop.Clock
	// DPoPSystemClock is the production wall-clock implementation of DPoPClock.
	DPoPSystemClock = dpop.SystemClock
	// DPoPReplayCache deduplicates DPoP proof jti values to prevent replay.
	DPoPReplayCache = dpop.ReplayCache
	// DPoPMemoryReplayCache is the in-memory DPoPReplayCache implementation.
	DPoPMemoryReplayCache = dpop.MemoryReplayCache
	// DPoPMemoryReplayCacheOption configures a DPoPMemoryReplayCache.
	DPoPMemoryReplayCacheOption = dpop.MemoryReplayCacheOption
)

// NewDPoPMemoryReplayCache constructs an in-memory DPoP replay cache.
var NewDPoPMemoryReplayCache = dpop.NewMemoryReplayCache

// NewDPoPProof builds a signed DPoP proof JWT (RFC 9449) bound to the given
// HTTP method (htm) and target URI (htu). Re-exported so platform consumers can
// construct sender-constrained proofs through the quicbaas SDK rather than
// importing go-quicbaas/pkg/iam/dpop directly (the Layer-5 SDK-only boundary).
var NewDPoPProof = dpop.NewProof

// NewDPoPProofWithClock is NewDPoPProof with an injectable clock, for tests that
// need a fixed issuance time.
var NewDPoPProofWithClock = dpop.NewProofWithClock

// NewDPoPProofForAccessToken builds a DPoP proof carrying the ath hash of the access token the request presents.
var NewDPoPProofForAccessToken = dpop.NewProofForAccessToken

// NewDPoPProofForAccessTokenWithClock is NewDPoPProofForAccessToken with an injectable clock.
var NewDPoPProofForAccessTokenWithClock = dpop.NewProofForAccessTokenWithClock

// DPoPThumbprint returns the RFC 7638 JWK SHA-256 thumbprint (jkt) of a public
// key, used to bind an access token to a DPoP key.
var DPoPThumbprint = dpop.Thumbprint
