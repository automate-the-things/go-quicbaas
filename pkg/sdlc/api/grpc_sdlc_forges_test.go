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

package api

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// runningSDLCProvider is a node whose SDLC module is up. ListForges reads the
// process-wide forge registry rather than the service, so the service only has
// to be present — which is exactly the distinction the handler gates on.
type runningSDLCProvider struct{}

func (runningSDLCProvider) SDLC() *service.SDLCService { return &service.SDLCService{} }

// TestSDLCServer_ListForges renders the build's registered forge adapters. The
// sdlc package registers the Gitea factory in its own init, so a build carrying
// the module always carries at least that one.
func TestSDLCServer_ListForges(t *testing.T) {
	srv := NewSDLCServer(runningSDLCProvider{}, sdlcTestLogger(t))

	resp, err := srv.ListForges(context.Background(), &pb.ListForgesRequest{})
	if err != nil {
		t.Fatalf("ListForges: %v", err)
	}

	registered := sdlc.RegisteredForgeTypes()
	if len(resp.GetForges()) != len(registered) {
		t.Fatalf("got %d forges, registry holds %d", len(resp.GetForges()), len(registered))
	}
	if int(resp.GetCount()) != len(registered) {
		t.Errorf("count is %d but %d forges were returned", resp.GetCount(), len(resp.GetForges()))
	}
	for i, want := range registered {
		if resp.GetForges()[i] != string(want) {
			t.Fatalf("forge %d: got %q, want %q (the registry's sort order must be preserved)",
				i, resp.GetForges()[i], want)
		}
	}
}

// TestSDLCServer_ListForgesWithoutTheModule refuses on a node that does not run
// the module, matching the REST handler's 503: "the module is off" and "this
// build carries no adapters" are different answers and must stay different.
func TestSDLCServer_ListForgesWithoutTheModule(t *testing.T) {
	for name, srv := range map[string]*SDLCServer{
		"nil provider":    NewSDLCServer(nil, sdlcTestLogger(t)),
		"disabled module": NewSDLCServer(nilSDLCProvider{}, sdlcTestLogger(t)),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := srv.ListForges(context.Background(), &pb.ListForgesRequest{})
			if status.Code(err) != codes.Unavailable {
				t.Fatalf("ListForges: got %v, want Unavailable", err)
			}
		})
	}
}
