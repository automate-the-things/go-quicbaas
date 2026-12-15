package xkms

import (
	"crypto/ecdh"
	"encoding/hex"

	xkbootstrap "github.com/jeremyhahn/go-xkms/sdk/go/bootstrap"
)

// noiseNKStaticKeySize is the length of a Curve25519 static public key.
const noiseNKStaticKeySize = 32

// ensureNoiseSuiteAvailable is go-xkms's suite availability check; tests
// swap it to exercise a binary that cannot run a suite.
var ensureNoiseSuiteAvailable = xkbootstrap.EnsureSuiteAvailable

// CheckPinnedNoiseKey validates the server static key pinned for a Noise
// bootstrap suite before any bootstrap method is dispatched, so an auto
// bootstrap cannot fall back to another method when the pin is unusable.
//
// Suite 0 (no Noise suite pinned) passes. A pinned suite with no key fails
// with ErrSuiteKeyMissing. A Noise NK key that is not 32 hex-encoded bytes,
// or a P-256 key that is not an uncompressed point on the curve, fails with
// ErrSuiteKeyInvalid. A suite this binary cannot run fails with the cause
// go-xkms reports (wrapping ErrSuiteUnavailable). Every failure is an
// *xkbootstrap.SuiteError naming the suite.
func CheckPinnedNoiseKey(suite byte, noiseNKKeyHex, p256KeyHex string) error {
	switch suite {
	case 0:
		return nil
	case xkbootstrap.SuiteP256AESGCM:
		if p256KeyHex == "" {
			return &xkbootstrap.SuiteError{Suite: suite, Cause: xkbootstrap.ErrSuiteKeyMissing}
		}
		key, err := hex.DecodeString(p256KeyHex)
		if err != nil {
			return &xkbootstrap.SuiteError{Suite: suite, Cause: xkbootstrap.ErrSuiteKeyInvalid}
		}
		// NewPublicKey accepts only an uncompressed point on the curve.
		if _, err := ecdh.P256().NewPublicKey(key); err != nil {
			return &xkbootstrap.SuiteError{Suite: suite, Cause: xkbootstrap.ErrSuiteKeyInvalid}
		}
	case xkbootstrap.SuiteNoiseNK:
		if noiseNKKeyHex == "" {
			return &xkbootstrap.SuiteError{Suite: suite, Cause: xkbootstrap.ErrSuiteKeyMissing}
		}
		key, err := hex.DecodeString(noiseNKKeyHex)
		if err != nil || len(key) != noiseNKStaticKeySize {
			return &xkbootstrap.SuiteError{Suite: suite, Cause: xkbootstrap.ErrSuiteKeyInvalid}
		}
	}
	if err := ensureNoiseSuiteAvailable(suite); err != nil {
		return &xkbootstrap.SuiteError{Suite: suite, Cause: err}
	}
	return nil
}
