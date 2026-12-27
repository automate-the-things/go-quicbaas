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
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// A factory configured with no inference provider is refused, and the refusal
// leaves the configuration it already runs on in place.
func TestUseInference_RefusesNoProvider(t *testing.T) {
	err := UseInference(Inference{Families: fixtureInference().Families})
	if !errors.Is(err, ErrNoInferenceProvider) {
		t.Fatalf("UseInference with no provider = %v, want ErrNoInferenceProvider", err)
	}
	if got := ModelFamily("codex", ""); got != ModelFamilyOpenAI {
		t.Fatalf("after a refused install ModelFamily(codex) = %q, want the fixture's %q", got, ModelFamilyOpenAI)
	}
}

// A prefix is validated trimmed, so it is installed trimmed: a model that
// starts with the prefix finds its family, and the family's refusal holds,
// and the caller's slice keeps what it was given.
func TestUseInference_InstallsPrefixesAsValidated(t *testing.T) {
	prefixes := []string{" acme- "}
	withInference(t, Inference{
		Providers: []InferenceProvider{{ID: "hosted"}},
		Families:  []ModelFamilyRule{{Name: "acme", Prefixes: prefixes, RefusesReview: true}},
	})
	if got := ModelFamily("opencode", "acme-large"); got != "acme" {
		t.Fatalf("ModelFamily(opencode, acme-large) = %q, want acme", got)
	}
	if !currentInference().refusesReview("acme") {
		t.Fatal("family acme installed with refuses_review does not refuse review")
	}
	if prefixes[0] != " acme- " {
		t.Fatalf("UseInference wrote the caller's prefix: %q", prefixes[0])
	}
}

func TestInferenceValidate_Refusals(t *testing.T) {
	local := InferenceProvider{ID: "lab", Local: true, ReviewerBackend: ReviewerBackendOpencode}
	family := ModelFamilyRule{Name: "acme", Prefixes: []string{"acme-"}}
	cases := map[string]struct {
		inf   Inference
		field string
	}{
		"empty id":              {Inference{Providers: []InferenceProvider{{ID: " "}}}, "sdlc.inference.providers[0].id"},
		"id with slash":         {Inference{Providers: []InferenceProvider{{ID: "a/b"}}}, "sdlc.inference.providers[0].id"},
		"duplicate id":          {Inference{Providers: []InferenceProvider{local, {ID: "LAB"}}}, "sdlc.inference.providers[1].id"},
		"local with no backend": {Inference{Providers: []InferenceProvider{{ID: "lab", Local: true}}}, "sdlc.inference.providers[0].reviewer_backend"},
		// A CLI that does not route by the model's provider would take the
		// seat and ignore the endpoint it is handed.
		"local on a backend handed no endpoint": {Inference{Providers: []InferenceProvider{{ID: "lab", Local: true, ReviewerBackend: "lab-cli"}}}, "sdlc.inference.providers[0].reviewer_backend"},
		"hosted with a backend":                 {Inference{Providers: []InferenceProvider{{ID: "hosted", ReviewerBackend: "x"}}}, "sdlc.inference.providers[0].reviewer_backend"},
		"unnamed family":                        {Inference{Providers: []InferenceProvider{local}, Families: []ModelFamilyRule{{Prefixes: []string{"x"}}}}, "sdlc.inference.families[0].name"},
		"duplicate family":                      {Inference{Providers: []InferenceProvider{local}, Families: []ModelFamilyRule{family, family}}, "sdlc.inference.families[1].name"},
		"family classifying none":               {Inference{Providers: []InferenceProvider{local}, Families: []ModelFamilyRule{{Name: "acme"}}}, "sdlc.inference.families[0]"},
		"backend in two families": {Inference{Providers: []InferenceProvider{local}, Families: []ModelFamilyRule{
			{Name: "a", Backends: []string{"cli"}}, {Name: "b", Backends: []string{"cli"}}}}, "sdlc.inference.families[1].backends"},
		"empty backend": {Inference{Providers: []InferenceProvider{local}, Families: []ModelFamilyRule{
			{Name: "a", Backends: []string{" "}}}}, "sdlc.inference.families[0].backends"},
		"empty prefix": {Inference{Providers: []InferenceProvider{local}, Families: []ModelFamilyRule{
			{Name: "a", Prefixes: []string{""}}}}, "sdlc.inference.families[0].prefixes"},
		"blank prefix": {Inference{Providers: []InferenceProvider{local}, Families: []ModelFamilyRule{
			{Name: "a", Prefixes: []string{" "}}}}, "sdlc.inference.families[0].prefixes"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var invalid *InvalidInputError
			if err := tc.inf.Validate(); !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Fatalf("Validate = %v, want an InvalidInputError on %s", err, tc.field)
			}
		})
	}
	if err := fixtureInference().Validate(); err != nil {
		t.Fatalf("the shipped configuration is refused: %v", err)
	}
}

// A reviewer on a CONFIGURED local provider is handed its endpoint under that
// provider's name; the provider the shipped configuration names is nothing to
// the factory once it is not configured.
func TestReviewRouting_ConfiguredLocalProvider(t *testing.T) {
	withInference(t, Inference{Providers: []InferenceProvider{
		{ID: "lab", Local: true, ReviewerBackend: ReviewerBackendOpencode, DisplayName: "Lab"},
	}})
	agent := orchestration.Agent{ID: "lab-reviewer", Backend: ReviewerBackendOpencode, Model: "lab/review-x"}
	if !ReviewsOnLocalModel(agent) {
		t.Fatal("an opencode reviewer on the configured local provider does not review on a local model")
	}
	shipped := orchestration.Agent{ID: "q8", Backend: ReviewerBackendOpencode, Model: localProviderOllama + "/review-q8"}
	if ReviewsOnLocalModel(shipped) {
		t.Fatal("a provider the configuration does not name is treated as local")
	}
	wrongCLI := orchestration.Agent{ID: "other", Backend: "other-cli", Model: "lab/review-x"}
	if ReviewsOnLocalModel(wrongCLI) {
		t.Fatal("an agent not running the provider's reviewer backend is handed an endpoint")
	}

	req := &orchestration.SpawnSessionRequest{}
	if err := placeReviewer(req, ReviewerConfig{Endpoint: "http://lab.example:8080"}, agent); err != nil {
		t.Fatalf("placeReviewer: %v", err)
	}
	var config struct {
		Model    string                     `json:"model"`
		Enabled  []string                   `json:"enabled_providers"`
		Provider map[string]json.RawMessage `json:"provider"`
	}
	if err := json.Unmarshal([]byte(req.Env[opencodeConfigEnv]), &config); err != nil {
		t.Fatalf("the reviewer's provider config does not decode: %v", err)
	}
	if config.Model != "lab/review-x" || len(config.Enabled) != 1 || config.Enabled[0] != "lab" {
		t.Fatalf("model %q on providers %v, want lab/review-x on [lab] only", config.Model, config.Enabled)
	}
	if raw, ok := config.Provider["lab"]; !ok || !strings.Contains(string(raw), `"Lab (review endpoint)"`) ||
		!strings.Contains(string(raw), `"http://lab.example:8080/v1"`) {
		t.Fatalf("provider block %s does not point the configured provider at the endpoint", raw)
	}
}

// With no local provider configured no reviewer is handed an endpoint, and a
// seat that carries one is refused.
func TestReviewRouting_NoLocalProvider(t *testing.T) {
	withInference(t, Inference{Providers: []InferenceProvider{{ID: "hosted"}}})
	agent := orchestration.Agent{ID: "q8", Backend: ReviewerBackendOpencode, Model: localProviderOllama + "/review-q8"}
	if ReviewsOnLocalModel(agent) {
		t.Fatal("a reviewer reviews on a local model with no local provider configured")
	}
	req := &orchestration.SpawnSessionRequest{}
	if err := placeReviewer(req, ReviewerConfig{}, agent); err != nil {
		t.Fatalf("placeReviewer of a seat with no endpoint: %v", err)
	}
	if _, ok := req.Env[opencodeConfigEnv]; ok {
		t.Fatal("a reviewer was handed a provider config with no local provider configured")
	}
	seat := ReviewerConfig{Agent: agent.ID, Endpoint: "http://lab.example:8080"}
	var invalid *InvalidInputError
	if err := seat.checkEndpointFor("reviewer", agent); !errors.As(err, &invalid) || invalid.Field != "reviewer.endpoint" {
		t.Fatalf("checkEndpointFor = %v, want the endpoint refused", err)
	}
}

// Families come from the configuration alone: with another table installed a
// backend the shipped one classifies has no family, and the configured
// refusal is the one that holds.
func TestModelFamily_FromConfiguration(t *testing.T) {
	withInference(t, Inference{
		Providers: []InferenceProvider{{ID: "hosted"}},
		Families: []ModelFamilyRule{
			{Name: "acme", Backends: []string{"acme-cli"}, Prefixes: []string{"acme-"}, RefusesReview: true},
			{Name: "zeta", Prefixes: []string{"zeta/"}},
		},
	})
	cases := []struct{ backend, model, want string }{
		{"acme-cli", "", "acme"},
		{"opencode", "acme-large", "acme"},
		{"opencode", "hosted/acme-large", "acme"},
		{"opencode", "zeta/small", "zeta"},
		{"claude", "claude-opus-5-5", ""},
		{"codex", "gpt-5", ""},
	}
	for _, tc := range cases {
		if got := ModelFamily(tc.backend, tc.model); got != tc.want {
			t.Errorf("ModelFamily(%q, %q) = %q, want %q", tc.backend, tc.model, got, tc.want)
		}
	}
	inf := currentInference()
	if !inf.refusesReview("acme") || inf.refusesReview("zeta") || inf.refusesReview(ModelFamilyAnthropic) || inf.refusesReview("") {
		t.Fatal("RefusesReview does not follow the configured families")
	}
	if got := (&Inference{}).family("claude", "claude-opus-5-5"); got != "" {
		t.Fatalf("an empty configuration classifies %q", got)
	}
}
