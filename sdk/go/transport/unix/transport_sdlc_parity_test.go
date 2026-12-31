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

package unix

import (
	"context"
	"net"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	sdlcclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// unixSDLCClientVerbs lists every method of the SDLC SDK interface, sorted.
func unixSDLCClientVerbs() []string {
	typ := reflect.TypeOf((*sdlcclient.Client)(nil)).Elem()
	verbs := make([]string, 0, typ.NumMethod())
	for i := 0; i < typ.NumMethod(); i++ {
		verbs = append(verbs, typ.Method(i).Name)
	}
	sort.Strings(verbs)
	return verbs
}

// TestUnixSDLCParity proves the Unix transport routes every verb the SDLC SDK
// declares: with no server listening each fails on the socket or on its
// request type, never as an unknown method. An undeclared verb is refused.
func TestUnixSDLCParity(t *testing.T) {
	tr := newWiredTransport(t)
	defer func() { _ = tr.Close() }()

	verbs := unixSDLCClientVerbs()
	if len(verbs) == 0 {
		t.Fatal("the SDLC SDK interface declares no verbs")
	}
	request := func(verb string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := tr.Request(ctx, "quicbaas.SDLC", verb, nil)
		return err
	}
	for _, verb := range verbs {
		err := request(verb)
		if err == nil {
			t.Errorf("sdlc.%s: expected an error, no server is listening", verb)
			continue
		}
		if refusedAsUnsupported(err) {
			t.Errorf("the Unix transport does not route sdlc.%s: %v", verb, err)
		}
	}

	if err := request("NoSuchVerb"); err == nil || !refusedAsUnsupported(err) {
		t.Fatalf("sdlc.NoSuchVerb was not refused as unsupported: %v", err)
	}
}

// heldBindingServer keeps the last binding bound to it and returns it as it
// came.
type heldBindingServer struct {
	pb.UnimplementedSDLCServiceServer
	mu   sync.Mutex
	held *pb.ProjectBinding
}

func (s *heldBindingServer) BindProject(_ context.Context, req *pb.BindProjectRequest) (*pb.BindProjectResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held = req.GetBinding()
	return &pb.BindProjectResponse{Binding: s.held}, nil
}

func (s *heldBindingServer) GetBinding(context.Context, *pb.GetBindingRequest) (*pb.GetBindingResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &pb.GetBindingResponse{Binding: s.held}, nil
}

// bindingStore is a server that holds the binding it was last sent, reached
// through this transport: bind and read are its two verbs.
func bindingStore(t *testing.T) (bind func(sdlcclient.ProjectBinding) *sdlcclient.ProjectBinding, read func() *sdlcclient.ProjectBinding) {
	t.Helper()
	serverTLS, clientTLS := unixTestTLS(t)
	socket := filepath.Join(t.TempDir(), "quicbaas.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	pb.RegisterSDLCServiceServer(server, &heldBindingServer{})
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})

	tr, err := New(&transport.Config{Address: socket, Timeout: 5 * time.Second, TLSConfig: clientTLS})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := tr.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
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

// TestSDLCParity_BindingHooksRoundTrip drives bind, read and rebind over the
// Unix socket: the hook settings survive, and a bind without them clears them.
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
