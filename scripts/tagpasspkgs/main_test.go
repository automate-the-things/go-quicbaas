package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// listing builds a go list map from "path=files;dep,dep" entries. A path
// starting with "std:" is a standard-library package.
func listing(entries ...string) map[string]pkg {
	m := map[string]pkg{}
	for _, e := range entries {
		std := strings.HasPrefix(e, "std:")
		e = strings.TrimPrefix(e, "std:")
		path, rest, _ := strings.Cut(e, "=")
		files, deps, _ := strings.Cut(rest, ";")
		m[path] = pkg{Standard: std, Files: files, Deps: splitDeps(deps)}
	}
	return m
}

func TestDelta(t *testing.T) {
	cases := []struct {
		name      string
		refRoots  []string
		passRoots []string
		ref, pass map[string]pkg
		want      []string
	}{
		{
			name:     "identical package dropped",
			refRoots: []string{"m/a"}, passRoots: []string{"m/a"},
			ref:  listing("m/a=a.go;m/b,fmt", "m/b=b.go;", "std:fmt=print.go;"),
			pass: listing("m/a=a.go;m/b,fmt", "m/b=b.go;", "std:fmt=print.go;"),
		},
		{
			name:     "own file differs kept",
			refRoots: []string{"m/a"}, passRoots: []string{"m/a"},
			ref:  listing("m/a=a.go a_on.go;"),
			pass: listing("m/a=a.go a_off.go;"),
			want: []string{"m/a"},
		},
		{
			name:     "a dependency differs kept",
			refRoots: []string{"m/a", "m/b"}, passRoots: []string{"m/a", "m/b"},
			ref:  listing("m/a=a.go;m/b,m/c", "m/b=b.go;", "m/c=c_on.go;"),
			pass: listing("m/a=a.go;m/b,m/c", "m/b=b.go;", "m/c=c_off.go;"),
			want: []string{"m/a"},
		},
		{
			name:     "a test-only import differs kept",
			refRoots: []string{"m/a"}, passRoots: []string{"m/a"},
			ref:  listing("m/a=a.go;", "m/a.test=;m/a [m/a.test],m/t", "m/a [m/a.test]=a.go;m/t", "m/t=t_on.go;"),
			pass: listing("m/a=a.go;", "m/a.test=;m/a [m/a.test],m/t", "m/a [m/a.test]=a.go;m/t", "m/t=t_off.go;"),
			want: []string{"m/a"},
		},
		{
			name:     "a !race-only test file kept",
			refRoots: []string{"m/s"}, passRoots: []string{"m/s"},
			ref:  listing("m/s=s.go|race_test.go;", "m/s.test=;m/s [m/s.test]", "m/s [m/s.test]=s.go|race_test.go;"),
			pass: listing("m/s=s.go|race_test.go;", "m/s.test=;m/s [m/s.test]", "m/s [m/s.test]=s.go|norace_test.go;"),
			want: []string{"m/s"},
		},
		{
			name:     "a package only under the pass tag set kept (OnlyFoo)",
			refRoots: []string{"m/a"}, passRoots: []string{"m/a", "m/onlyfoo"},
			ref:  listing("m/a=a.go;"),
			pass: listing("m/a=a.go;", "m/onlyfoo=o.go;"),
			want: []string{"m/onlyfoo"},
		},
		{
			name:     "a package only under the ref set not printed",
			refRoots: []string{"m/a", "m/onlyref"}, passRoots: []string{"m/a"},
			ref:  listing("m/a=a.go;", "m/onlyref=o.go;"),
			pass: listing("m/a=a.go;"),
		},
		{
			name:     "a standard-library difference ignored",
			refRoots: []string{"m/a"}, passRoots: []string{"m/a"},
			ref:  listing("m/a=a.go;runtime,runtime/race", "std:runtime=r.go race.go;", "std:runtime/race=x.go;"),
			pass: listing("m/a=a.go;runtime", "std:runtime=r.go;"),
		},
		{
			name:     "an excluded /proto root kept",
			refRoots: []string{"m/a"}, passRoots: []string{"m/a", "m/x/proto"},
			ref:  listing("m/a=a.go;", "m/x/proto=p.go;"),
			pass: listing("m/a=a.go;", "m/x/proto=p.go;"),
			want: []string{"m/x/proto"},
		},
		{
			name:     "a test binary only on one side kept",
			refRoots: []string{"m/a"}, passRoots: []string{"m/a"},
			ref:  listing("m/a=a.go;"),
			pass: listing("m/a=a.go;", "m/a.test=;"),
			want: []string{"m/a"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := delta(tc.refRoots, tc.passRoots, tc.ref, tc.pass)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("delta = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRunRefusesMissingFlags(t *testing.T) {
	for _, args := range [][]string{
		{"-tags", "foo", "./..."},
		{"-ref-tags", "", "./..."},
		{"-ref-tags", "", "-tags", "foo"},
	} {
		var out, errb bytes.Buffer
		if rc := run(args, lister{dir: t.TempDir()}, &out, &errb); rc == 0 || out.Len() != 0 {
			t.Errorf("run(%q) = %d, stdout %q; want non-zero and no output", args, rc, out.String())
		}
	}
}

// writeModule writes the end-to-end module: files maps a relative path to
// its contents.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func moduleLister(t *testing.T, dir string) lister {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go command is not on PATH")
	}
	return lister{dir: dir, env: append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOPROXY=off", "CGO_ENABLED=0")}
}

// TestRunEndToEndOnlyFoo runs the real go list path over a module with
// ref tags "" and pass tags "foo".
func TestRunEndToEndOnlyFoo(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"go.mod":                    "module example.com/tp\n\ngo 1.21\n",
		"same/same.go":              "package same\n\nfunc F() int { return 1 }\n",
		"same/same_test.go":         "package same\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { _ = F() }\n",
		"split/on.go":               "//go:build foo\n\npackage split\n\nfunc V() int { return 1 }\n",
		"split/off.go":              "//go:build !foo\n\npackage split\n\nfunc V() int { return 0 }\n",
		"user/user.go":              "package user\n\nimport \"example.com/tp/split\"\n\nfunc U() int { return split.V() }\n",
		"testuser/testuser.go":      "package testuser\n\nfunc T() int { return 2 }\n",
		"testuser/testuser_test.go": "package testuser\n\nimport (\n\t\"testing\"\n\n\t\"example.com/tp/split\"\n)\n\nfunc TestT(t *testing.T) { _ = T() + split.V() }\n",
		"onlyfoo/onlyfoo.go":        "//go:build foo\n\npackage onlyfoo\n\nfunc O() int { return 3 }\n",
		"x/proto/p.go":              "package proto\n\nfunc P() int { return 4 }\n",
	})
	l := moduleLister(t, dir)
	var out, errb bytes.Buffer
	rc := run([]string{"-ref-tags", "", "-ref-exclude", "/proto$", "-tags", "foo", "./..."}, l, &out, &errb)
	if rc != 0 {
		t.Fatalf("run = %d, stderr:\n%s", rc, errb.String())
	}
	got := strings.Fields(out.String())
	want := []string{"example.com/tp/onlyfoo", "example.com/tp/split", "example.com/tp/testuser", "example.com/tp/user", "example.com/tp/x/proto"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("printed %q, want %q", got, want)
	}
}

// TestRunPrintsNothingWhenGoListFails: a broken package fails go list, and
// no partial list is printed.
func TestRunPrintsNothingWhenGoListFails(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"go.mod":     "module example.com/tp\n\ngo 1.21\n",
		"ok/ok.go":   "package ok\n",
		"bad/bad.go": "package bad\n\nimport \"example.com/tp/missing\"\n",
	})
	var out, errb bytes.Buffer
	if rc := run([]string{"-ref-tags", "", "-tags", "foo", "./..."}, moduleLister(t, dir), &out, &errb); rc == 0 || out.Len() != 0 {
		t.Fatalf("run = %d, stdout %q; want non-zero and no output", rc, out.String())
	}
}
