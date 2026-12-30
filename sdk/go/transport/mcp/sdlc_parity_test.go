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

package mcp

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"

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

// TestSDLCMCPHandler_CarriesEveryVerb covers BOTH halves of the MCP mapping:
// the tool a verb calls and the transform that decodes its result. A verb
// with a tool and no transform reaches the server and then fails on the way
// back, which is a harder failure to read than not being wired at all.
func TestSDLCMCPHandler_CarriesEveryVerb(t *testing.T) {
	for _, verb := range sdlcClientVerbs() {
		tool, ok := sdlcToolName(verb)
		if !ok {
			t.Errorf("the MCP transport maps no tool for sdlc.%s", verb)
			continue
		}
		if tool == "" {
			t.Errorf("sdlc.%s maps to an empty tool name", verb)
		}
		if _, ok := sdlcMCPTransforms[verb]; !ok {
			t.Errorf("sdlc.%s calls tool %q and has no response transform", verb, tool)
		}
	}
	if len(sdlcMethodTools) != len(sdlcClientVerbs()) {
		t.Errorf("the MCP transport maps %d tools, the SDK declares %d verbs",
			len(sdlcMethodTools), len(sdlcClientVerbs()))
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

	bound := decodedBinding(t, "Bind", &sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3, Hooks: want})
	read := decodedBinding(t, "Binding", bound)
	if !reflect.DeepEqual(read.Hooks, want) {
		t.Fatalf("read back: %+v, want %+v", read.Hooks, want)
	}
	rebound := decodedBinding(t, "Bind", read)
	if got := decodedBinding(t, "Binding", rebound); !reflect.DeepEqual(got.Hooks, want) {
		t.Fatalf("after a rebind: %+v, want %+v", got.Hooks, want)
	}

	cleared := decodedBinding(t, "Bind", &sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3})
	if got := decodedBinding(t, "Binding", cleared); !reflect.DeepEqual(got.Hooks, sdlc.HookConfig{}) {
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
