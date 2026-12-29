//go:build !integration && raft && local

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

// server_coverage_boost5_test.go targets the three remaining
// buildEmbeddedFleetNodeBackends factory branches (claude / codex / opencode)
// and a handful of small uncovered helpers. Existing tests only exercise
// the ollama factory; adding the others walks the lambdas at
// embedded_fleet_node.go:375, 384, 393.

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// =============================================================================
// buildEmbeddedFleetNodeBackends — per-backend factory coverage
//
// Each factory closure in the map is dispatched by kind. Calling
// buildEmbeddedFleetNodeBackends with the kind name triggers the matching
// closure and the associated orchestration backend constructor.
// =============================================================================

func TestBoost5_BuildEmbeddedAgentBackends_ClaudeFactory(t *testing.T) {
	t.Parallel()

	log := makeNoopLogger()
	backends, err := buildEmbeddedFleetNodeBackends([]string{"claude"}, "", container.SandboxNetworkDefault, container.SandboxSecurity{}, nil, log)
	require.NoError(t, err)
	_, ok := backends["claude"]
	assert.True(t, ok, "claude factory must register a 'claude' backend")
}

func TestBoost5_BuildEmbeddedAgentBackends_CodexFactory(t *testing.T) {
	t.Parallel()

	log := makeNoopLogger()
	backends, err := buildEmbeddedFleetNodeBackends([]string{"codex"}, "", container.SandboxNetworkDefault, container.SandboxSecurity{}, nil, log)
	require.NoError(t, err)
	_, ok := backends["codex"]
	assert.True(t, ok, "codex factory must register a 'codex' backend")
}

func TestBoost5_BuildEmbeddedAgentBackends_OpenCodeFactory(t *testing.T) {
	t.Parallel()

	log := makeNoopLogger()
	backends, err := buildEmbeddedFleetNodeBackends([]string{"opencode"}, "", container.SandboxNetworkDefault, container.SandboxSecurity{}, nil, log)
	require.NoError(t, err)
	_, ok := backends["opencode"]
	assert.True(t, ok, "opencode factory must register an 'opencode' backend")
}

func TestBoost5_BuildEmbeddedAgentBackends_AllSupportedKinds(t *testing.T) {
	t.Parallel()

	log := makeNoopLogger()
	backends, err := buildEmbeddedFleetNodeBackends(
		[]string{"ollama", "claude", "codex", "opencode"},
		"http://127.0.0.1:11434",
		container.SandboxNetworkDefault,
		container.SandboxSecurity{},
		nil,
		log,
	)
	require.NoError(t, err)
	for _, kind := range []string{"ollama", "claude", "codex", "opencode"} {
		_, ok := backends[kind]
		assert.True(t, ok, "expected backend %q to be registered", kind)
	}
}

// TestBoost5_BuildEmbeddedAgentBackends_OllamaBlankURLRefused pins that a
// blank Ollama URL is a typed configuration error naming the key, not a
// silent dial of a guessed local endpoint: the defaults layer supplies the
// URL, so a blank one reaching here is the operator's explicit blank.
func TestBoost5_BuildEmbeddedAgentBackends_OllamaBlankURLRefused(t *testing.T) {
	t.Parallel()

	log := makeNoopLogger()
	for _, blank := range []string{"", "   "} {
		_, err := buildEmbeddedFleetNodeBackends([]string{"ollama"}, blank, container.SandboxNetworkDefault, container.SandboxSecurity{}, nil, log)
		require.ErrorIs(t, err, config.ErrUpstreamEndpointMissing)
		var missing *config.UpstreamEndpointMissingError
		require.ErrorAs(t, err, &missing)
		assert.Equal(t, "server.embedded_fleet_node.ollama_url", missing.Key)
	}
}
