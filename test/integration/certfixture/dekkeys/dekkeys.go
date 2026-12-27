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

// Package dekkeys writes the tenant key files of storage.dek_key_dir. It
// imports nothing of go-quicbaas, so the server's in-process tests use the
// same writer that prepares the integration cluster.
package dekkeys

import (
	"crypto/rand"
	"os"
	"path/filepath"
)

// Length is the length of a tenant key file, the only one go-qrdb's software
// key-wrap provider accepts.
const Length = 32

// Write creates dir and writes a fresh random key file into it for each
// tenant, named by the tenant ID and readable by its owner only. Every node of
// a cluster must hold the same files.
func Write(dir string, tenants ...string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, tenant := range tenants {
		key := make([]byte, Length)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, tenant), key, 0o600); err != nil {
			return err
		}
	}
	return nil
}
