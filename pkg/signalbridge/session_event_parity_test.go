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

package signalbridge

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// TestSessionEventShapeMatchesTheServer holds the SDK's copy of the session
// event to the server's: same exported fields, names, kinds and json tags,
// all the way down.
func TestSessionEventShapeMatchesTheServer(t *testing.T) {
	compareTypes(t, "SessionEvent",
		reflect.TypeOf(orchestration.SessionEvent{}),
		reflect.TypeOf(orchestratorSDK.SessionEvent{}))
}

var leafTypes = map[reflect.Type]bool{
	reflect.TypeOf(time.Time{}):       true,
	reflect.TypeOf(json.RawMessage{}): true,
}

func compareTypes(t *testing.T, path string, server, sdk reflect.Type) {
	t.Helper()
	if leafTypes[server] || leafTypes[sdk] {
		if server != sdk {
			t.Errorf("%s: server type %v, SDK type %v", path, server, sdk)
		}
		return
	}
	if server.Kind() != sdk.Kind() {
		t.Errorf("%s: server kind %v, SDK kind %v", path, server.Kind(), sdk.Kind())
		return
	}
	switch server.Kind() {
	case reflect.Pointer, reflect.Slice:
		compareTypes(t, path+"[elem]", server.Elem(), sdk.Elem())
	case reflect.Struct:
		sf, kf := exportedFields(server), exportedFields(sdk)
		if len(sf) != len(kf) {
			t.Errorf("%s: server has %d exported fields, SDK has %d", path, len(sf), len(kf))
			return
		}
		for i := range sf {
			fp := path + "." + sf[i].Name
			if sf[i].Name != kf[i].Name {
				t.Errorf("%s: field %d is %s on the server, %s in the SDK", path, i, sf[i].Name, kf[i].Name)
				continue
			}
			if st, kt := sf[i].Tag.Get("json"), kf[i].Tag.Get("json"); st != kt {
				t.Errorf("%s: json tag %q on the server, %q in the SDK", fp, st, kt)
			}
			compareTypes(t, fp, sf[i].Type, kf[i].Type)
		}
	}
}

func exportedFields(typ reflect.Type) []reflect.StructField {
	var out []reflect.StructField
	for i := 0; i < typ.NumField(); i++ {
		if f := typ.Field(i); f.IsExported() {
			out = append(out, f)
		}
	}
	return out
}

// TestSessionEventKindsMatchTheServer requires the SDK to declare every
// session event kind the server declares, with the same value, and no other.
func TestSessionEventKindsMatchTheServer(t *testing.T) {
	server := sessionEventKinds(t, "../orchestration/session_events.go")
	sdk := sessionEventKinds(t, "../../sdk/go/client/orchestrator/session_event.go")
	if len(server) == 0 {
		t.Fatal("no SessionEventKind constants found on the server")
	}
	for name, v := range server {
		got, ok := sdk[name]
		if !ok {
			t.Errorf("%s = %q is missing from the SDK", name, v)
			continue
		}
		if got != v {
			t.Errorf("%s = %q on the server, %q in the SDK", name, v, got)
		}
	}
	for name, v := range sdk {
		if _, ok := server[name]; !ok {
			t.Errorf("%s = %q is in the SDK but not on the server", name, v)
		}
	}
}

func sessionEventKinds(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	out := map[string]string{}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			id, ok := vs.Type.(*ast.Ident)
			if !ok || id.Name != "SessionEventKind" {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					t.Fatalf("%s: %s has no value", path, name.Name)
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("%s: %s is not a string literal", path, name.Name)
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("%s: %s: %v", path, name.Name, err)
				}
				out[name.Name] = v
			}
		}
	}
	return out
}
