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

package sdlc

import (
	"fmt"
	"os"
	"testing"
)

// The package's tests run on the inference configuration the node ships
// (config.DefaultSDLCInference): the factory names no provider or family of
// its own, so the fixtures name them here.
const (
	ModelFamilyAnthropic    = "anthropic"
	ModelFamilyOpenAI       = "openai"
	ModelFamilyQwen         = "qwen"
	ReviewerBackendOpencode = "opencode"
	localProviderOllama     = "ollama"
)

// fixtureInference is the shipped sdlc.inference.
func fixtureInference() Inference {
	return Inference{
		Providers: []InferenceProvider{
			{ID: localProviderOllama, Local: true, ReviewerBackend: ReviewerBackendOpencode, DisplayName: "Ollama"},
		},
		Families: []ModelFamilyRule{
			{Name: ModelFamilyAnthropic, Backends: []string{"claude", "claude-code"}, Prefixes: []string{"anthropic/", "claude-"}, RefusesReview: true},
			{Name: ModelFamilyOpenAI, Backends: []string{"codex"}, Prefixes: []string{"openai/", "gpt-"}},
			{Name: ModelFamilyQwen, Backends: []string{"qwen"}, Prefixes: []string{"qwen/", "qwen", "review-"}},
		},
	}
}

func TestMain(m *testing.M) {
	if err := UseInference(fixtureInference()); err != nil {
		fmt.Fprintln(os.Stderr, "sdlc tests: fixture inference refused:", err)
		os.Exit(2)
	}
	os.Exit(m.Run())
}

// withInference installs inf for one test and restores the fixture after. A
// test that calls it must not run in parallel: the configuration is the
// process's.
func withInference(t *testing.T, inf Inference) {
	t.Helper()
	if err := UseInference(inf); err != nil {
		t.Fatalf("UseInference: %v", err)
	}
	t.Cleanup(func() {
		if err := UseInference(fixtureInference()); err != nil {
			t.Fatalf("restore fixture inference: %v", err)
		}
	})
}
