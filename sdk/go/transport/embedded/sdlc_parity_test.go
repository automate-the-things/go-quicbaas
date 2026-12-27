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

package embedded

import (
	"reflect"
	"sort"
	"testing"

	pkgsdlc "github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// TestSDLCEmbeddedHandlers_CarryEveryVerb pins that the in-process transport
// routes every verb the SDK declares.
//
// The verbs are read from the interface by reflection rather than listed; see
// the REST copy of this gate for why a hand-maintained list is the bug it
// exists to catch.
func TestSDLCEmbeddedHandlers_CarryEveryVerb(t *testing.T) {
	iface := reflect.TypeOf((*sdlc.Client)(nil)).Elem()
	verbs := make([]string, 0, iface.NumMethod())
	for i := 0; i < iface.NumMethod(); i++ {
		verbs = append(verbs, iface.Method(i).Name)
	}
	sort.Strings(verbs)

	routed := 0
	for _, verb := range verbs {
		if _, ok := unaryHandlers["quicbaas.SDLC/"+verb]; !ok {
			t.Errorf("the embedded transport does not route quicbaas.SDLC/%s", verb)
			continue
		}
		routed++
	}
	if routed == 0 {
		t.Fatal("no SDLC verbs were checked; the gate would pass vacuously")
	}

	// The other direction: a handler the SDK cannot reach is dead code that
	// looks like surface.
	declared := make(map[string]bool, len(verbs))
	for _, verb := range verbs {
		declared[verb] = true
	}
	for key := range unaryHandlers {
		const prefix = "quicbaas.SDLC/"
		if len(key) <= len(prefix) || key[:len(prefix)] != prefix {
			continue
		}
		if !declared[key[len(prefix):]] {
			t.Errorf("the embedded transport routes %q, which the SDK interface does not declare", key)
		}
	}
}

// TestSDLCParity_BindingHooksRoundTrip proves the in-process hop carries the
// hook settings in both directions, that the two records share no slice, and
// that a binding without hooks converts to one without them.
func TestSDLCParity_BindingHooksRoundTrip(t *testing.T) {
	settings := func() sdlc.HookConfig {
		return sdlc.HookConfig{
			Format:    []string{"make fmt", "gofmt -l ."},
			Lint:      []string{"make vet", "make lint"},
			BugLabels: []string{"type:defect", "bug"},
			TestPaths: []string{"test/", "pkg/sdlc/testdata/"},
		}
	}
	want := settings()
	domainWant := pkgsdlc.HookConfig(settings())

	// Bind, read back, and bind what was read.
	sdk := &sdlc.ProjectBinding{ProjectID: "p1", Hooks: settings()}
	domain := sdlcBindingToDomain(sdk)
	if !reflect.DeepEqual(domain.Hooks, domainWant) {
		t.Fatalf("to the module: %+v, want %+v", domain.Hooks, domainWant)
	}
	read := sdlcBindingFromDomain(domain)
	if !reflect.DeepEqual(read.Hooks, want) {
		t.Fatalf("back to the SDK: %+v, want %+v", read.Hooks, want)
	}
	rebound := sdlcBindingToDomain(read)
	if !reflect.DeepEqual(rebound.Hooks, domainWant) {
		t.Fatalf("after a rebind: %+v, want %+v", rebound.Hooks, domainWant)
	}

	// Changing the source of a conversion leaves its copy as it was.
	for _, list := range [][]string{sdk.Hooks.Format, sdk.Hooks.Lint, sdk.Hooks.BugLabels, sdk.Hooks.TestPaths} {
		list[0] = "changed"
	}
	if !reflect.DeepEqual(domain.Hooks, domainWant) {
		t.Fatalf("the module's record shares a list with the SDK's: %+v", domain.Hooks)
	}
	for _, list := range [][]string{domain.Hooks.Format, domain.Hooks.Lint, domain.Hooks.BugLabels, domain.Hooks.TestPaths} {
		list[0] = "changed"
	}
	if !reflect.DeepEqual(read.Hooks, want) {
		t.Fatalf("the SDK's record shares a list with the module's: %+v", read.Hooks)
	}

	// A bind without hooks clears them; an empty list stays nil.
	for _, hooks := range []sdlc.HookConfig{{}, {Format: []string{}, Lint: []string{}, BugLabels: []string{}, TestPaths: []string{}}} {
		cleared := sdlcBindingToDomain(&sdlc.ProjectBinding{ProjectID: "p1", Hooks: hooks})
		if !reflect.DeepEqual(cleared.Hooks, pkgsdlc.HookConfig{}) {
			t.Fatalf("without hooks, to the module: %+v", cleared.Hooks)
		}
		if back := sdlcBindingFromDomain(cleared); !reflect.DeepEqual(back.Hooks, sdlc.HookConfig{}) {
			t.Fatalf("without hooks, back to the SDK: %+v", back.Hooks)
		}
	}
}

// TestSDLCParity_BindingAutonomyRoundTrips: each tier survives the in-process
// hop in both directions, and a binding without one converts to none.
func TestSDLCParity_BindingAutonomyRoundTrips(t *testing.T) {
	for _, tier := range []string{"review", "merge", "production", ""} {
		domain := sdlcBindingToDomain(&sdlc.ProjectBinding{ProjectID: "p1", Autonomy: tier})
		read := sdlcBindingFromDomain(domain)
		rebound := sdlcBindingToDomain(read)
		if string(domain.Autonomy) != tier || read.Autonomy != tier || string(rebound.Autonomy) != tier {
			t.Fatalf("tier %q: to the module %q, back %q, rebound %q", tier, domain.Autonomy, read.Autonomy, rebound.Autonomy)
		}
	}
}
