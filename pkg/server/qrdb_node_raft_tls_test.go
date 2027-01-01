//go:build !integration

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

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBuildQRDBConfig_PartialRaftTLSPathsAreRefused proves that a cluster node
// with some, but not all, of the Raft TLS paths does not start, and that the
// error names each key that is missing.
func TestBuildQRDBConfig_PartialRaftTLSPathsAreRefused(t *testing.T) {
	const ca, cert, key = "raft.tls_ca_file", "raft.tls_cert_file", "raft.tls_key_file"
	tests := []struct {
		name          string
		ca, cert, key string
		missing       []string
	}{
		{"CA missing", "", "cert.pem", "key.pem", []string{ca}},
		{"certificate missing", "ca.pem", "", "key.pem", []string{cert}},
		{"key missing", "ca.pem", "cert.pem", "", []string{key}},
		{"only CA", "ca.pem", "", "", []string{cert, key}},
		{"only certificate", "", "cert.pem", "", []string{ca, key}},
		{"only key", "", "", "key.pem", []string{ca, cert}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := clusterTestConfig()
			cfg.Raft.TLSCAFile, cfg.Raft.TLSCertFile, cfg.Raft.TLSKeyFile = tt.ca, tt.cert, tt.key

			qcfg, err := buildQRDBConfig(cfg, true)

			require.Nil(t, qcfg)
			var partial *RaftTLSPartialError
			require.ErrorAs(t, err, &partial)
			assert.Equal(t, tt.missing, partial.Missing)
			for _, k := range tt.missing {
				assert.Contains(t, err.Error(), k)
			}
		})
	}
}

// TestBuildQRDBConfig_WholeOrNoRaftTLSPathsAreAccepted proves that the three
// paths together, and none of them, both build a node configuration.
func TestBuildQRDBConfig_WholeOrNoRaftTLSPathsAreAccepted(t *testing.T) {
	cfg := clusterTestConfig()
	mustBuildQRDBConfig(t, cfg, true)

	cfg.Raft.TLSCAFile, cfg.Raft.TLSCertFile, cfg.Raft.TLSKeyFile = "ca.pem", "cert.pem", "key.pem"
	mustBuildQRDBConfig(t, cfg, true)
}
