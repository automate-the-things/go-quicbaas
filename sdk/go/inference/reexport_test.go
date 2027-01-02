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

package inference_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	pkginference "github.com/jeremyhahn/go-quicbaas/pkg/inference"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/inference"
)

// exportedNames returns every exported package-level name declared in the
// non-test Go files of dir.
func exportedNames(t *testing.T, dir string) map[string]bool {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("glob %s: %v", dir, err)
	}
	names := make(map[string]bool)
	add := func(ident *ast.Ident) {
		if ident.IsExported() {
			names[ident.Name] = true
		}
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, decl := range parsed.Decls {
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
						for _, ident := range sp.Names {
							add(ident)
						}
					}
				}
			}
		}
	}
	return names
}

func TestReexports_CoverTheCorePackage(t *testing.T) {
	core := exportedNames(t, filepath.Join("..", "..", "..", "pkg", "inference"))
	if len(core) == 0 {
		t.Fatal("no exported names found in pkg/inference")
	}
	sdk := exportedNames(t, ".")

	for name := range core {
		if !sdk[name] {
			t.Errorf("sdk/go/inference does not re-export pkg/inference.%s", name)
		}
	}
	for name := range sdk {
		if !core[name] {
			t.Errorf("sdk/go/inference.%s is not in pkg/inference", name)
		}
	}
}

func TestReexports_AreTheCoreSymbols(t *testing.T) {
	if inference.Default != pkginference.Default {
		t.Error("sdk/go/inference.Default is not pkg/inference.Default")
	}

	errs := []struct {
		name     string
		sdk, pkg error
	}{
		{name: "ErrProviderNotRegistered", sdk: inference.ErrProviderNotRegistered, pkg: pkginference.ErrProviderNotRegistered},
		{name: "ErrProviderAlreadyRegistered", sdk: inference.ErrProviderAlreadyRegistered, pkg: pkginference.ErrProviderAlreadyRegistered},
		{name: "ErrInvalidProviderConfig", sdk: inference.ErrInvalidProviderConfig, pkg: pkginference.ErrInvalidProviderConfig},
		{name: "ErrNilFactory", sdk: inference.ErrNilFactory, pkg: pkginference.ErrNilFactory},
		{name: "ErrEmptyProvider", sdk: inference.ErrEmptyProvider, pkg: pkginference.ErrEmptyProvider},
	}
	for _, tt := range errs {
		t.Run(tt.name, func(t *testing.T) {
			if tt.sdk != tt.pkg {
				t.Fatalf("sdk/go/inference.%s is not pkg/inference.%s", tt.name, tt.name)
			}
		})
	}

	funcs := []struct {
		name     string
		sdk, pkg any
	}{
		{name: "NewRegistry", sdk: inference.NewRegistry, pkg: pkginference.NewRegistry},
		{name: "Register", sdk: inference.Register, pkg: pkginference.Register},
		{name: "MustRegister", sdk: inference.MustRegister, pkg: pkginference.MustRegister},
		{name: "Create", sdk: inference.Create, pkg: pkginference.Create},
		{name: "Providers", sdk: inference.Providers, pkg: pkginference.Providers},
	}
	for _, tt := range funcs {
		t.Run(tt.name, func(t *testing.T) {
			if reflect.ValueOf(tt.sdk).Pointer() != reflect.ValueOf(tt.pkg).Pointer() {
				t.Fatalf("sdk/go/inference.%s is not pkg/inference.%s", tt.name, tt.name)
			}
		})
	}

	consts := []struct {
		name     string
		sdk, pkg any
	}{
		{name: "RoleSystem", sdk: inference.RoleSystem, pkg: pkginference.RoleSystem},
		{name: "RoleUser", sdk: inference.RoleUser, pkg: pkginference.RoleUser},
		{name: "RoleAssistant", sdk: inference.RoleAssistant, pkg: pkginference.RoleAssistant},
		{name: "RoleTool", sdk: inference.RoleTool, pkg: pkginference.RoleTool},
		{name: "FinishReasonStop", sdk: inference.FinishReasonStop, pkg: pkginference.FinishReasonStop},
		{name: "FinishReasonLength", sdk: inference.FinishReasonLength, pkg: pkginference.FinishReasonLength},
		{name: "FinishReasonToolUse", sdk: inference.FinishReasonToolUse, pkg: pkginference.FinishReasonToolUse},
		{name: "FinishReasonError", sdk: inference.FinishReasonError, pkg: pkginference.FinishReasonError},
		{name: "CapabilityTools", sdk: inference.CapabilityTools, pkg: pkginference.CapabilityTools},
		{name: "CapabilityVision", sdk: inference.CapabilityVision, pkg: pkginference.CapabilityVision},
		{name: "CapabilityThinking", sdk: inference.CapabilityThinking, pkg: pkginference.CapabilityThinking},
		{name: "CapabilityStreaming", sdk: inference.CapabilityStreaming, pkg: pkginference.CapabilityStreaming},
	}
	for _, tt := range consts {
		t.Run(tt.name, func(t *testing.T) {
			if tt.sdk != tt.pkg {
				t.Fatalf("sdk/go/inference.%s = %v, want %v", tt.name, tt.sdk, tt.pkg)
			}
		})
	}
}

// fakeBackend is an adapter written against the SDK names only.
type fakeBackend struct{}

var _ inference.APIInferenceBackend = (*fakeBackend)(nil)

func (*fakeBackend) Provider() string { return "sdk-reexport-test" }

func (*fakeBackend) BaseURL() string { return "" }

func (*fakeBackend) ListModels(context.Context) ([]inference.Model, error) { return nil, nil }

func (*fakeBackend) Generate(context.Context, inference.GenerateRequest) (*inference.GenerateResponse, error) {
	return &inference.GenerateResponse{FinishReason: inference.FinishReasonStop}, nil
}

func (*fakeBackend) Stream(context.Context, inference.GenerateRequest) (<-chan inference.GenerateChunk, <-chan error) {
	chunks, errs := make(chan inference.GenerateChunk), make(chan error)
	close(chunks)
	close(errs)
	return chunks, errs
}

func (*fakeBackend) Close() error { return nil }

func TestAdapterRegisteredThroughTheSDKServesTheCore(t *testing.T) {
	const provider = "sdk-reexport-test"

	backend := &fakeBackend{}
	factory := func(context.Context, inference.Config) (inference.APIInferenceBackend, error) {
		return backend, nil
	}
	if err := inference.Register(provider, factory); err != nil {
		t.Fatalf("Register: %v", err)
	}
	t.Cleanup(func() {
		if err := inference.Default.Unregister(provider); err != nil {
			t.Errorf("Unregister: %v", err)
		}
	})

	got, err := pkginference.Create(t.Context(), pkginference.Config{Provider: provider})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got != pkginference.APIInferenceBackend(backend) {
		t.Fatalf("Create = %v, want the backend registered through the SDK", got)
	}

	err = inference.Register(provider, factory)
	if !errors.Is(err, pkginference.ErrProviderAlreadyRegistered) {
		t.Fatalf("second Register error = %v, want ErrProviderAlreadyRegistered", err)
	}
	var already *inference.ProviderAlreadyRegisteredError
	if !errors.As(err, &already) {
		t.Fatalf("second Register error = %T, want *ProviderAlreadyRegisteredError", err)
	}
}
