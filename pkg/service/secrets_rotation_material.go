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

package service

import (
	"bytes"
	"crypto/rand"
	stderrors "errors"
	"fmt"
)

// rotatedValueLength is the length of a value regenerated from an empty one.
const rotatedValueLength = 32

// rotationMaterialAttempts bounds the redraws of a value that came out
// equal to the one it replaces (possible only for short values over a small
// alphabet, such as a one-digit PIN).
const rotationMaterialAttempts = 16

// Alphabets a regenerated value is drawn from, chosen by the characters the
// value it replaces uses, so a rotated value has the same length and shape:
// a numeric PIN stays numeric, a hex token stays hex in the same case, and
// a printable password stays printable.
const (
	rotationDigits     = "0123456789"
	rotationHexLower   = "0123456789abcdef"
	rotationHexUpper   = "0123456789ABCDEF"
	rotationAlnum      = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	rotationPrintables = "!\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}~"
)

// errRotationValueUnchanged reports a value that could not be redrawn to
// differ from the one it replaces.
var errRotationValueUnchanged = stderrors.New("regenerated value equals the value it replaces")

// SecretRotationMaterialError reports a scheduled rotation that could not
// generate the secret's new material; nothing was written.
type SecretRotationMaterialError struct {
	Path  string
	Cause error
}

// Error implements error.
func (e *SecretRotationMaterialError) Error() string {
	return fmt.Sprintf("secret %q: generate rotated material: %v", e.Path, e.Cause)
}

// Unwrap returns the cause.
func (e *SecretRotationMaterialError) Unwrap() error { return e.Cause }

// rotatedSecretMaterial returns new material for every key of data: a
// fresh random value of the same length (rotatedValueLength for an empty
// one), drawn from the alphabet the old value uses, and never equal to it.
// A value that is not printable ASCII is replaced by random bytes.
func rotatedSecretMaterial(data map[string][]byte) (map[string][]byte, error) {
	rotated := make(map[string][]byte, len(data))
	for key, old := range data {
		value, err := rotatedValue(old)
		if err != nil {
			return nil, fmt.Errorf("key %q: %w", key, err)
		}
		rotated[key] = value
	}
	return rotated, nil
}

func rotatedValue(old []byte) ([]byte, error) {
	length := len(old)
	alphabet := rotationAlphabet(old)
	if length == 0 {
		length = rotatedValueLength
	}
	for attempt := 0; attempt < rotationMaterialAttempts; attempt++ {
		value, err := randomValue(length, alphabet)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(value, old) {
			return value, nil
		}
	}
	return nil, errRotationValueUnchanged
}

// rotationAlphabet is the smallest alphabet that holds every byte of v; ""
// means raw random bytes. An empty value is regenerated alphanumeric.
func rotationAlphabet(v []byte) string {
	if len(v) == 0 {
		return rotationAlnum
	}
	for _, alphabet := range []string{rotationDigits, rotationHexLower, rotationHexUpper, rotationAlnum, rotationPrintables} {
		if onlyFrom(v, alphabet) {
			return alphabet
		}
	}
	return ""
}

func onlyFrom(v []byte, alphabet string) bool {
	for _, c := range v {
		if !bytes.ContainsRune([]byte(alphabet), rune(c)) {
			return false
		}
	}
	return true
}

// randomValue draws length bytes from crypto/rand: raw when alphabet is "",
// otherwise uniform over alphabet by rejection sampling.
func randomValue(length int, alphabet string) ([]byte, error) {
	out := make([]byte, length)
	if alphabet == "" {
		if _, err := rand.Read(out); err != nil {
			return nil, err
		}
		return out, nil
	}
	n := len(alphabet)
	limit := 256 - 256%n
	buf := make([]byte, 64)
	for filled := 0; filled < length; {
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		for _, b := range buf {
			if int(b) >= limit {
				continue
			}
			out[filled] = alphabet[int(b)%n]
			filled++
			if filled == length {
				break
			}
		}
	}
	return out, nil
}
