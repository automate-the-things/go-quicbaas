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

package quic

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdlcclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// quicSDLCClientVerbs lists every method of the SDLC SDK interface, sorted.
func quicSDLCClientVerbs() []string {
	typ := reflect.TypeOf((*sdlcclient.Client)(nil)).Elem()
	verbs := make([]string, 0, typ.NumMethod())
	for i := 0; i < typ.NumMethod(); i++ {
		verbs = append(verbs, typ.Method(i).Name)
	}
	sort.Strings(verbs)
	return verbs
}

// TestQUICSDLCParity proves the QUIC transport routes every verb the SDLC SDK
// declares: given no request, a verb that takes one is refused on its request
// type and the three that take none reach the server; none is an unknown
// method. An undeclared verb is refused before the wire.
func TestQUICSDLCParity(t *testing.T) {
	var hits atomic.Int64
	addr, shutdown := startTestHTTP3Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer shutdown()

	tr, err := New(testTransportConfig(t, addr))
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	verbs := quicSDLCClientVerbs()
	if len(verbs) == 0 {
		t.Fatal("the SDLC SDK interface declares no verbs")
	}
	request := func(verb string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := tr.Request(ctx, "quicbaas.SDLC", verb, nil)
		return err
	}
	for _, verb := range verbs {
		err := request(verb)
		if err != nil && (strings.Contains(err.Error(), "unknown method") || strings.Contains(err.Error(), "not supported")) {
			t.Errorf("the QUIC transport does not route sdlc.%s: %v", verb, err)
		}
	}
	if got := hits.Load(); got != 3 {
		t.Fatalf("the server saw %d requests, want 3 (the verbs that take no request)", got)
	}

	err = request("NoSuchVerb")
	if err == nil || !strings.Contains(err.Error(), "unknown method") {
		t.Fatalf("sdlc.NoSuchVerb was not refused as an unknown method: %v", err)
	}
	if got := hits.Load(); got != 3 {
		t.Fatalf("sdlc.NoSuchVerb reached the server: %d requests", got)
	}
}

// bindingStore is a server that holds the binding it was last sent, reached
// through this transport: bind and read are its two verbs.
func bindingStore(t *testing.T) (bind func(sdlcclient.ProjectBinding) *sdlcclient.ProjectBinding, read func() *sdlcclient.ProjectBinding) {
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
	addr, shutdown := startTestHTTP3Server(t, handler)
	t.Cleanup(shutdown)
	tr, err := New(testTransportConfig(t, addr))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	ctx := context.Background()
	bind = func(binding sdlcclient.ProjectBinding) *sdlcclient.ProjectBinding {
		t.Helper()
		bound, err := tr.Request(ctx, "quicbaas.SDLC", "Bind", &sdlcclient.BindRequest{TenantID: "t", ProjectID: "p1", Binding: binding})
		if err != nil {
			t.Fatalf("Bind: %v", err)
		}
		return bound.(*sdlcclient.ProjectBinding)
	}
	read = func() *sdlcclient.ProjectBinding {
		t.Helper()
		binding, err := tr.Request(ctx, "quicbaas.SDLC", "Binding", &sdlcclient.GetBindingRequest{TenantID: "t", ProjectID: "p1"})
		if err != nil {
			t.Fatalf("Binding: %v", err)
		}
		return binding.(*sdlcclient.ProjectBinding)
	}
	return bind, read
}

// TestSDLCParity_BindingHooksRoundTrip drives bind, read and rebind over
// HTTP/3: the hook settings survive, and a bind without them clears them.
func TestSDLCParity_BindingHooksRoundTrip(t *testing.T) {
	bind, read := bindingStore(t)
	want := sdlcclient.HookConfig{
		Format:    []string{"make fmt", "gofmt -l ."},
		Lint:      []string{"make vet", "make lint"},
		BugLabels: []string{"type:defect", "bug"},
		TestPaths: []string{"test/", "pkg/sdlc/testdata/"},
	}

	bind(sdlcclient.ProjectBinding{ProjectID: "p1", OpenPRCap: 3, Hooks: want})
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

	bind(sdlcclient.ProjectBinding{ProjectID: "p1", OpenPRCap: 3})
	if got := read(); !reflect.DeepEqual(got.Hooks, sdlcclient.HookConfig{}) {
		t.Fatalf("after a bind without hooks: %+v, want none", got.Hooks)
	}
}

// TestSDLCParity_BindingAutonomyRoundTrips: each tier survives a bind, a read
// and a rebind of what was read, and a bind without one clears it.
func TestSDLCParity_BindingAutonomyRoundTrips(t *testing.T) {
	bind, read := bindingStore(t)
	for _, tier := range []string{"review", "merge", "production", ""} {
		if got := bind(sdlcclient.ProjectBinding{ProjectID: "p1", OpenPRCap: 3, Autonomy: tier}); got.Autonomy != tier {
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
