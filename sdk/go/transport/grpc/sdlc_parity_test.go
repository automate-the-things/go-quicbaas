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

package grpc

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// sdlcClientVerbs reads every method of the SDLC SDK interface by
// reflection; see the REST copy of this gate for why it is not a list.
func sdlcClientVerbs() []string {
	iface := reflect.TypeOf((*sdlc.Client)(nil)).Elem()
	verbs := make([]string, 0, iface.NumMethod())
	for i := 0; i < iface.NumMethod(); i++ {
		verbs = append(verbs, iface.Method(i).Name)
	}
	sort.Strings(verbs)
	return verbs
}

// TestSDLCGRPCHandler_CarriesEveryVerb.
func TestSDLCGRPCHandler_CarriesEveryVerb(t *testing.T) {
	verbs := sdlcClientVerbs()
	for _, verb := range verbs {
		if _, ok := sdlcMethodMap[verb]; !ok {
			t.Errorf("the gRPC transport does not route sdlc.%s", verb)
		}
	}
	if len(sdlcMethodMap) != len(verbs) {
		t.Errorf("the gRPC transport routes %d methods, the SDK declares %d: %v",
			len(sdlcMethodMap), len(verbs), verbs)
	}
}

// bindingStore is a server that holds the binding it was last sent, reached
// through this transport: bind and read are its two verbs.
func bindingStore(t *testing.T, fake *bindingStoreServer) (bind func(sdlc.ProjectBinding) *sdlc.ProjectBinding, read func() *sdlc.ProjectBinding) {
	t.Helper()
	conn := newHandlerServer(t, func(s *grpc.Server) { pb.RegisterSDLCServiceServer(s, fake) }).dial(t)
	ctx := context.Background()
	bind = func(binding sdlc.ProjectBinding) *sdlc.ProjectBinding {
		t.Helper()
		bound, err := handleSDLCBind(ctx, conn, &sdlc.BindRequest{TenantID: "t", ProjectID: "p1", Binding: binding})
		if err != nil {
			t.Fatalf("Bind: %v", err)
		}
		return bound.(*sdlc.ProjectBinding)
	}
	read = func() *sdlc.ProjectBinding {
		t.Helper()
		binding, err := handleSDLCBinding(ctx, conn, &sdlc.GetBindingRequest{TenantID: "t", ProjectID: "p1"})
		if err != nil {
			t.Fatalf("Binding: %v", err)
		}
		return binding.(*sdlc.ProjectBinding)
	}
	return bind, read
}

// TestSDLCParity_BindingHooksRoundTrip binds, reads back and binds what was
// read: the server must hold the hook settings exactly, and none after a bind
// without them.
func TestSDLCParity_BindingHooksRoundTrip(t *testing.T) {
	fake := &bindingStoreServer{}
	bind, read := bindingStore(t, fake)
	held := func() *pb.HookConfig {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.held.GetHooks()
	}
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
	onWire := held()
	if !reflect.DeepEqual(onWire.GetFormat(), want.Format) || !reflect.DeepEqual(onWire.GetLint(), want.Lint) ||
		!reflect.DeepEqual(onWire.GetBugLabels(), want.BugLabels) || !reflect.DeepEqual(onWire.GetTestPaths(), want.TestPaths) {
		t.Fatalf("the server holds %+v after the rebind, want %+v", onWire, want)
	}

	bind(sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3})
	if got := held(); got != nil {
		t.Fatalf("the server holds hooks %+v after a bind without them, want no message", got)
	}
	if got := read(); !reflect.DeepEqual(got.Hooks, sdlc.HookConfig{}) {
		t.Fatalf("after a bind without hooks: %+v, want none", got.Hooks)
	}
}

// TestSDLCParity_BindingAutonomyRoundTrips: each tier survives a bind, a read
// and a rebind of what was read, and a bind without one clears it.
func TestSDLCParity_BindingAutonomyRoundTrips(t *testing.T) {
	bind, read := bindingStore(t, &bindingStoreServer{})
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
