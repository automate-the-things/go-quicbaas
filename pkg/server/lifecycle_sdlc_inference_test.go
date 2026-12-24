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
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// The factory names no inference provider, so a node that configures none
// refuses to start the module, before it reaches for anything else.
func TestStartSDLC_RefusesNoInferenceProvider(t *testing.T) {
	s := testReconcileServer(t)
	s.config = config.Default()
	s.config.SDLC.Enabled = true
	s.config.SDLC.Inference.Providers = nil

	err := s.startSDLC()
	var initErr *SDLCInitError
	if !errors.As(err, &initErr) || initErr.Component != "inference providers" {
		t.Fatalf("startSDLC with no inference provider = %v, want an SDLCInitError on the inference providers", err)
	}
	if !errors.Is(err, sdlc.ErrNoInferenceProvider) {
		t.Fatalf("startSDLC refusal %v does not carry ErrNoInferenceProvider", err)
	}
}

// The shipped providers pass the check, so start-up goes on to the next
// collaborator (here absent: the qrdb node).
func TestStartSDLC_ShippedInferencePasses(t *testing.T) {
	s := testReconcileServer(t)
	s.config = config.Default()
	s.config.SDLC.Enabled = true

	err := s.startSDLC()
	var initErr *SDLCInitError
	if !errors.As(err, &initErr) || initErr.Component != "qrdb node" {
		t.Fatalf("startSDLC with the shipped inference = %v, want it past the inference check and refused on the qrdb node", err)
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
