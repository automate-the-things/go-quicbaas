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
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// loadSDLCInferenceFile loads a configuration file holding body.
func loadSDLCInferenceFile(t *testing.T, body string) *Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := LoadFromFile(path)
	if err != nil {
		t.Fatalf("LoadFromFile: %v", err)
	}
	return cfg
}

// A list the file sets replaces the shipped one whole: the file's provider
// and family inherit none of the fields of the shipped entries at their index.
func TestLoad_SDLCInferenceListsReplaceTheShippedOnes(t *testing.T) {
	cfg := loadSDLCInferenceFile(t, `sdlc:
  inference:
    providers:
      - id: lab
        local: true
        reviewer_backend: opencode
    families:
      - name: acme
        prefixes: [acme-]
`)
	wantProviders := []SDLCInferenceProvider{{ID: "lab", Local: true, ReviewerBackend: "opencode"}}
	if !reflect.DeepEqual(cfg.SDLC.Inference.Providers, wantProviders) {
		t.Fatalf("providers = %+v, want %+v", cfg.SDLC.Inference.Providers, wantProviders)
	}
	wantFamilies := []SDLCModelFamily{{Name: "acme", Prefixes: []string{"acme-"}}}
	if !reflect.DeepEqual(cfg.SDLC.Inference.Families, wantFamilies) {
		t.Fatalf("families = %+v, want %+v", cfg.SDLC.Inference.Families, wantFamilies)
	}
}

// An empty list in the file is no providers, which the module refuses, and a
// file that sets neither list keeps the shipped ones.
func TestLoad_SDLCInferenceEmptyAndAbsentLists(t *testing.T) {
	empty := loadSDLCInferenceFile(t, "sdlc:\n  inference:\n    providers: []\n")
	if len(empty.SDLC.Inference.Providers) != 0 {
		t.Fatalf("providers: [] loaded as %+v", empty.SDLC.Inference.Providers)
	}
	if !reflect.DeepEqual(empty.SDLC.Inference.Families, DefaultSDLCInference().Families) {
		t.Fatalf("families the file does not set = %+v, want the shipped ones", empty.SDLC.Inference.Families)
	}
	absent := loadSDLCInferenceFile(t, "sdlc:\n  enabled: false\n")
	if !reflect.DeepEqual(absent.SDLC.Inference, DefaultSDLCInference()) {
		t.Fatalf("inference with no list set = %+v, want the shipped one", absent.SDLC.Inference)
	}
}

// SaveToFile writes every inference key Load reads back, the snake-case ones
// included.
func TestSaveToFile_SDLCInferenceRoundTrips(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SDLC.Inference = SDLCInference{
		Providers: []SDLCInferenceProvider{{ID: "lab", Local: true, ReviewerBackend: "opencode", DisplayName: "Lab"}},
		Families:  []SDLCModelFamily{{Name: "acme", Backends: []string{"acme-cli"}, Prefixes: []string{"acme-"}, RefusesReview: true}},
	}
	path := filepath.Join(t.TempDir(), "saved.yaml")
	if err := NewLoader().SaveToFile(cfg, path); err != nil {
		t.Fatalf("SaveToFile: %v", err)
	}
	loaded, err := LoadFromFile(path)
	if err != nil {
		t.Fatalf("LoadFromFile: %v", err)
	}
	if !reflect.DeepEqual(loaded.SDLC.Inference, cfg.SDLC.Inference) {
		t.Fatalf("inference after save and load = %+v, want %+v", loaded.SDLC.Inference, cfg.SDLC.Inference)
	}
}
