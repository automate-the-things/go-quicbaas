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

package buildgates

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
)

// SPEC row plugin-namespace: no core proto package and no core storage or key
// prefix constant falls inside a reserved plugin namespace (pkg/pluginns).
// The live registries (gRPC, REST, MCP, permissions) are guarded in
// pkg/apimodule and pkg/permission; this gate reads the tree.

var protoPackageLine = regexp.MustCompile(`(?m)^package\s+([A-Za-z0-9_.]+)\s*;`)

// sourceFiles lists the files with suffix under each of roots (relative to
// the repository root). It walks the tree rather than asking git, because the
// integration test runner's image is built without .git
// (test/integration/plugin_namespace runs this gate there). A directory that
// is hidden, named testdata or vendor, or holds its own go.mod or .git is
// skipped, so a nested module, checkout or lane clone under a root is never
// read. A missing root fails the gate: a scan of nothing proves nothing.
func sourceFiles(t *testing.T, suffix string, roots ...string) []string {
	t.Helper()
	var files []string
	for _, root := range roots {
		abs := filepath.Join(repoRoot, root)
		err := filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path == abs {
					return nil
				}
				name := d.Name()
				if strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor" {
					return filepath.SkipDir
				}
				for _, marker := range []string{"go.mod", ".git"} {
					if _, err := os.Lstat(filepath.Join(path, marker)); err == nil {
						return filepath.SkipDir
					} else if !errors.Is(err, fs.ErrNotExist) {
						return fmt.Errorf("stat %s: %w", filepath.Join(path, marker), err)
					}
				}
				return nil
			}
			if !d.Type().IsRegular() || !strings.HasSuffix(path, suffix) {
				return nil
			}
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return fmt.Errorf("relative path of %s: %w", path, err)
			}
			files = append(files, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s for *%s: %v", root, suffix, err)
		}
	}
	sort.Strings(files)
	return files
}

// coreProtoPackages maps each proto package under api/proto to its file.
func coreProtoPackages(t *testing.T) map[string]string {
	t.Helper()
	pkgs := map[string]string{}
	for _, f := range sourceFiles(t, ".proto", "api/proto") {
		b, err := os.ReadFile(filepath.Join(repoRoot, f))
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		m := protoPackageLine.FindSubmatch(b)
		if m == nil {
			t.Fatalf("%s declares no proto package", f)
		}
		pkgs[string(m[1])] = f
	}
	if len(pkgs) == 0 {
		t.Fatal("no proto packages read under api/proto")
	}
	return pkgs
}

func TestPluginNamespace_CoreProtoPackagesOutsideReserved(t *testing.T) {
	for pkg, file := range coreProtoPackages(t) {
		if err := pluginns.CheckCore(pluginns.SurfaceGRPC, pkg, file); err != nil {
			t.Error(err)
		}
	}
}

// TestPluginNamespace_CoreProtoSecondLabelsRecorded: the table records every
// second label of core's quicbaas.* packages, so Derive refuses a plugin of
// ours whose package would equal a core one.
func TestPluginNamespace_CoreProtoSecondLabelsRecorded(t *testing.T) {
	read := map[string]bool{}
	for pkg := range coreProtoPackages(t) {
		labels := strings.Split(pkg, ".")
		if labels[0] != "quicbaas" || len(labels) < 2 {
			t.Errorf("core proto package %q is outside quicbaas.", pkg)
			continue
		}
		read[labels[1]] = true
	}
	recorded := map[string]bool{}
	for _, l := range pluginns.CoreProtoSecondLabels() {
		recorded[l] = true
	}
	var missing, stale []string
	for l := range read {
		if !recorded[l] {
			missing = append(missing, l)
		}
	}
	for l := range recorded {
		if !read[l] {
			stale = append(stale, l)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 || len(stale) > 0 {
		t.Fatalf("pkg/pluginns coreProtoSecondLabels: missing %v, stale %v", missing, stale)
	}
}

// prefixConstName matches the storage and key prefix constants core declares
// (keyPrefix, KeyPrefix, TenantKeyPrefix, secretsKeyPrefix, ...).
var prefixConstName = regexp.MustCompile(`(?i)prefix$`)

type prefixConst struct {
	file, name, value string
}

// storagePrefixConsts returns every string constant or variable whose name
// ends in "prefix" declared in the non-test Go files of fileList.
func storagePrefixConsts(t *testing.T, fileList []string) []prefixConst {
	t.Helper()
	var out []prefixConst
	fset := token.NewFileSet()
	for _, f := range fileList {
		file, err := parser.ParseFile(fset, filepath.Join(repoRoot, f), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || (gd.Tok != token.CONST && gd.Tok != token.VAR) {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i >= len(vs.Values) || !prefixConstName.MatchString(name.Name) {
						continue
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					v, err := strconv.Unquote(lit.Value)
					if err != nil || v == "" {
						continue
					}
					out = append(out, prefixConst{file: f, name: name.Name, value: v})
				}
			}
		}
	}
	return out
}

func coreGoFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, f := range sourceFiles(t, ".go", "pkg", "cmd", "internal") {
		if strings.HasSuffix(f, "_test.go") || strings.HasSuffix(f, ".pb.go") {
			continue
		}
		out = append(out, f)
	}
	return out
}

func storageGuard(consts []prefixConst) error {
	for _, c := range consts {
		if err := pluginns.CheckCore(pluginns.SurfaceStorage, c.value, c.file+" "+c.name); err != nil {
			return err
		}
	}
	return nil
}

func TestPluginNamespace_CoreStoragePrefixesOutsideReserved(t *testing.T) {
	consts := storagePrefixConsts(t, coreGoFiles(t))
	// The gate reads the prefixes the plan names; a scan that misses them
	// proves nothing.
	want := map[string]bool{
		"pkg/serviceplane/store.go keyPrefix":               false,
		"pkg/registry/registry.go keyPrefix":                false,
		"pkg/kms/storage_adapter.go KeyPrefix":              false,
		"pkg/kms/storage_adapter.go TenantKeyPrefix":        false,
		"pkg/secrets/encrypted_backend.go secretsKeyPrefix": false,
		"pkg/signal/service.go tenantConfigKeyPrefix":       false,
	}
	for _, c := range consts {
		if _, ok := want[c.file+" "+c.name]; ok {
			want[c.file+" "+c.name] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("storage prefix constant %s not read by the gate", k)
		}
	}
	if err := storageGuard(consts); err != nil {
		t.Fatal(err)
	}
}

func TestPluginNamespace_StorageGuardFailsOnPlanted(t *testing.T) {
	err := storageGuard([]prefixConst{
		{file: "pkg/x/x.go", name: "keyPrefix", value: "__sys:x/"},
		{file: "pkg/x/x.go", name: "pluginKeyPrefix", value: "ext/x/"},
	})
	var rn *pluginns.ReservedNameError
	if !errors.As(err, &rn) || rn.Surface != pluginns.SurfaceStorage || rn.Name != "ext/x/" ||
		!strings.Contains(err.Error(), "pkg/x/x.go pluginKeyPrefix") {
		t.Fatalf("guard = %v, want *ReservedNameError naming the storage surface and the constant", err)
	}
}
