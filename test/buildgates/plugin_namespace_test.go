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
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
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

// trackedFiles lists the repository's tracked files matching pattern, so a
// nested checkout or lane clone under the root is never read.
func trackedFiles(t *testing.T, patterns ...string) []string {
	t.Helper()
	args := append([]string{"-C", repoRoot, "ls-files", "--"}, patterns...)
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		t.Fatalf("git ls-files %v: %v", patterns, err)
	}
	var files []string
	for _, f := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files
}

// coreProtoPackages maps each proto package under api/proto to its file.
func coreProtoPackages(t *testing.T) map[string]string {
	t.Helper()
	pkgs := map[string]string{}
	for _, f := range trackedFiles(t, "api/proto/*.proto", "api/proto/**/*.proto") {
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
	for _, f := range trackedFiles(t, "pkg/*.go", "cmd/*.go", "internal/*.go") {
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
