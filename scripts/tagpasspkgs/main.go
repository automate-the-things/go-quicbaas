// Command tagpasspkgs prints the packages a tag pass must test: those whose
// test binary compiles differently under the pass's tag set than in the
// reference run (the -race unit run under the full tag set).
//
// Usage:
//
//	go run ./scripts/tagpasspkgs -ref-tags '<TEST_TAGS>' -ref-race \
//		-ref-exclude '/proto$' -tags '<pass tags>' ./pkg/... ./cmd/...
//
// A package already tested by the reference run, whose own files and whose
// test binary's whole non-standard dependency closure compile from the same
// files under both tag sets, would repeat that run exactly, so it is left out.
// A package is printed when it is not one of the reference run's packages
// (it exists only under the pass tags, or -ref-exclude drops it there), or
// when the package, its test binary, or any non-standard package either of
// them depends on is missing on one side or lists different files. Standard
// library packages are ignored: -race changes the runtime's files for every
// package.
//
// The output is one import path per line, sorted. On any error (a missing
// flag, a failing go list) it prints nothing on stdout and exits non-zero.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
)

// listFormat is the go list -f template: import path, Standard, the file
// fingerprint and the dependency list (comma-joined), tab-separated.
const listFormat = `{{.ImportPath}}	{{.Standard}}	{{join .GoFiles " "}}|{{join .CgoFiles " "}}|{{join .TestGoFiles " "}}|{{join .XTestGoFiles " "}}|{{join .EmbedFiles " "}}	{{join .Deps ","}}`

// pkg is one entry of a go list -deps -test listing.
type pkg struct {
	Standard bool
	Files    string // the fingerprint: the package's file lists
	Deps     []string
}

// lister runs the go command in dir with env (nil: the process environment).
type lister struct {
	dir string
	env []string
}

func (l lister) goList(args ...string) (string, error) {
	cmd := exec.Command("go", append([]string{"list"}, args...)...)
	cmd.Dir = l.dir
	cmd.Env = l.env
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go list %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// side lists one tag configuration: its root packages and the -deps -test
// listing keyed by import path.
func (l lister) side(flags []string, patterns []string) ([]string, map[string]pkg, error) {
	out, err := l.goList(append(append([]string{}, flags...), patterns...)...)
	if err != nil {
		return nil, nil, err
	}
	roots := strings.Fields(out)
	args := append([]string{"-deps", "-test"}, flags...)
	args = append(args, "-f", listFormat)
	out, err = l.goList(append(args, patterns...)...)
	if err != nil {
		return nil, nil, err
	}
	listing, err := parseListing(out)
	if err != nil {
		return nil, nil, err
	}
	return roots, listing, nil
}

// parseListing reads go list output in listFormat.
func parseListing(out string) (map[string]pkg, error) {
	m := map[string]pkg{}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		f := strings.SplitN(line, "\t", 4)
		if len(f) != 4 {
			return nil, fmt.Errorf("go list: unexpected line %q", line)
		}
		m[f[0]] = pkg{Standard: f[1] == "true", Files: f[2], Deps: splitDeps(f[3])}
	}
	return m, nil
}

// splitDeps splits a comma-joined Deps list. Commas, not spaces: a test
// variant's import path holds a space ("p [p.test]").
func splitDeps(s string) []string {
	var deps []string
	for _, d := range strings.Split(s, ",") {
		if d != "" {
			deps = append(deps, d)
		}
	}
	return deps
}

// differs reports whether path compiles differently on the two sides: it is
// missing on one, or its file lists differ. Standard packages never differ.
func differs(path string, ref, pass map[string]pkg) bool {
	r, inRef := ref[path]
	p, inPass := pass[path]
	if (inRef && r.Standard) || (inPass && p.Standard) {
		return false
	}
	if inRef != inPass {
		return true
	}
	return inRef && r.Files != p.Files
}

// delta returns, sorted, the pass roots to test under the pass tags: every
// pass root that is not a ref root, and every one whose package, test binary
// (P.test) or a non-standard dependency of either differs between the sides.
func delta(refRoots, passRoots []string, ref, pass map[string]pkg) []string {
	inRef := map[string]bool{}
	for _, r := range refRoots {
		inRef[r] = true
	}
	seen := map[string]bool{}
	var keep []string
	for _, p := range passRoots {
		if seen[p] {
			continue
		}
		seen[p] = true
		if !inRef[p] || rootDiffers(p, ref, pass) {
			keep = append(keep, p)
		}
	}
	sort.Strings(keep)
	return keep
}

func rootDiffers(p string, ref, pass map[string]pkg) bool {
	for _, k := range []string{p, p + ".test"} {
		if differs(k, ref, pass) {
			return true
		}
		for _, side := range []map[string]pkg{ref, pass} {
			for _, d := range side[k].Deps {
				if differs(d, ref, pass) {
					return true
				}
			}
		}
	}
	return false
}

func run(args []string, l lister, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tagpasspkgs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	refTags := fs.String("ref-tags", "", "build tags of the reference run (required; may be empty)")
	refRace := fs.Bool("ref-race", false, "the reference run builds with -race")
	refExclude := fs.String("ref-exclude", "", "Go regexp of import paths the reference run drops from its roots")
	tags := fs.String("tags", "", "build tags of the pass (required; may be empty)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if err := check(set, fs.Args()); err != nil {
		fmt.Fprintln(stderr, "tagpasspkgs:", err)
		return 2
	}
	var exclude *regexp.Regexp
	if *refExclude != "" {
		var err error
		if exclude, err = regexp.Compile(*refExclude); err != nil {
			fmt.Fprintln(stderr, "tagpasspkgs: -ref-exclude:", err)
			return 2
		}
	}
	refFlags := []string{"-tags=" + *refTags}
	if *refRace {
		refFlags = append(refFlags, "-race")
	}
	refRoots, ref, err := l.side(refFlags, fs.Args())
	if err != nil {
		fmt.Fprintln(stderr, "tagpasspkgs:", err)
		return 1
	}
	if exclude != nil {
		kept := refRoots[:0]
		for _, r := range refRoots {
			if !exclude.MatchString(r) {
				kept = append(kept, r)
			}
		}
		refRoots = kept
	}
	passRoots, pass, err := l.side([]string{"-tags=" + *tags}, fs.Args())
	if err != nil {
		fmt.Fprintln(stderr, "tagpasspkgs:", err)
		return 1
	}
	for _, p := range delta(refRoots, passRoots, ref, pass) {
		fmt.Fprintln(stdout, p)
	}
	return 0
}

func check(set map[string]bool, patterns []string) error {
	switch {
	case !set["ref-tags"]:
		return errors.New("-ref-tags is required")
	case !set["tags"]:
		return errors.New("-tags is required")
	case len(patterns) == 0:
		return errors.New("no package patterns")
	}
	return nil
}

func main() {
	os.Exit(run(os.Args[1:], lister{}, os.Stdout, os.Stderr))
}
