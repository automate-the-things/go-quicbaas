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

//go:build awss3 || azureblob || minio

package backup

import (
	"os"
	"path/filepath"
	"testing"

	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"
	"github.com/stretchr/testify/require"
)

// credentialFiles writes an object-store credential to owner-only (0600)
// files in a test directory and returns their references, the only way a
// backup config supplies a credential. An empty key leaves KeyFile unset (an
// Azure account key is a secret alone).
func credentialFiles(t *testing.T, key, secret string) qrdbstorage.ObjStoreCredentialFiles {
	t.Helper()
	dir := t.TempDir()
	var files qrdbstorage.ObjStoreCredentialFiles
	if key != "" {
		files.KeyFile = filepath.Join(dir, "access_key")
		require.NoError(t, os.WriteFile(files.KeyFile, []byte(key), 0o600))
	}
	files.SecretFile = filepath.Join(dir, "secret_key")
	require.NoError(t, os.WriteFile(files.SecretFile, []byte(secret), 0o600))
	return files
}
