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

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoaderBindsRaftTLSFileEnv pins the QUICBAAS_RAFT_TLS_CERT_FILE,
// QUICBAAS_RAFT_TLS_KEY_FILE and QUICBAAS_RAFT_TLS_CA_FILE bindings: a set
// variable names the node's Raft TLS file, and an empty one keeps the file
// the configuration already names.
func TestLoaderBindsRaftTLSFileEnv(t *testing.T) {
	const (
		certFile = "/etc/quicbaas/certs/node1.crt"
		keyFile  = "/etc/quicbaas/certs/node1.key"
		caFile   = "/etc/quicbaas/certs/ca.crt"
	)

	t.Run("env sets each file", func(t *testing.T) {
		t.Setenv("QUICBAAS_RAFT_TLS_CERT_FILE", certFile)
		t.Setenv("QUICBAAS_RAFT_TLS_KEY_FILE", keyFile)
		t.Setenv("QUICBAAS_RAFT_TLS_CA_FILE", caFile)
		cfg := Default()
		require.NoError(t, NewLoader().applyEnvironmentOverrides(cfg))
		assert.Equal(t, certFile, cfg.Raft.TLSCertFile)
		assert.Equal(t, keyFile, cfg.Raft.TLSKeyFile)
		assert.Equal(t, caFile, cfg.Raft.TLSCAFile)
	})

	t.Run("empty env keeps the configured files", func(t *testing.T) {
		t.Setenv("QUICBAAS_RAFT_TLS_CERT_FILE", "")
		t.Setenv("QUICBAAS_RAFT_TLS_KEY_FILE", "")
		t.Setenv("QUICBAAS_RAFT_TLS_CA_FILE", "")
		cfg := Default()
		cfg.Raft.TLSCertFile = "/from/file/node.crt"
		cfg.Raft.TLSKeyFile = "/from/file/node.key"
		cfg.Raft.TLSCAFile = "/from/file/ca.crt"
		require.NoError(t, NewLoader().applyEnvironmentOverrides(cfg))
		assert.Equal(t, "/from/file/node.crt", cfg.Raft.TLSCertFile)
		assert.Equal(t, "/from/file/node.key", cfg.Raft.TLSKeyFile)
		assert.Equal(t, "/from/file/ca.crt", cfg.Raft.TLSCAFile)
	})

	t.Run("Load applies them", func(t *testing.T) {
		t.Setenv("QUICBAAS_RAFT_TLS_CERT_FILE", certFile)
		t.Setenv("QUICBAAS_RAFT_TLS_KEY_FILE", keyFile)
		t.Setenv("QUICBAAS_RAFT_TLS_CA_FILE", caFile)
		cfg, err := NewLoader().Load("")
		require.NoError(t, err)
		assert.Equal(t, certFile, cfg.Raft.TLSCertFile)
		assert.Equal(t, keyFile, cfg.Raft.TLSKeyFile)
		assert.Equal(t, caFile, cfg.Raft.TLSCAFile)
	})
}
