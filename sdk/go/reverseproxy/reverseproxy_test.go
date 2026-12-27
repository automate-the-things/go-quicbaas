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

package reverseproxy_test

import (
	"context"
	"crypto/tls"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/reverseproxy"
)

// exported returns the exported top-level names the Go files of dir declare,
// methods and tests left out.
func exported(t *testing.T, dir string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("list %s: %v", dir, err)
	}
	names := map[string]bool{}
	add := func(id *ast.Ident) {
		if id.IsExported() {
			names[id.Name] = true
		}
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					add(d.Name)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch sp := spec.(type) {
					case *ast.TypeSpec:
						add(sp.Name)
					case *ast.ValueSpec:
						for _, id := range sp.Names {
							add(id)
						}
					}
				}
			}
		}
	}
	return names
}

// TestReexport_IsComplete checks that a name added to the engine is added here
// too, since a host outside this repository can use no other.
func TestReexport_IsComplete(t *testing.T) {
	engine, sdk := exported(t, "../../../pkg/reverseproxy"), exported(t, ".")
	if !engine["Engine"] || !engine["New"] {
		t.Fatal("the engine's own names were not found")
	}
	for name := range engine {
		if !sdk[name] {
			t.Errorf("pkg/reverseproxy.%s is not re-exported", name)
		}
	}
}

// denyAll is a host's own AuthChain. It returns an identity as a chain outside
// the engine's package builds it.
type denyAll struct{}

func (denyAll) Authenticate(_ context.Context, _ *http.Request, route *reverseproxy.CompiledRoute) (*reverseproxy.AuthDecision, error) {
	return &reverseproxy.AuthDecision{
		Reason:   "denied " + route.Config().ID,
		Identity: &reverseproxy.ClientIdentity{SubjectDN: "CN=caller", URISAN: "spiffe://example.org/caller"},
	}, nil
}

// TestEngine_RunsWithAHostsOwnChecks composes the engine from outside its
// package: one route is served, one is refused by the host's chain.
func TestEngine_RunsWithAHostsOwnChecks(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "served")
	}))
	t.Cleanup(backend.Close)

	cfg := reverseproxy.Config{
		Listeners: []reverseproxy.ListenerConfig{{ID: "main", Address: "127.0.0.1:0"}},
		Routes: []reverseproxy.RouteConfig{
			{ID: "open", PathPrefix: "/", PoolID: "pool", Auth: reverseproxy.AuthRequirements{Mode: reverseproxy.AuthModePublic}},
			{ID: "closed", PathPrefix: "/closed", PoolID: "pool", Auth: reverseproxy.AuthRequirements{Mode: reverseproxy.AuthModeMTLS}},
		},
		Pools: []reverseproxy.BackendPoolConfig{{ID: "pool", Backends: []reverseproxy.BackendConfig{{URL: backend.URL}}}},
	}
	if _, err := reverseproxy.New(cfg, reverseproxy.Deps{}); !errors.Is(err, reverseproxy.ErrAuthChainRequired) {
		t.Fatalf("New without a chain = %v, want ErrAuthChainRequired", err)
	}
	e, err := reverseproxy.New(cfg, reverseproxy.Deps{Auth: denyAll{}, ServerTLS: &tls.Config{MinVersion: tls.VersionTLS13}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for path, want := range map[string]struct {
		status int
		body   string
	}{
		"/":       {http.StatusOK, "served"},
		"/closed": {http.StatusForbidden, "denied closed"},
	} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://svc.example"+path, nil))
		if rec.Code != want.status || !strings.Contains(rec.Body.String(), want.body) {
			t.Errorf("GET %s = %d %q, want %d with %q", path, rec.Code, rec.Body.String(), want.status, want.body)
		}
	}
}
