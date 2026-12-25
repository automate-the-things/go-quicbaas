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
	// answer is the tool result a server holding binding returns for verb,
	// decoded as the transport decodes it.
	answer := func(verb string, binding *sdlc.ProjectBinding) *sdlc.ProjectBinding {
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

	bound := answer("Bind", &sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3, Hooks: want})
	read := answer("Binding", bound)
	if !reflect.DeepEqual(read.Hooks, want) {
		t.Fatalf("read back: %+v, want %+v", read.Hooks, want)
	}
	rebound := answer("Bind", read)
	if got := answer("Binding", rebound); !reflect.DeepEqual(got.Hooks, want) {
		t.Fatalf("after a rebind: %+v, want %+v", got.Hooks, want)
	}

	cleared := answer("Bind", &sdlc.ProjectBinding{ProjectID: "p1", OpenPRCap: 3})
	if got := answer("Binding", cleared); !reflect.DeepEqual(got.Hooks, sdlc.HookConfig{}) {
		t.Fatalf("after a bind without hooks: %+v, want none", got.Hooks)
	}
}
