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

package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"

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

// TestSDLCMCPHandler_CarriesEveryVerb asserts every verb of the SDLC client
// is served on a derived tool of the node, and that the transport serves no
// verb the client does not declare.
func TestSDLCMCPHandler_CarriesEveryVerb(t *testing.T) {
	for _, verb := range sdlcClientVerbs() {
		if _, ok := derivedToolFor("quicbaas.SDLC", verb); !ok {
			t.Errorf("the MCP transport serves no derived tool for sdlc.%s", verb)
		}
	}
	d, ok := derivedServiceFor("quicbaas.SDLC")
	if !ok {
		t.Fatal("the SDLC service is not served on derived tools")
	}
	if len(d.methods) != len(sdlcClientVerbs()) {
		t.Errorf("the MCP transport serves %d verbs, the SDK declares %d", len(d.methods), len(sdlcClientVerbs()))
	}
}

// decodedBinding is the tool result a server holding binding returns for verb,
// decoded as the transport decodes it.
func decodedBinding(t *testing.T, verb string, binding *sdlc.ProjectBinding) *sdlc.ProjectBinding {
	t.Helper()
	encoded, err := json.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatal(err)
	}
	decoded, err := transformSDLCResponse(verb, raw)
	if err != nil {
		t.Fatalf("%s: %v", verb, err)
	}
	return decoded.(*sdlc.ProjectBinding)
}

// TestSDLCParity_BindingHooksRoundTrip proves the MCP decode of a bind and of a
// read keeps the hook settings, so a rebind through MCP writes back what it
// read, and that a binding without them decodes to none.
func TestSDLCParity_BindingHooksRoundTrip(t *testing.T) {
	want := sdlc.HookConfig{
		Format:    []string{"make fmt", "gofmt -l ."},
		Lint:      []string{"make vet", "make lint"},
		BugLabels: []string{"type:defect", "bug"},
		TestPaths: []string{"test/", "pkg/sdlc/testdata/"},
	}
	// The server holds the last binding it was sent and answers both tools
	// with it, as the node does.
	var (
		ds   *derivedToolServer
		held json.RawMessage
	)
	tr, ds := newDerivedToolServer(t, func(tool string) *mcpgo.CallToolResult {
		if tool == derivedToolName(pb.SDLCService_BindProject_FullMethodName) {
			calls := ds.takeCalls()
			encoded, err := json.Marshal(calls[len(calls)-1].args["binding"])
			if err != nil {
				return mcpgo.NewToolResultError(err.Error())
			}
			held = encoded
		}
		return mcpgo.NewToolResultText(`{"binding":` + string(held) + `}`)
	}, &pb.SDLCService_ServiceDesc)
	call := func(verb string, req interface{}) *sdlc.ProjectBinding {
		t.Helper()
		resp, err := tr.Request(context.Background(), "quicbaas.SDLC", verb, req)
		if err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
		binding, ok := resp.(*sdlc.ProjectBinding)
		if !ok {
			t.Fatalf("%s answered %T, want *sdlc.ProjectBinding", verb, resp)
		}
		return binding
	}
	bind := func(binding sdlc.ProjectBinding) *sdlc.ProjectBinding {
		t.Helper()
		return call("Bind", &sdlc.BindRequest{TenantID: "t", ProjectID: "p1", Binding: binding})
	}
	read := func() *sdlc.ProjectBinding {
		t.Helper()
		return call("Binding", &sdlc.GetBindingRequest{TenantID: "t", ProjectID: "p1"})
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

// TestSDLCParity_BindingAutonomyRoundTrips: each tier survives the decode of a
// bind, of a read and of a rebind of what was read.
func TestSDLCParity_BindingAutonomyRoundTrips(t *testing.T) {
	for _, tier := range []string{"review", "merge", "production", ""} {
		bound := decodedBinding(t, "Bind", &sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3, Autonomy: tier})
		read := decodedBinding(t, "Binding", bound)
		rebound := decodedBinding(t, "Bind", read)
		if bound.Autonomy != tier || read.Autonomy != tier || rebound.Autonomy != tier {
			t.Fatalf("tier %q: bound %q, read %q, rebound %q", tier, bound.Autonomy, read.Autonomy, rebound.Autonomy)
		}
	}
}
