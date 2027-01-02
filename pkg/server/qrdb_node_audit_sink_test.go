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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// TestNewQRDBAuditSink_LogNamesTheChainAsItIs: the startup line an operator
// reads to confirm the durable audit chain names its hash, SHA-256, and
// claims no keyed one.
func TestNewQRDBAuditSink_LogNamesTheChainAsItIs(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "server.log")
	log, err := logger.New(logger.LogConfig{Level: "info", Format: "json", Output: "file", File: logPath})
	require.NoError(t, err)
	s := &Server{config: &config.Config{}, logger: log}
	s.config.Storage.DataDir = t.TempDir()

	sink, _ := s.newQRDBAuditSink()
	require.NoError(t, sink.Close())

	out, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Contains(t, string(out), "qrdb node audit sink: SHA-256 hash-chained file logger")
	assert.NotContains(t, string(out), "HMAC")
}
