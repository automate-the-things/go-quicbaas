//go:build integration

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

// Package plugin_namespace proves SPEC row plugin-namespace on the shipped
// build: the guard tests over the built-in gRPC packages, REST routes, MCP
// tools, permissions, storage key prefixes and host modules pass with the
// repository's default tags plus the API surface tags, and planting one
// built-in name inside a reserved plugin namespace makes them fail. Run it
// with `make integration-test-plugin-namespace`, which passes the default
// tags in QUICBAAS_BUILD_TAGS. It needs no Docker.
package plugin_namespace

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// surfaceTags are the tags that compile the REST and MCP surfaces; without
// them the route and tool guards match no tests and pass vacuously.
const surfaceTags = "rest quic mcp codec_json"

// guardRun names the guard tests in every package but pkg/pluginns, whose
// tests are all run.
const guardRun = "PluginNamespace|HostModuleProbe"

// guardPkgs are the packages whose PluginNamespace tests make up the guard.
var guardPkgs = []string{"./pkg/apimodule/", "./pkg/permission/", "./pkg/server/", "./test/buildgates/"}

// mustRun are guard tests that must appear as passed, so a tag dropped from
// the run cannot turn the guard into one that matches nothing.
var mustRun = []string{
	"TestPluginNamespace_CoreGRPCPackagesOutsideReserved",
	"TestPluginNamespace_CoreRESTOutsideReserved",
	"TestPluginNamespace_CoreMCPOutsideReserved",
	"TestPluginNamespace_CorePermissionsOutsideReserved",
	"TestPluginNamespace_CoreProtoPackagesOutsideReserved",
	"TestPluginNamespace_CoreStoragePrefixesOutsideReserved",
	"TestNewServer_RefusesHostModuleInPluginNamespace",
	"TestAssertNoHostModuleRouteConflicts_PluginNamespaceIsRefused",
}

func tags(t *testing.T) string {
	t.Helper()
	base := strings.TrimSpace(os.Getenv("QUICBAAS_BUILD_TAGS"))
	if base == "" {
		t.Fatal("QUICBAAS_BUILD_TAGS is empty: run make integration-test-plugin-namespace")
	}
	return base + " " + surfaceTags
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("repository root: %v", err)
	}
	return root
}

// goCmd runs go with args in the repository root and returns the combined
// output and the run error.
func goCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = repoRoot(t)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// tail keeps failure messages short.
func tail(s string) string {
	const n = 4000
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}

func TestPluginNamespace_GuardsPassOnShippedTags(t *testing.T) {
	tg := tags(t)
	out, err := goCmd(t, "test", "-count=1", "-tags", tg, "./pkg/pluginns/")
	if err != nil {
		t.Fatalf("pkg/pluginns tests failed with tags %q: %v\n%s", tg, err, tail(out))
	}
	args := append([]string{"test", "-count=1", "-v", "-tags", tg, "-run", guardRun}, guardPkgs...)
	out, err = goCmd(t, args...)
	if err != nil {
		t.Fatalf("plugin namespace guard failed with tags %q: %v\n%s", tg, err, tail(out))
	}
	for _, name := range mustRun {
		if !strings.Contains(out, "--- PASS: "+name+" ") {
			t.Errorf("guard test %s did not run and pass with tags %q", name, tg)
		}
	}
}

// plant is one built-in name placed inside a reserved plugin namespace by an
// overlay file, with the guard test that must then fail.
type plant struct {
	name    string
	pkg     string
	file    string
	source  string
	run     string
	planted string
}

var plants = []plant{
	{
		name: "permission",
		pkg:  "./pkg/permission/",
		file: "pkg/permission/zz_plugin_namespace_planted.go",
		source: `package permission

func init() {
	contributions = append(contributions, contribution{permission: "ext.planted.widgets:read", noBuiltInRole: true, scope: scopeSelf})
}
`,
		run:     "TestPluginNamespace_CorePermissionsOutsideReserved",
		planted: "ext.planted.widgets",
	},
	{
		name: "gRPC package",
		pkg:  "./pkg/apimodule/",
		file: "pkg/apimodule/zz_plugin_namespace_planted.go",
		source: `package apimodule

import "google.golang.org/grpc"

func init() {
	grpcRegistrations = append(grpcRegistrations, grpcRegistration{desc: &grpc.ServiceDesc{ServiceName: "ext.planted.v1.Widgets"}})
}
`,
		run:     "TestPluginNamespace_CoreGRPCPackagesOutsideReserved",
		planted: "ext.planted.v1",
	},
}

func TestPluginNamespace_PlantedNameFailsTheGuard(t *testing.T) {
	tg := tags(t)
	root := repoRoot(t)
	for _, p := range plants {
		t.Run(p.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "planted.go")
			if err := os.WriteFile(src, []byte(p.source), 0o600); err != nil {
				t.Fatal(err)
			}
			overlay, err := json.Marshal(map[string]map[string]string{
				"Replace": {filepath.Join(root, p.file): src},
			})
			if err != nil {
				t.Fatal(err)
			}
			ov := filepath.Join(dir, "overlay.json")
			if err := os.WriteFile(ov, overlay, 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := goCmd(t, "test", "-count=1", "-tags", tg, "-overlay", ov, "-run", "^"+p.run+"$", p.pkg)
			if err == nil {
				t.Fatalf("guard %s passed with %q planted in a reserved namespace:\n%s", p.run, p.planted, tail(out))
			}
			if !strings.Contains(out, "--- FAIL: "+p.run) || !strings.Contains(out, p.planted) {
				t.Fatalf("guard %s did not fail on the planted name %q (a build error is not the guard):\n%s", p.run, p.planted, tail(out))
			}
		})
	}
}
