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
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// composedLibraries are exactly the go-qrdb and go-xkms modules go.mod
// requires, indirect ones included (SPEC row composition, #1648). Each must
// be pinned to a released tag: a pseudo-version pins an untagged commit,
// which no release of the library vouches for.
var composedLibraries = []string{
	"github.com/jeremyhahn/go-qrdb",
	"github.com/jeremyhahn/go-qrdb/sdk/go",
	"github.com/jeremyhahn/go-xkms",
	"github.com/jeremyhahn/go-xkms/sdk/go",
	"github.com/jeremyhahn/go-xkms/xkey",
}

// composedPinFiles are the go.mod files whose composed-library pins are
// gated, each with the composed modules it requires. sdk/go is its own
// module, with its own pins, and consumers build against it.
var composedPinFiles = []struct {
	path string
	libs []string
}{
	{"go.mod", composedLibraries},
	{"sdk/go/go.mod", []string{
		"github.com/jeremyhahn/go-qrdb",
		"github.com/jeremyhahn/go-qrdb/sdk/go",
		"github.com/jeremyhahn/go-xkms",
		"github.com/jeremyhahn/go-xkms/sdk/go",
	}},
}

// isComposedModule reports whether path is a go-qrdb or go-xkms module.
func isComposedModule(path string) bool {
	for _, root := range []string{"github.com/jeremyhahn/go-qrdb", "github.com/jeremyhahn/go-xkms"} {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}

// pinProblem reports why version is not an acceptable pin for a composed
// library, or "" when it is a released tag.
func pinProblem(version string) string {
	switch {
	case version == "":
		return "not required"
	case !semver.IsValid(version):
		return "not a semantic version"
	case module.IsPseudoVersion(version):
		return "a pseudo-version, not a released tag"
	case semver.Build(version) != "":
		return "carries build metadata"
	}
	return ""
}

// composedPin is what a go.mod says about one composed library: the version
// it requires and, when a replace directive applies to that requirement, the
// module path and version the build actually uses instead.
type composedPin struct {
	required       string
	replaced       bool
	replacePath    string
	replaceVersion string
}

// String renders the pin for a failure message.
func (p composedPin) String() string {
	if !p.replaced {
		return p.required
	}
	return strings.TrimSpace(p.required + " => " + p.replacePath + " " + p.replaceVersion)
}

// problem reports why p is not an acceptable pin of lib, or "" when both the
// requirement and any replacement name released tags of lib itself. The
// requirement is checked on its own, so a replacement can neither stand in
// for a missing requirement nor launder a pseudo-version; a replacement must
// keep lib's module path (no fork) and name a released tag (no local path).
func (p composedPin) problem(lib string) string {
	if p.required == "" {
		return "not required"
	}
	if problem := pinProblem(p.required); problem != "" {
		return "requirement is " + problem
	}
	if !p.replaced {
		return ""
	}
	switch {
	case p.replaceVersion == "":
		return "replaced by local path " + p.replacePath
	case p.replacePath != lib:
		return "replaced by another module " + p.replacePath
	}
	if problem := pinProblem(p.replaceVersion); problem != "" {
		return "replacement is " + problem
	}
	return ""
}

// pinsOf returns, for each of libs, the version the go.mod text gomod
// requires and the replace directive that applies to that requirement, if
// any. As in the go command, a replace naming the required version wins over
// a wildcard replace of the module; a replace of a module that is not
// required applies to nothing.
func pinsOf(t *testing.T, gomod []byte, libs []string) map[string]composedPin {
	t.Helper()
	f, err := modfile.Parse("go.mod", gomod, nil)
	if err != nil {
		t.Fatalf("parse go.mod: %v", err)
	}
	pins := make(map[string]composedPin, len(libs))
	for _, lib := range libs {
		var p composedPin
		for _, r := range f.Require {
			if r.Mod.Path == lib {
				p.required = r.Mod.Version
			}
		}
		if p.required != "" {
			exact := false
			for _, r := range f.Replace {
				if r.Old.Path != lib {
					continue
				}
				switch {
				case r.Old.Version == p.required:
					exact = true
				case r.Old.Version != "" || exact:
					continue
				}
				p.replaced, p.replacePath, p.replaceVersion = true, r.New.Path, r.New.Version
			}
		}
		pins[lib] = p
	}
	return pins
}

func TestComposedLibrariesArePinnedToReleasedTags(t *testing.T) {
	for _, f := range composedPinFiles {
		gomod := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(f.path)))
		for lib, pin := range pinsOf(t, []byte(gomod), f.libs) {
			if problem := pin.problem(lib); problem != "" {
				t.Errorf("%s pins %s at %q: %s", f.path, lib, pin, problem)
			}
		}
	}
}

// TestComposedPinFilesNameEveryRequiredComposedModule keeps composedPinFiles
// complete: a go-qrdb or go-xkms module a gated go.mod requires but its entry
// does not list would slip past the pin gate.
func TestComposedPinFilesNameEveryRequiredComposedModule(t *testing.T) {
	for _, f := range composedPinFiles {
		gomod := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(f.path)))
		parsed, err := modfile.Parse(f.path, []byte(gomod), nil)
		if err != nil {
			t.Fatalf("parse %s: %v", f.path, err)
		}
		for _, r := range parsed.Require {
			if isComposedModule(r.Mod.Path) && !slices.Contains(f.libs, r.Mod.Path) {
				t.Errorf("%s requires %s, which the pin gate does not list for it", f.path, r.Mod.Path)
			}
		}
	}
}

func TestPinGateRefusesWhatIsNotAReleasedTag(t *testing.T) {
	gomod := []byte(`module example.com/m

go 1.24

require (
	github.com/jeremyhahn/go-qrdb v0.30.2-0.20261101120000-0123456789ab
	github.com/jeremyhahn/go-xkms v0.49.1-alpha
)

replace github.com/jeremyhahn/go-xkms => ../go-xkms
`)
	pins := pinsOf(t, gomod, composedLibraries)
	for lib, want := range map[string]string{
		"github.com/jeremyhahn/go-qrdb":        "requirement is a pseudo-version, not a released tag",
		"github.com/jeremyhahn/go-qrdb/sdk/go": "not required",
		"github.com/jeremyhahn/go-xkms":        "replaced by local path ../go-xkms",
	} {
		if got := pins[lib].problem(lib); got != want {
			t.Errorf("%s pinned at %q: problem %q, want %q", lib, pins[lib], got, want)
		}
	}

	// A replacement is checked apart from the requirement: it can neither
	// launder a pseudo-version, stand in for a missing requirement, nor swap
	// in another module, even at a released tag.
	const lib = "github.com/jeremyhahn/go-qrdb"
	for name, c := range map[string]struct{ gomod, want string }{
		"pseudo-version require, tagged same-path replace": {
			gomod: "require github.com/jeremyhahn/go-qrdb v0.30.2-0.20261101120000-0123456789ab\n" +
				"replace github.com/jeremyhahn/go-qrdb => github.com/jeremyhahn/go-qrdb v0.30.1\n",
			want: "requirement is a pseudo-version, not a released tag",
		},
		"no require, wildcard replace": {
			gomod: "replace github.com/jeremyhahn/go-qrdb => github.com/jeremyhahn/go-qrdb v0.30.1\n",
			want:  "not required",
		},
		"tagged require, replace to another module at a tag": {
			gomod: "require github.com/jeremyhahn/go-qrdb v0.30.1\n" +
				"replace github.com/jeremyhahn/go-qrdb => example.com/fork/go-qrdb v0.30.1\n",
			want: "replaced by another module example.com/fork/go-qrdb",
		},
		"tagged require, same-path replace at a pseudo-version": {
			gomod: "require github.com/jeremyhahn/go-qrdb v0.30.1\n" +
				"replace github.com/jeremyhahn/go-qrdb => github.com/jeremyhahn/go-qrdb v0.30.2-0.20261101120000-0123456789ab\n",
			want: "replacement is a pseudo-version, not a released tag",
		},
		"tagged require, version replace wins over wildcard": {
			gomod: "require github.com/jeremyhahn/go-qrdb v0.30.1\n" +
				"replace github.com/jeremyhahn/go-qrdb v0.30.1 => ../go-qrdb\n" +
				"replace github.com/jeremyhahn/go-qrdb => github.com/jeremyhahn/go-qrdb v0.30.1\n",
			want: "replaced by local path ../go-qrdb",
		},
		"tagged require, tagged same-path replace": {
			gomod: "require github.com/jeremyhahn/go-qrdb v0.30.1\n" +
				"replace github.com/jeremyhahn/go-qrdb => github.com/jeremyhahn/go-qrdb v0.30.2\n",
			want: "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			pin := pinsOf(t, []byte("module example.com/m\n\ngo 1.24\n\n"+c.gomod), []string{lib})[lib]
			if got := pin.problem(lib); got != c.want {
				t.Errorf("pinned at %q: problem %q, want %q", pin, got, c.want)
			}
		})
	}

	for _, tag := range []string{"v0.30.1-alpha", "v0.58.2", "v1.0.0"} {
		if got := pinProblem(tag); got != "" {
			t.Errorf("released tag %s refused: %s", tag, got)
		}
	}
}
