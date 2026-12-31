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
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// RaftTLSPartialError reports that some, but not all, of the Raft TLS paths
// are configured. The three name one identity, so a node takes them together
// or provisions its own.
type RaftTLSPartialError struct {
	// Missing lists the configuration keys that are not set.
	Missing []string
}

// Error implements error.
func (e *RaftTLSPartialError) Error() string {
	return "the Raft TLS paths are set only in part; missing: " + strings.Join(e.Missing, ", ")
}

// checkRaftTLSPaths returns a *RaftTLSPartialError when one or two of the
// three Raft TLS paths are set.
func checkRaftTLSPaths(cfg *config.RaftConfig) error {
	paths := [...]struct{ key, value string }{
		{"raft.tls_ca_file", cfg.TLSCAFile},
		{"raft.tls_cert_file", cfg.TLSCertFile},
		{"raft.tls_key_file", cfg.TLSKeyFile},
	}
	var missing []string
	for _, p := range paths {
		if p.value == "" {
			missing = append(missing, p.key)
		}
	}
	if len(missing) == 0 || len(missing) == len(paths) {
		return nil
	}
	return &RaftTLSPartialError{Missing: missing}
}
