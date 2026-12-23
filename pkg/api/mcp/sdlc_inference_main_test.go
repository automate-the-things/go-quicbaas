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

package mcp

import (
	"fmt"
	"os"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// TestMain installs the shipped sdlc.inference, as the module's start-up
// does: the software factory names no provider or model family of its own,
// and the SDLC operator tool tests bind projects whose reviewer independence is
// decided on them.
func TestMain(m *testing.M) {
	shipped := config.DefaultSDLCInference()
	inference := sdlc.Inference{}
	for _, p := range shipped.Providers {
		inference.Providers = append(inference.Providers, sdlc.InferenceProvider{
			ID: p.ID, Local: p.Local, ReviewerBackend: p.ReviewerBackend, DisplayName: p.DisplayName,
		})
	}
	for _, f := range shipped.Families {
		inference.Families = append(inference.Families, sdlc.ModelFamilyRule{
			Name: f.Name, Backends: f.Backends, Prefixes: f.Prefixes, RefusesReview: f.RefusesReview,
		})
	}
	if err := sdlc.UseInference(inference); err != nil {
		fmt.Fprintln(os.Stderr, "mcp tests: shipped sdlc.inference refused:", err)
		os.Exit(2)
	}
	os.Exit(m.Run())
}
