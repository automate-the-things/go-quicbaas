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
	"fmt"
	"go/build"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost"
)

// The plugin host is compiled only with the build tag quicbaas_plugin_host. A
// build without it holds the two files below of pkg/pluginhost and nothing
// else of it, so it has no code that opens a plugin channel.
const (
	pluginHostDir     = "pkg/pluginhost"
	pluginHostGate    = pluginHostDir + "/gate.go"
	pluginHostGateOn  = pluginHostDir + "/gate_on.go"
	pluginHostGateOff = pluginHostDir + "/gate_off.go"
)

// pluginHostContext is a linux build with cgo and exactly tags. Both are fixed
// so that the gate gives one answer on every machine.
func pluginHostContext(tags ...string) build.Context {
	ctx := build.Default
	ctx.GOOS = "linux"
	ctx.CgoEnabled = true
	ctx.BuildTags = tags
	return ctx
}

// pluginHostFileMatches reports whether path, relative to dir, is compiled
// without the tag and with it.
func pluginHostFileMatches(dir, path string) (without, with bool, err error) {
	full := filepath.Join(dir, filepath.FromSlash(path))
	off := pluginHostContext()
	if without, err = off.MatchFile(filepath.Dir(full), filepath.Base(full)); err != nil {
		return false, false, fmt.Errorf("match %s without the tag: %w", path, err)
	}
	on := pluginHostContext(pluginhost.BuildTag)
	if with, err = on.MatchFile(filepath.Dir(full), filepath.Base(full)); err != nil {
		return false, false, fmt.Errorf("match %s with the tag: %w", path, err)
	}
	return without, with, nil
}

// pluginHostViolations returns one line for each of paths, relative to dir,
// that is compiled without the tag or is not compiled with it.
func pluginHostViolations(dir string, paths []string) ([]string, error) {
	var out []string
	for _, p := range paths {
		without, with, err := pluginHostFileMatches(dir, p)
		if err != nil {
			return nil, err
		}
		if without {
			out = append(out, p+": compiled without the build tag "+pluginhost.BuildTag)
		}
		if !with {
			out = append(out, p+": not compiled with the build tag "+pluginhost.BuildTag)
		}
	}
	return out, nil
}

func TestPluginHost_NoChannelCodeWithoutTheTag(t *testing.T) {
	var files, tagged []string
	for _, f := range sourceFiles(t, ".go", pluginHostDir) {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		files = append(files, f)
		if f != pluginHostGate && f != pluginHostGateOff {
			tagged = append(tagged, f)
		}
	}
	// A scan that misses the gate files proves nothing.
	for _, f := range []string{pluginHostGate, pluginHostGateOn, pluginHostGateOff} {
		if !slices.Contains(files, f) {
			t.Errorf("%s not read by the gate", f)
		}
	}

	violations, err := pluginHostViolations(repoRoot, tagged)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range violations {
		t.Error(v)
	}

	for f, wantWith := range map[string]bool{pluginHostGate: true, pluginHostGateOff: false} {
		without, with, err := pluginHostFileMatches(repoRoot, f)
		if err != nil {
			t.Fatal(err)
		}
		if !without || with != wantWith {
			t.Errorf("%s: compiled without the tag %t, with it %t; want true, %t", f, without, with, wantWith)
		}
	}

	ctx := pluginHostContext()
	pkg, err := ctx.ImportDir(filepath.Join(repoRoot, pluginHostDir), 0)
	if err != nil {
		t.Fatalf("import %s without the tag: %v", pluginHostDir, err)
	}
	if want := []string{"gate.go", "gate_off.go"}; !slices.Equal(pkg.GoFiles, want) {
		t.Errorf("Go files of %s without the tag = %v, want %v", pluginHostDir, pkg.GoFiles, want)
	}
	if len(pkg.CgoFiles) != 0 {
		t.Errorf("cgo files of %s without the tag = %v, want none", pluginHostDir, pkg.CgoFiles)
	}
	for _, imp := range pkg.Imports {
		if imp != "errors" && imp != "fmt" {
			t.Errorf("%s imports %q without the tag, want only errors and fmt", pluginHostDir, imp)
		}
	}
}

func TestPluginHost_GateCatchesAnUntaggedFile(t *testing.T) {
	dir := t.TempDir()
	for name, constraint := range map[string]string{
		"untagged.go": "",
		"negated.go":  "//go:build !quicbaas_plugin_host\n\n",
		"linux.go":    "//go:build linux\n\n",
		"tagged.go":   "//go:build quicbaas_plugin_host\n\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(constraint+"package pluginhost\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	for name, violation := range map[string]bool{
		"untagged.go": true,
		"negated.go":  true,
		"linux.go":    true,
		"tagged.go":   false,
	} {
		got, err := pluginHostViolations(dir, []string{name})
		if err != nil {
			t.Fatal(err)
		}
		if (len(got) > 0) != violation {
			t.Errorf("violations of %s = %v, want any: %t", name, got, violation)
		}
		for _, v := range got {
			if !strings.HasPrefix(v, name+": ") {
				t.Errorf("violation %q does not name %s", v, name)
			}
		}
	}
}

// TestPluginHost_LinkedIntoDaemonAndAgent: both binaries link the package in
// both kinds of build, so the switch is answered in every one of them.
func TestPluginHost_LinkedIntoDaemonAndAgent(t *testing.T) {
	for _, cmd := range []string{"./cmd/quicbaasd", "./cmd/quicbaas"} {
		for _, tags := range []string{"", pluginhost.BuildTag} {
			t.Run(cmd+" tags="+tags, func(t *testing.T) {
				pkgs := goListPackages(t, tags, "-deps", cmd)
				if len(pkgs) <= 100 {
					t.Fatalf("go list -deps %s listed %d packages, want more than 100", cmd, len(pkgs))
				}
				if !slices.Contains(pkgs, modulePath+"/"+pluginHostDir) {
					t.Errorf("%s does not link %s", cmd, pluginHostDir)
				}
			})
		}
	}
}
