// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

// Package profile is the engine's side of an engine profile: a bundle of
// task sources, validators, job runners, hooks, observers and prompt sets
// that gives the orchestration engine one kind of work. The SDLC is the
// first. This package never imports a profile.
//
// An engine profile is not the "SDLC profile" of docs/sdlc, which is one
// project's artifact-chain setting.
package profile

import (
	"cmp"
	"maps"
	"slices"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/prompts"
)

// Registrations is what an engine profile adds to the engine's registries.
// Role charters and fault classes are not here: their registries are written
// only from package init functions.
type Registrations struct {
	TaskSources         map[orchestration.TaskSourceKind]orchestration.TaskSource
	Validators          map[string]orchestration.ValidatorFunc
	JobRunners          []orchestration.JobRunner
	JobHooks            map[string]orchestration.JobLifecycleHooks
	ConclusionObservers map[string]orchestration.TaskConclusionObserver
	PromptSets          []prompts.SetSpec
}

// registered holds each profile's one registration outcome in this process.
var registered = struct {
	mu       sync.Mutex
	outcomes map[string]error
}{outcomes: map[string]error{}}

// Register adds r to the engine's registries under the profile's name, once
// per process: the registries are process-global and append-only, while a
// server may start and stop many times. A later call for the same name
// returns the first call's outcome and ignores r, so what a profile registers
// must read its live state and hold none.
func Register(name string, r Registrations) error {
	if name == "" {
		return &NameRequiredError{}
	}
	registered.mu.Lock()
	defer registered.mu.Unlock()
	if err, done := registered.outcomes[name]; done {
		return err
	}
	err := r.apply(name)
	registered.outcomes[name] = err
	return err
}

// apply registers everything in r and stops at the first refusal.
func (r Registrations) apply(name string) error {
	refused := func(component string, cause error) error {
		return &RegistrationError{Profile: name, Component: component, Cause: cause}
	}
	for _, kind := range sortedKeys(r.TaskSources) {
		if err := orchestration.RegisterTaskSource(kind, r.TaskSources[kind]); err != nil {
			return refused("task source "+string(kind), err)
		}
	}
	for _, kind := range sortedKeys(r.Validators) {
		if err := orchestration.RegisterValidator(kind, r.Validators[kind]); err != nil {
			return refused("validator "+kind, err)
		}
	}
	for _, runner := range r.JobRunners {
		if err := orchestration.RegisterJobRunner(runner); err != nil {
			return refused("job runner", err)
		}
	}
	for _, hook := range sortedKeys(r.JobHooks) {
		if err := orchestration.RegisterJobHooks(hook, r.JobHooks[hook]); err != nil {
			return refused("job hooks "+hook, err)
		}
	}
	for _, observer := range sortedKeys(r.ConclusionObservers) {
		if err := orchestration.RegisterTaskConclusionObserver(observer, r.ConclusionObservers[observer]); err != nil {
			return refused("task conclusion observer "+observer, err)
		}
	}
	for _, spec := range r.PromptSets {
		if _, err := prompts.RegisterSet(spec); err != nil {
			return refused("prompt set", err)
		}
	}
	return nil
}

func sortedKeys[K cmp.Ordered, V any](m map[K]V) []K {
	return slices.Sorted(maps.Keys(m))
}
