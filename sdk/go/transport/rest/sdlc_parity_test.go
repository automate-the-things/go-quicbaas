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

package rest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// sdlcClientVerbs is every method of the SDLC SDK interface, read by
// reflection rather than written out.
//
// A HAND-MAINTAINED LIST IS THE BUG THIS GATE EXISTS TO CATCH. The whole
// premise of the module — one engine, many repositories, nothing copied — only
// holds if a verb added to the SDK reaches every transport. A list somebody
// has to remember to update is the same failure at a smaller scale: the verb
// ships, four transports carry it, two answer "unknown method", and nothing
// says so until a caller on the wrong transport hits it.
func sdlcClientVerbs() []string {
	iface := reflect.TypeOf((*sdlc.Client)(nil)).Elem()
	verbs := make([]string, 0, iface.NumMethod())
	for i := 0; i < iface.NumMethod(); i++ {
		verbs = append(verbs, iface.Method(i).Name)
	}
	sort.Strings(verbs)
	return verbs
}

// TestSDLCRESTHandler_CarriesEveryVerb, in both directions: a verb the
// transport does not route answers a routing miss, and a route the SDK
// cannot reach is dead code that looks like surface.
func TestSDLCRESTHandler_CarriesEveryVerb(t *testing.T) {
	verbs := sdlcClientVerbs()
	declared := make(map[string]bool, len(verbs))
	for _, verb := range verbs {
		declared[verb] = true
		if _, ok := sdlcMethods[verb]; !ok {
			t.Errorf("the REST transport does not route sdlc.%s; the SDK would answer a routing miss", verb)
		}
	}
	for method := range sdlcMethods {
		if !declared[method] {
			t.Errorf("the REST transport routes %q, which the SDK interface does not declare", method)
		}
	}
}

// bindingStore is a server that holds the binding it was last sent, reached
// through this transport: bind and read are its two verbs.
func bindingStore(t *testing.T) (bind func(sdlc.ProjectBinding) *sdlc.ProjectBinding, read func() *sdlc.ProjectBinding) {
	t.Helper()
	var mu sync.Mutex
	var held []byte
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPut {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			held = body
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(held)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	tr := newTestTransport(t, server)
	ctx := context.Background()
	bind = func(binding sdlc.ProjectBinding) *sdlc.ProjectBinding {
		t.Helper()
		bound, err := tr.Request(ctx, "quicbaas.SDLC", "Bind", &sdlc.BindRequest{TenantID: "t", ProjectID: "p1", Binding: binding})
		if err != nil {
			t.Fatalf("Bind: %v", err)
		}
		return bound.(*sdlc.ProjectBinding)
	}
	read = func() *sdlc.ProjectBinding {
		t.Helper()
		binding, err := tr.Request(ctx, "quicbaas.SDLC", "Binding", &sdlc.GetBindingRequest{TenantID: "t", ProjectID: "p1"})
		if err != nil {
			t.Fatalf("Binding: %v", err)
		}
		return binding.(*sdlc.ProjectBinding)
	}
	return bind, read
}

// TestSDLCParity_BindingHooksRoundTrip drives bind, read and rebind through
// the SDK's REST transport: the hook settings survive, and a bind without them
// clears them.
func TestSDLCParity_BindingHooksRoundTrip(t *testing.T) {
	bind, read := bindingStore(t)
	want := sdlc.HookConfig{
		Format:    []string{"make fmt", "gofmt -l ."},
		Lint:      []string{"make vet", "make lint"},
		BugLabels: []string{"type:defect", "bug"},
		TestPaths: []string{"test/", "pkg/sdlc/testdata/"},
	}

	bind(sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3, Hooks: want})
	first := read()
	if !reflect.DeepEqual(first.Hooks, want) {
		t.Fatalf("read back: %+v, want %+v", first.Hooks, want)
	}
	if got := bind(*first); !reflect.DeepEqual(got.Hooks, want) {
		t.Fatalf("the rebind answered %+v, want %+v", got.Hooks, want)
	}
	if got := read(); !reflect.DeepEqual(got.Hooks, want) {
		t.Fatalf("after a rebind: %+v, want %+v", got.Hooks, want)
	}

	bind(sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3})
	if got := read(); !reflect.DeepEqual(got.Hooks, sdlc.HookConfig{}) {
		t.Fatalf("after a bind without hooks: %+v, want none", got.Hooks)
	}
}

// TestSDLCParity_BindingAutonomyRoundTrips: each tier survives a bind, a read
// and a rebind of what was read, and a bind without one clears it.
func TestSDLCParity_BindingAutonomyRoundTrips(t *testing.T) {
	bind, read := bindingStore(t)
	for _, tier := range []string{"review", "merge", "production", ""} {
		if got := bind(sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3, Autonomy: tier}); got.Autonomy != tier {
			t.Fatalf("the bind answered %q, want %q", got.Autonomy, tier)
		}
		first := read()
		if first.Autonomy != tier {
			t.Fatalf("read back: %q, want %q", first.Autonomy, tier)
		}
		bind(*first)
		if got := read(); got.Autonomy != tier {
			t.Fatalf("after a rebind: %q, want %q", got.Autonomy, tier)
		}
	}
}
