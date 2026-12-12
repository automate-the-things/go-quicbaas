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
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The messaging bridges (the WebSocket MQTT, AMQP and STOMP subprotocols)
// live in a separate plugin repository, quicbaas-plugins, whose modules
// depend on core and sdk/go, never the reverse. These gates fail when any Go
// file in this repository imports a plugin module, or when either go.mod
// requires one.

// any module in the plugin repository, whatever its owner segment
const pluginRepoElement = "/quicbaas-plugins/"

// pluginImportsUnder returns one "path: import" entry for every import of a
// plugin-repository package by a .go file under root, skipping .git,
// testdata, node_modules and vendor directories.
func pluginImportsUnder(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "testdata", "node_modules", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("parse %s: %v", path, err)
			return nil
		}
		for _, imp := range f.Imports {
			ip, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Errorf("unquote import %s in %s: %v", imp.Path.Value, path, err)
				continue
			}
			if strings.Contains(ip, pluginRepoElement) {
				found = append(found, path+": "+ip)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return found
}

func TestCoreNeverImportsThePluginModule(t *testing.T) {
	for _, hit := range pluginImportsUnder(t, repoRoot) {
		t.Errorf("core imports the plugin repository (it must depend on core, never the reverse): %s", hit)
	}
}

func TestCoreNeverRequiresThePluginModule(t *testing.T) {
	for _, p := range []string{
		filepath.Join(repoRoot, "go.mod"),
		filepath.Join(repoRoot, "sdk", "go", "go.mod"),
	} {
		if strings.Contains(readFile(t, p), pluginRepoElement) {
			t.Errorf("%s names the plugin repository (%s); core must never require it", p, pluginRepoElement)
		}
	}
}

func TestPluginImportFinderFlagsAnImport(t *testing.T) {
	root := t.TempDir()
	const plugin = `import _ "github.com/example/quicbaas-plugins/messaging-bridges/bridge"`
	files := map[string]string{
		filepath.Join("a", "a.go"):        "package a\n\n" + plugin + "\n",
		filepath.Join("b", "b.go"):        "package b\n\nimport _ \"strings\"\n",
		filepath.Join("testdata", "c.go"): "package c\n\n" + plugin + "\n",
	}
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := pluginImportsUnder(t, root)
	if len(got) != 1 {
		t.Fatalf("pluginImportsUnder = %q, want exactly one entry naming a/a.go", got)
	}
	if !strings.Contains(got[0], filepath.Join("a", "a.go")+": ") {
		t.Errorf("pluginImportsUnder entry = %q, want it to name a/a.go", got[0])
	}
}

// bridgeOnlyModule is the MQTT codec only the removed WebSocket messaging
// bridges used (#3352). No core package imports it, so neither go.mod may
// require it.
const bridgeOnlyModule = "github.com/mochi-mqtt/server"

func TestCoreRequiresNoBridgeOnlyDependency(t *testing.T) {
	for _, p := range []string{
		filepath.Join(repoRoot, "go.mod"),
		filepath.Join(repoRoot, "sdk", "go", "go.mod"),
	} {
		if strings.Contains(readFile(t, p), bridgeOnlyModule) {
			t.Errorf("%s requires %s, which only the removed WebSocket bridges used; run go mod tidy", p, bridgeOnlyModule)
		}
	}
}

func TestNoDocLinkIntoTheRemovedWebSocketTree(t *testing.T) {
	for _, rel := range []string{"README.md", "ROADMAP.md", "docs/README.md", "docs/SPEC.md"} {
		text := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(rel)))
		for _, link := range []string{"docs/websocket/", "](websocket/)"} {
			if strings.Contains(text, link) {
				t.Errorf("%s links %q; the docs/websocket tree left core with the bridges (#3352)", rel, link)
			}
		}
	}
}
