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
