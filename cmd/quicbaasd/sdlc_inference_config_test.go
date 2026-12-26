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

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestInitConfig_SDLCInferenceListsReplaceTheShippedOnes pins that a
// provider or family list the daemon's file sets replaces the shipped list
// whole: an entry inherits no field of the shipped entry at its index.
func TestInitConfig_SDLCInferenceListsReplaceTheShippedOnes(t *testing.T) {
	t.Run("a set list inherits nothing from the shipped entry at its index", func(t *testing.T) {
		withDaemonConfigFile(t, `sdlc:
  inference:
    providers:
      - id: lab
    families:
      - name: acme
        backends: [acme-cli]
`)
		assert.Equal(t, []config.SDLCInferenceProvider{{ID: "lab"}}, cfg.SDLC.Inference.Providers)
		assert.Equal(t, []config.SDLCModelFamily{{Name: "acme", Backends: []string{"acme-cli"}}}, cfg.SDLC.Inference.Families)
	})

	t.Run("an empty provider list leaves no provider and the shipped families", func(t *testing.T) {
		withDaemonConfigFile(t, `sdlc:
  inference:
    providers: []
`)
		assert.Empty(t, cfg.SDLC.Inference.Providers)
		assert.Equal(t, config.DefaultSDLCInference().Families, cfg.SDLC.Inference.Families)
	})

	t.Run("a file that sets neither list keeps the shipped ones", func(t *testing.T) {
		withDaemonConfigFile(t, `sdlc:
  enabled: false
`)
		assert.Equal(t, config.DefaultSDLCInference(), cfg.SDLC.Inference)
	})
}
