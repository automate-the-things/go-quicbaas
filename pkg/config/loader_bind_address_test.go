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
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoad_RefusesPerProtocolBindAddress proves the per-protocol bind
// overrides are not silently ignored. The embedded qrdb node binds every API
// listener (REST, gRPC, MCP) on server.host, so a server.<protocol>.bind_address
// never reached a listener: an operator who set one for private ingress got
// the shared host instead. Loading such a configuration is refused by name.
func TestLoad_PerProtocolBindAddressLoads(t *testing.T) {
	const yaml = `server:
  rest:
    enabled: true
    bind_address: 10.0.0.4
  grpc:
    enabled: true
    bind_address: 10.0.0.4
  mcp:
    enabled: true
    bind_address: 10.0.0.4
  unix:
    bind_address: 10.0.0.4
`
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte(yaml), 0o600))

	cfg, err := NewLoader().Load(path)
	assert.False(t, errors.Is(err, ErrRemovedKey), "the per-protocol bind_address keys are not removed: %v", err)
	require.NoError(t, err)

	assert.Equal(t, "10.0.0.4", cfg.Server.REST.BindAddress)
	assert.Equal(t, "10.0.0.4", cfg.Server.GRPC.BindAddress)
	assert.Equal(t, "10.0.0.4", cfg.Server.MCP.BindAddress)
	assert.Equal(t, "10.0.0.4", cfg.Server.Unix.BindAddress)

	host, conflictKey, ok := cfg.Server.NodeListenHost()
	assert.Equal(t, "10.0.0.4", host)
	assert.Equal(t, "", conflictKey)
	assert.True(t, ok)
}
