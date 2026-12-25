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
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// A backend validation accepts with surrounding space is installed as the
// session reports it, so the session finds its family.
func TestUseInference_InstallsBackendsAsValidated(t *testing.T) {
	withInference(t, Inference{
		Providers: []InferenceProvider{{ID: "hosted"}},
		Families:  []ModelFamilyRule{{Name: "acme", Backends: []string{" acme-cli "}}},
	})
	if got := ModelFamily("acme-cli", ""); got != "acme" {
		t.Fatalf("ModelFamily(acme-cli) = %q, want acme", got)
	}
}

// The local providers of the configuration are the ones the engine spawns on
// with no pooled account: a configured provider needs none, and one the
// configuration does not name as local is not local.
func TestUseInference_InstallsTheEnginesLocalProviders(t *testing.T) {
	withInference(t, Inference{Providers: []InferenceProvider{
		{ID: "Lab", Local: true, ReviewerBackend: ReviewerBackendOpencode},
		{ID: "hosted"},
	}})
	if orchestration.WorkerSpawnAccountAuto(ReviewerBackendOpencode, "lab/review-x") {
		t.Fatal("a reviewer on the configured local provider still resolves a pooled account")
	}
	for _, model := range []string{"hosted/x", localProviderOllama + "/review-q8"} {
		if !orchestration.WorkerSpawnAccountAuto(ReviewerBackendOpencode, model) {
			t.Fatalf("a spawn on %q needs no account, but the configuration names no such local provider", model)
		}
	}
}

// A seat's endpoint is honored or the spawn is refused: a stored endpoint the
// configuration no longer hands to the seat's agent, and a local seat with no
// endpoint, are both refused before a model is spawned.
func TestPlaceReviewer_RefusesAnEndpointTheConfigurationNoLongerHonors(t *testing.T) {
	agent := orchestration.Agent{ID: "lab-reviewer", Backend: ReviewerBackendOpencode, Model: "lab/review-x"}
	seat := ReviewerConfig{Name: "local", Endpoint: "http://lab.example:8080"}
	withInference(t, Inference{Providers: []InferenceProvider{{ID: "lab", Local: true, ReviewerBackend: ReviewerBackendOpencode}}})
	if err := placeReviewer(&orchestration.SpawnSessionRequest{}, seat, agent); err != nil {
		t.Fatalf("placeReviewer on the configuration the seat was bound against: %v", err)
	}

	cases := map[string]struct {
		inf   Inference
		seat  ReviewerConfig
		agent orchestration.Agent
		has   bool
	}{
		"provider no longer local": {Inference{Providers: []InferenceProvider{{ID: "lab"}}}, seat, agent, true},
		"agent off the reviewer backend": {
			Inference{Providers: []InferenceProvider{{ID: "lab", Local: true, ReviewerBackend: ReviewerBackendOpencode}}},
			seat, orchestration.Agent{ID: "lab-reviewer", Backend: "codex", Model: "lab/review-x"}, true,
		},
		"local seat with no endpoint": {
			Inference{Providers: []InferenceProvider{{ID: "lab", Local: true, ReviewerBackend: ReviewerBackendOpencode}}},
			ReviewerConfig{Name: "local"}, agent, false,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			withInference(t, tc.inf)
			req := &orchestration.SpawnSessionRequest{}
			err := placeReviewer(req, tc.seat, tc.agent)
			var mismatch *SeatEndpointMismatchError
			if !errors.As(err, &mismatch) || mismatch.HasEndpoint != tc.has || mismatch.Seat != "local" {
				t.Fatalf("placeReviewer = %v, want a SeatEndpointMismatchError (endpoint %v) on seat local", err, tc.has)
			}
			if !errors.Is(err, ErrReview) {
				t.Fatalf("refusal %v does not carry ErrReview", err)
			}
			if _, ok := req.Env[opencodeConfigEnv]; ok {
				t.Fatal("a refused reviewer was handed a provider config")
			}
		})
	}
}

// The inference configuration is installed and validated, never queried from
// outside the package: its only exported method is Validate.
func TestInference_ExportsOnlyValidate(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeOf(Inference{}), reflect.TypeOf(&Inference{})} {
		var methods []string
		for i := range typ.NumMethod() {
			methods = append(methods, typ.Method(i).Name)
		}
		if !slices.Equal(methods, []string{"Validate"}) {
			t.Fatalf("%v exports %v, want only Validate", typ, methods)
		}
	}
}
