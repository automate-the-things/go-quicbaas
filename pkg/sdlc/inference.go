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
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// Inference — the providers and model families the factory is configured with
// =============================================================================
//
// THE FACTORY NAMES NO INFERENCE PROVIDER (row extract-software-factory). Which
// provider serves a local reviewer, which CLI drives it, and which backends and
// model names make up a model family are the node's configuration
// (sdlc.inference), installed once at start-up by UseInference. A factory with
// no provider configured refuses to start: every runner it owns spawns a model,
// and there is none to spawn.

// ErrNoInferenceProvider is the refusal of a factory configured with no
// inference provider.
var ErrNoInferenceProvider = errors.New("sdlc: no inference provider is configured (sdlc.inference.providers); the factory names none of its own")

// Inference is the factory's inference configuration.
type Inference struct {
	// Providers are the inference providers the factory's agents run on. At
	// least one.
	Providers []InferenceProvider

	// Families are the model families the independence rule is decided on.
	// Empty classifies no agent, so a binding that requires an independent
	// reviewer is refused every seat.
	Families []ModelFamilyRule
}

// InferenceProvider is one inference provider the factory's agents run on.
type InferenceProvider struct {
	// ID is the provider prefix a model reference names: "<id>/<model>".
	ID string

	// Local marks a provider whose models run on a model server the fleet
	// operates. A review seat whose agent runs ReviewerBackend on one of its
	// models is handed the seat's endpoint as its only provider.
	Local bool

	// ReviewerBackend is the CLI a reviewer on this local provider's models
	// runs on. Required when Local.
	ReviewerBackend string

	// DisplayName is what the reviewer's CLI shows for the endpoint. Empty
	// takes ID.
	DisplayName string
}

// ModelFamilyRule is one model family and what identifies it.
type ModelFamilyRule struct {
	// Name is the family, as a review record and ReviewPolicy.Reviewers name
	// it.
	Name string

	// Backends are the backend names whose sessions are always this family.
	// A runtime that runs any model belongs to no family's list: the family
	// of its session is its model's.
	Backends []string

	// Prefixes are the model-name prefixes of this family, matched against
	// the model reference and then against its bare name.
	Prefixes []string

	// RefusesReview marks a family that reviews nothing in this fleet,
	// whatever a binding's policy says (ReviewerFamilyRefusedError).
	RefusesReview bool
}

// Validate refuses a configuration the factory cannot run on.
func (inf Inference) Validate() error {
	if len(inf.Providers) == 0 {
		return ErrNoInferenceProvider
	}
	seen := make(map[string]bool, len(inf.Providers))
	for i, provider := range inf.Providers {
		field := "sdlc.inference.providers[" + strconv.Itoa(i) + "]"
		id := normalizeProviderID(provider.ID)
		switch {
		case id == "":
			return &InvalidInputError{Field: field + ".id", Message: "must name the provider prefix a model reference carries"}
		case strings.ContainsAny(id, "/ \t"):
			return &InvalidInputError{Field: field + ".id", Message: "must be one prefix, with no slash or space: " + strconv.Quote(provider.ID)}
		case seen[id]:
			return &InvalidInputError{Field: field + ".id", Message: "names provider " + strconv.Quote(id) + " twice"}
		}
		seen[id] = true
		if provider.Local && strings.TrimSpace(provider.ReviewerBackend) == "" {
			return &InvalidInputError{Field: field + ".reviewer_backend", Message: "must name the CLI a reviewer on this local provider runs on"}
		}
		if !provider.Local && strings.TrimSpace(provider.ReviewerBackend) != "" {
			return &InvalidInputError{Field: field + ".reviewer_backend", Message: "only a local provider is handed a reviewer's endpoint"}
		}
	}
	return inf.validateFamilies()
}

// validateFamilies refuses an unnamed, duplicated or empty family, and a
// backend two families both claim.
func (inf Inference) validateFamilies() error {
	names := make(map[string]bool, len(inf.Families))
	backends := make(map[string]string)
	for i, family := range inf.Families {
		field := "sdlc.inference.families[" + strconv.Itoa(i) + "]"
		name := strings.TrimSpace(family.Name)
		switch {
		case name == "":
			return &InvalidInputError{Field: field + ".name", Message: "must name the family"}
		case names[name]:
			return &InvalidInputError{Field: field + ".name", Message: "names family " + strconv.Quote(name) + " twice"}
		case len(family.Backends) == 0 && len(family.Prefixes) == 0:
			return &InvalidInputError{Field: field, Message: "family " + strconv.Quote(name) + " names no backend and no model prefix, so it classifies nothing"}
		}
		names[name] = true
		for _, backend := range family.Backends {
			backend = strings.TrimSpace(backend)
			if backend == "" {
				return &InvalidInputError{Field: field + ".backends", Message: "must not hold an empty backend"}
			}
			if other, ok := backends[backend]; ok {
				return &InvalidInputError{Field: field + ".backends", Message: "backend " + strconv.Quote(backend) + " is already family " + strconv.Quote(other)}
			}
			backends[backend] = name
		}
		if slices.Contains(family.Prefixes, "") {
			return &InvalidInputError{Field: field + ".prefixes", Message: "must not hold an empty prefix, which would match every model"}
		}
	}
	return nil
}

// installedInference is the configuration UseInference installed; nil before.
var installedInference atomic.Pointer[Inference]

// UseInference validates inf and installs it as the factory's inference
// configuration. The factory's start-up calls it before anything reads a
// family or a provider; a refusal is a start-up failure.
func UseInference(inf Inference) error {
	if err := inf.Validate(); err != nil {
		return err
	}
	installed := Inference{
		Providers: slices.Clone(inf.Providers),
		Families:  make([]ModelFamilyRule, len(inf.Families)),
	}
	for i, family := range inf.Families {
		installed.Families[i] = ModelFamilyRule{
			Name:          strings.TrimSpace(family.Name),
			Backends:      slices.Clone(family.Backends),
			Prefixes:      slices.Clone(family.Prefixes),
			RefusesReview: family.RefusesReview,
		}
	}
	installedInference.Store(&installed)
	return nil
}

// currentInference returns the installed configuration: before UseInference,
// one with no provider and no family, which classifies nothing and hands no
// reviewer an endpoint.
func currentInference() *Inference {
	if inf := installedInference.Load(); inf != nil {
		return inf
	}
	return &Inference{}
}

// Family returns the family of a backend/model pair, or empty when neither
// identifies one. The backend decides first, then the model reference, then
// its bare name.
func (inf *Inference) Family(backend, model string) string {
	backend = strings.TrimSpace(backend)
	for _, family := range inf.Families {
		if slices.Contains(family.Backends, backend) {
			return family.Name
		}
	}
	if family := inf.familyByPrefix(model); family != "" {
		return family
	}
	return inf.familyByPrefix(bareModelName(model))
}

// familyByPrefix returns the first family one of whose prefixes model starts
// with.
func (inf *Inference) familyByPrefix(model string) string {
	for _, family := range inf.Families {
		for _, prefix := range family.Prefixes {
			if strings.HasPrefix(model, prefix) {
				return family.Name
			}
		}
	}
	return ""
}

// RefusesReview reports whether family reviews nothing in this fleet.
func (inf *Inference) RefusesReview(family string) bool {
	if family == "" {
		return false
	}
	for _, rule := range inf.Families {
		if rule.Name == family {
			return rule.RefusesReview
		}
	}
	return false
}

// localReviewProvider returns the local provider agent reviews on: the one its
// model reference names, when that provider is local and the agent runs the
// provider's reviewer backend.
func (inf *Inference) localReviewProvider(agent orchestration.Agent) (InferenceProvider, bool) {
	id := string(orchestration.ModelProviderOf(agent.Model))
	if id == "" {
		return InferenceProvider{}, false
	}
	for _, provider := range inf.Providers {
		if normalizeProviderID(provider.ID) != id || !provider.Local {
			continue
		}
		if strings.TrimSpace(agent.Backend) != strings.TrimSpace(provider.ReviewerBackend) {
			return InferenceProvider{}, false
		}
		return provider, true
	}
	return InferenceProvider{}, false
}

// normalizeProviderID is a provider prefix as orchestration.ModelProviderOf
// reads one from a model reference.
func normalizeProviderID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}
