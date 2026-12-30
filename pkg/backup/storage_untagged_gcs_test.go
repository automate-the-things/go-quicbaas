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

//go:build !gcpstorage

package backup

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestNewStorageBackend_UntaggedGCSNotCompiled proves a build without the
// gcpstorage tag reports the "gcs" backend as not compiled into this build,
// not as an unknown backend name: the name is valid, only the provider is
// missing.
func TestNewStorageBackend_UntaggedGCSNotCompiled(t *testing.T) {
	backend, err := NewStorageBackend(&Config{
		StorageBackend: "gcs",
		StorageConfig: map[string]string{
			"endpoint":     "http://127.0.0.1:1/storage/v1/",
			"bucket":       "backups",
			"project_id":   "test-project",
			"use_emulator": "true",
		},
	})
	require.Error(t, err)
	require.Nil(t, backend)
	require.Contains(t, err.Error(), "(not compiled into this build; build with its storage tag)")
	require.NotContains(t, err.Error(), "(supported: ")
}
