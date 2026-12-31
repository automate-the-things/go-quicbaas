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

package kms

import (
	"encoding/json"
	"fmt"
	"strconv"

	kctypes "github.com/jeremyhahn/go-xkms/sdk/go"
)

// CiphertextKeyVersion returns the key version a ciphertext produced by
// XKMSBackend.Encrypt was sealed under. It decodes the ciphertext the way
// XKMSBackend.Decrypt does and reads the version from the "kv" metadata entry.
// A ciphertext without that entry, or with one that does not parse, is refused
// with ErrInvalidCiphertextKeyVersion, as XKMSBackend.Decrypt refuses it.
func CiphertextKeyVersion(ciphertext []byte) (uint64, error) {
	encrypted, err := decodeEncryptedData(ciphertext)
	if err != nil {
		return 0, err
	}
	return encryptedKeyVersion(encrypted)
}

// decodeEncryptedData decodes a ciphertext XKMSBackend.Encrypt produced. It is
// the one decoder of that format.
func decodeEncryptedData(data []byte) (*kctypes.EncryptedData, error) {
	var encrypted kctypes.EncryptedData
	if err := json.Unmarshal(data, &encrypted); err != nil {
		return nil, err
	}
	return &encrypted, nil
}

// encryptedKeyVersion returns the key version recorded in encrypted's metadata.
// XKMSBackend.Encrypt always writes that entry, so a blob without one returns
// ErrInvalidCiphertextKeyVersion, as does a version entry that is not a positive decimal integer (no sign, no padding,
// no trailing text).
func encryptedKeyVersion(encrypted *kctypes.EncryptedData) (uint64, error) {
	versionBytes, ok := encrypted.Metadata[keyVersionMetadataKey]
	if !ok {
		return 0, fmt.Errorf("missing key version: %w", ErrInvalidCiphertextKeyVersion)
	}
	version, err := strconv.ParseUint(string(versionBytes), 10, 31)
	if err != nil || version < 1 {
		return 0, ErrInvalidCiphertextKeyVersion
	}
	return version, nil
}
