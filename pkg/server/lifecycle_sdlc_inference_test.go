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
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// loadSDLCConfig loads a configuration file the way the daemon does, so the
// test sees what Loader.Load makes of the file's sdlc.inference lists (a list
// the file sets replaces the shipped one whole).
func loadSDLCConfig(t *testing.T, body string) *config.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.LoadFromFile(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

// restoreShippedInference puts the shipped inference back once the test is
// done, since UseInference installs for the whole process.
func restoreShippedInference(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if err := sdlc.UseInference(sdlcInferenceFromConfig(config.Default().SDLC.Inference)); err != nil {
			t.Errorf("restore the shipped inference: %v", err)
		}
	})
}

// The factory names no inference provider, so a node whose configuration file
// empties the list refuses to start the module, before it reaches for
// anything else.
func TestStartSDLC_RefusesNoInferenceProvider(t *testing.T) {
	restoreShippedInference(t)
	s := testReconcileServer(t)
	s.config = loadSDLCConfig(t, "sdlc:\n  enabled: true\n  inference:\n    providers: []\n")
	if len(s.config.SDLC.Inference.Providers) != 0 {
		t.Fatalf("the file's empty provider list did not replace the shipped one: %+v", s.config.SDLC.Inference.Providers)
	}

	err := s.startSDLC()
	var initErr *SDLCInitError
	if !errors.As(err, &initErr) || initErr.Component != "inference providers" {
		t.Fatalf("startSDLC with no inference provider = %v, want an SDLCInitError on the inference providers", err)
	}
	if !errors.Is(err, sdlc.ErrNoInferenceProvider) {
		t.Fatalf("startSDLC refusal %v does not carry ErrNoInferenceProvider", err)
	}
}

// A file's provider list replaces the shipped one whole, so a local provider
// the file names without a reviewer backend is refused at start-up; it does
// not inherit the shipped local provider's backend element by element.
func TestStartSDLC_RefusesAFileProviderThatInheritsNothing(t *testing.T) {
	restoreShippedInference(t)
	s := testReconcileServer(t)
	s.config = loadSDLCConfig(t, "sdlc:\n  enabled: true\n  inference:\n    providers:\n      - id: lab\n        local: true\n")
	want := []config.SDLCInferenceProvider{{ID: "lab", Local: true}}
	if !slices.Equal(s.config.SDLC.Inference.Providers, want) {
		t.Fatalf("providers = %+v, want the file's list %+v", s.config.SDLC.Inference.Providers, want)
	}

	err := s.startSDLC()
	var initErr *SDLCInitError
	if !errors.As(err, &initErr) || initErr.Component != "inference providers" {
		t.Fatalf("startSDLC with a local provider that names no reviewer backend = %v, want an SDLCInitError on the inference providers", err)
	}
}

// The shipped lists, and a file's list that replaces one, pass the check, so
// start-up goes on to the next collaborator (here absent: the qrdb node).
func TestStartSDLC_FileInferencePasses(t *testing.T) {
	restoreShippedInference(t)
	for name, body := range map[string]string{
		"the shipped lists":        "sdlc:\n  enabled: true\n",
		"a replaced provider list": "sdlc:\n  enabled: true\n  inference:\n    providers:\n      - id: lab\n",
	} {
		t.Run(name, func(t *testing.T) {
			s := testReconcileServer(t)
			s.config = loadSDLCConfig(t, body)

			err := s.startSDLC()
			var initErr *SDLCInitError
			if !errors.As(err, &initErr) || initErr.Component != "qrdb node" {
				t.Fatalf("startSDLC = %v, want it past the inference check and refused on the qrdb node", err)
			}
		})
	}
}

// A start-up that fails leaves the live factory's inference alone: the new
// configuration is checked first but installed only when the runtime goes
// live, so a failed start cannot swap the review policy under a running
// factory.
func TestStartSDLC_FailedStartKeepsTheLiveInference(t *testing.T) {
	restoreShippedInference(t)
	live := config.Default().SDLC.Inference
	live.Families = append(live.Families, config.SDLCModelFamily{Name: "acme", Backends: []string{"acme-cli"}})
	if err := sdlc.UseInference(sdlcInferenceFromConfig(live)); err != nil {
		t.Fatalf("install the live inference: %v", err)
	}

	s := testReconcileServer(t)
	s.config = loadSDLCConfig(t, "sdlc:\n  enabled: true\n  inference:\n    families:\n      - name: zeta\n        backends: [zeta-cli]\n")
	var initErr *SDLCInitError
	if err := s.startSDLC(); !errors.As(err, &initErr) || initErr.Component != "qrdb node" {
		t.Fatalf("startSDLC = %v, want it refused on the qrdb node", err)
	}
	if got := sdlc.ModelFamily("acme-cli", ""); got != "acme" {
		t.Fatalf("after a failed start the live family of acme-cli is %q, want acme kept", got)
	}
	if got := sdlc.ModelFamily("zeta-cli", ""); got == "zeta" {
		t.Fatalf("a failed start installed its families (zeta-cli answers %q)", got)
	}
}

// Every field of sdlc.inference reaches the module.
func TestSDLCInferenceFromConfig(t *testing.T) {
	got := sdlcInferenceFromConfig(config.SDLCInference{
		Providers: []config.SDLCInferenceProvider{{ID: "lab", Local: true, ReviewerBackend: "lab-cli", DisplayName: "Lab"}},
		Families:  []config.SDLCModelFamily{{Name: "acme", Backends: []string{"acme-cli"}, Prefixes: []string{"acme-"}, RefusesReview: true}},
	})
	if len(got.Providers) != 1 || got.Providers[0] != (sdlc.InferenceProvider{ID: "lab", Local: true, ReviewerBackend: "lab-cli", DisplayName: "Lab"}) {
		t.Fatalf("providers = %+v", got.Providers)
	}
	if len(got.Families) != 1 || got.Families[0].Name != "acme" || !got.Families[0].RefusesReview ||
		len(got.Families[0].Backends) != 1 || got.Families[0].Backends[0] != "acme-cli" ||
		len(got.Families[0].Prefixes) != 1 || got.Families[0].Prefixes[0] != "acme-" {
		t.Fatalf("families = %+v", got.Families)
	}
}
