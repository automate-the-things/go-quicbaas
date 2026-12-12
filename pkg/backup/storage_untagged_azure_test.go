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

//go:build !azureblob

package backup

import (
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestNewStorageBackend_UntaggedAzureNotCompiled proves a build without the
// azureblob tag reports the "azure" backend as not compiled into this build,
// not as an unknown backend name: the name is valid, only the provider is
// missing.
func TestNewStorageBackend_UntaggedAzureNotCompiled(t *testing.T) {
	// An account key generated for this run: the untagged build refuses the
	// backend before it reads the key, so its value does not matter.
	keyBytes := make([]byte, 64)
	_, err := rand.Read(keyBytes)
	require.NoError(t, err)
	accountKey := base64.StdEncoding.EncodeToString(keyBytes)

	backend, err := NewStorageBackend(&Config{
		StorageBackend: "azure",
		StorageConfig: map[string]string{
			"endpoint":     "http://127.0.0.1:1/devstoreaccount1",
			"container":    "backups",
			"account_name": "devstoreaccount1",
			"account_key":  accountKey,
			"use_emulator": "true",
		},
	})
	require.Error(t, err)
	require.Nil(t, backend)
	require.Contains(t, err.Error(), "(not compiled into this build; build with its storage tag)")
	require.NotContains(t, err.Error(), "(supported: ")
}
