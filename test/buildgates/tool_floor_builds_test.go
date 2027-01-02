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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/version"
)

// floorLoop opens the recipes' loop over GO_TOOL_DEPENDENCY_FLOORS.
const floorLoop = "for floor "

// floorBuildProblems names each Go tool a recipe builds after raising
// GO_TOOL_DEPENDENCY_FLOORS without resolving the tool again in between. A
// raised module can import a module go.sum does not have yet, which `go build`
// refuses (#3965: grpc v1.86.0 raised otel, which imports otel/log).
// It also names each tool whose floors do not go to one `go get`: applied one
// at a time, a later floor below what an earlier one requires silently lowers
// the earlier one; resolved together, such a list fails the build (#3746).
func floorBuildProblems(recipe string, tools []string) []string {
	var problems []string
	for _, tool := range tools {
		first := strings.Index(recipe, tool+"@")
		if first < 0 {
			problems = append(problems, tool+" is never resolved at its pin")
			continue
		}
		rest := recipe[first:]
		loop := strings.Index(rest, floorLoop)
		if loop < 0 {
			problems = append(problems, tool+" is built with no floors")
			continue
		}
		rest = rest[loop:]
		build := strings.Index(rest, "go build ")
		if build < 0 {
			problems = append(problems, tool+" is not built after its floors")
			continue
		}
		// The Makefile doubles its dollars.
		text := strings.ReplaceAll(rest[:build], "$$", "$")
		body, _, _ := strings.Cut(text, "done;")
		if strings.Contains(body, "go get ") {
			problems = append(problems, tool+" raises its floors one go get each")
		}
		if !strings.Contains(text, "go get $floors;") {
			problems = append(problems, tool+" never applies its floors together")
		}
		if !strings.Contains(rest[:build], tool+"@") {
			problems = append(problems, tool+" is not resolved again between its floors and go build")
		}
	}
	return problems
}

func TestFloorBuilds_ResolveTheToolAgain(t *testing.T) {
	const (
		gosec = "github.com/securego/gosec/v2/cmd/gosec"
		trivy = "github.com/aquasecurity/trivy/cmd/trivy"
		buf   = "github.com/bufbuild/buf/cmd/buf"
	)
	for file, tools := range map[string][]string{
		"Makefile":                             {gosec},
		"build/docker/devcontainer/Dockerfile": {gosec, trivy, buf},
		// build_with_floors takes the tool's package as its second argument.
		"deployments/agents/software-factory-worker/Dockerfile":                           {`go get "$2`},
		"deployments/agents/software-factory-worker/variants/trusted-firmware.Dockerfile": {trivy},
	} {
		t.Run(file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(file)))
			if err != nil {
				t.Fatal(err)
			}
			for _, problem := range floorBuildProblems(string(data), tools) {
				t.Errorf("%s: %s", file, problem)
			}
		})
	}
}

// TestToolchainImage_BufFloorsOnlyRaise runs the image's floor loop for buf
// with a stand-in for `go list -m`: a floor below what buf resolves to is not
// applied, because lowering a module lowers buf with it.
func TestToolchainImage_BufFloorsOnlyRaise(t *testing.T) {
	recipe := readFile(t, filepath.Join(repoRoot, "build", "docker", "devcontainer", "Dockerfile"))
	_, rest, ok := strings.Cut(recipe, "github.com/bufbuild/buf/cmd/buf@")
	if !ok {
		t.Fatal("the toolchain image does not build buf")
	}
	_, rest, ok = strings.Cut(rest, floorLoop)
	if !ok {
		t.Fatal("buf is built with no floors")
	}
	body, _, ok := strings.Cut(rest, "done;")
	if !ok {
		t.Fatal("buf's floor loop does not end")
	}
	script := `set -eu
pin() { printf '%s' 'm.test/older@v0.54.0 m.test/newer@v0.54.0 m.test/same@v0.54.0 m.test/pseudo@v0.54.0 m.test/absent@v0.54.0'; }
go() {
    for module in "$@"; do :; done
    case "$module" in
        m.test/older) echo v0.9.0 ;;
        m.test/newer) echo v0.55.0 ;;
        m.test/same) echo v0.54.0 ;;
        m.test/pseudo) echo v0.53.1-0.20261126161324-9b1bd87ef490 ;;
        *) return 1 ;;
    esac
}
floors=""
` + floorLoop + body + `done
printf '%s' "$floors"
`
	cmd := exec.CommandContext(t.Context(), "sh")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("buf's floor loop: %v\n%s", err, out)
	}
	if got, want := strings.TrimSpace(string(out)), "m.test/older@v0.54.0 m.test/pseudo@v0.54.0"; got != want {
		t.Errorf("floors applied to buf = %q, want %q", got, want)
	}
}

// TestInstallBuf_InstallsThePinnedVersion checks that a developer's buf is the
// image's: `make install-buf` installs BUF_VERSION, whatever buf is on PATH.
func TestInstallBuf_InstallsThePinnedVersion(t *testing.T) {
	pins, err := version.Toolchain()
	if err != nil {
		t.Fatal(err)
	}
	recipe := repoMakeDryRun(t, "install-buf")
	if want := "install github.com/bufbuild/buf/cmd/buf@" + pins["BUF_VERSION"]; !strings.Contains(recipe, want) {
		t.Errorf("make -n install-buf does not run %q:\n%s", want, recipe)
	}
	if strings.Contains(recipe, "command -v buf") {
		t.Errorf("make -n install-buf keeps a buf of another version:\n%s", recipe)
	}
}

// fakeBufGo is a go command whose `install` writes a buf of the version asked
// for into GOBIN and whose `run` runs the buf it is handed. It logs both to the
// file FAKE_LOG names; FAKE_FAIL=1 fails the install, FAKE_LIE=1 installs
// another version.
const fakeBufGo = `#!/bin/sh
case "$1" in
install)
    echo "install $2" >> "$FAKE_LOG"
    [ -z "${FAKE_FAIL:-}" ] || { echo "no network" >&2; exit 1; }
    v="${2##*@v}"
    [ -z "${FAKE_LIE:-}" ] || v=0.0.1
    { echo '#!/bin/sh'; sleep 0.2; echo "echo $v"; } > "$GOBIN/buf"
    chmod 0755 "$GOBIN/buf" ;;
run)
    [ "$3" = -buf ] || { echo "unexpected arguments: $*" >&2; exit 3; }
    echo "run $4 $("$4" --version)" >> "$FAKE_LOG" ;;
esac
`

// writeExecutable writes a script its owner can run.
func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

// TestProtoBreaking_InstallsThePinnedBuf runs `make proto-breaking` with no buf
// on PATH and a stand-in for go: it installs BUF_VERSION into BUF_DIR once,
// replaces a buf of another version, fails when the install does, and two runs
// at the same time both pass.
func TestProtoBreaking_InstallsThePinnedBuf(t *testing.T) {
	pins, err := version.Toolchain()
	if err != nil {
		t.Fatal(err)
	}
	pin := pins["BUF_VERSION"]
	install := "install github.com/bufbuild/buf/cmd/buf@" + pin
	plain := strings.TrimPrefix(pin, "v")
	const absent = "no-such-buf"

	goCmd := filepath.Join(t.TempDir(), "go")
	writeExecutable(t, goCmd, fakeBufGo)
	type fixture struct{ dir, log string }
	newFixture := func(t *testing.T) fixture {
		return fixture{dir: filepath.Join(t.TempDir(), "tools"), log: filepath.Join(t.TempDir(), "log")}
	}
	command := func(t *testing.T, f fixture, buf string, env ...string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), "make", "--no-print-directory", "-C", repoRoot, "proto-breaking",
			"GOCMD="+goCmd, "BUF="+buf, "BUF_DIR="+f.dir, "PROTO_QRDB_DIR=/qrdb")
		cmd.Env = cleanMakeEnv(append([]string{"FAKE_LOG=" + f.log}, env...)...)
		return cmd
	}
	mustRun := func(t *testing.T, f fixture, buf string) {
		t.Helper()
		if out, err := command(t, f, buf).CombinedOutput(); err != nil {
			t.Fatalf("make proto-breaking: %v\n%s", err, out)
		}
	}
	wantLog := func(t *testing.T, f fixture, want ...string) {
		t.Helper()
		if got := strings.TrimSpace(readFile(t, f.log)); got != strings.Join(want, "\n") {
			t.Errorf("the target ran:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
		}
	}
	onlyBuf := func(t *testing.T, f fixture) {
		t.Helper()
		entries, err := os.ReadDir(f.dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "buf" {
			t.Errorf("BUF_DIR holds %v, want buf alone", entries)
		}
	}

	t.Run("installed once and kept", func(t *testing.T) {
		f := newFixture(t)
		mustRun(t, f, absent)
		mustRun(t, f, absent)
		run := "run " + f.dir + "/buf " + plain
		wantLog(t, f, install, run, run)
		onlyBuf(t, f)
	})
	t.Run("another version is replaced", func(t *testing.T) {
		f := newFixture(t)
		if err := os.MkdirAll(f.dir, 0o750); err != nil {
			t.Fatal(err)
		}
		writeExecutable(t, filepath.Join(f.dir, "buf"), "#!/bin/sh\necho 0.0.1\n")
		mustRun(t, f, absent)
		wantLog(t, f, install, "run "+f.dir+"/buf "+plain)
	})
	t.Run("the buf on PATH is used", func(t *testing.T) {
		f := newFixture(t)
		buf := filepath.Join(t.TempDir(), "buf")
		writeExecutable(t, buf, "#!/bin/sh\necho 9.9.9\n")
		mustRun(t, f, buf)
		wantLog(t, f, "run "+buf+" 9.9.9")
	})
	for _, fault := range []string{"FAKE_FAIL=1", "FAKE_LIE=1"} {
		t.Run("a bad install fails "+fault, func(t *testing.T) {
			f := newFixture(t)
			if out, err := command(t, f, absent, fault).CombinedOutput(); err == nil {
				t.Fatalf("make proto-breaking passed without buf:\n%s", out)
			}
			wantLog(t, f, install)
			if _, err := os.Stat(filepath.Join(f.dir, "buf")); !os.IsNotExist(err) {
				t.Errorf("a failed install left a buf behind (stat: %v)", err)
			}
		})
	}
	t.Run("two at the same time", func(t *testing.T) {
		f := newFixture(t)
		var wg sync.WaitGroup
		for range 2 {
			cmd := command(t, f, absent)
			wg.Go(func() {
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Errorf("make proto-breaking: %v\n%s", err, out)
				}
			})
		}
		wg.Wait()
		if got := strings.Count(readFile(t, f.log), "run "+f.dir+"/buf "+plain); got != 2 {
			t.Errorf("%d of 2 targets ran buf %s:\n%s", got, plain, readFile(t, f.log))
		}
		onlyBuf(t, f)
	})
	t.Run("git ignores BUF_DIR", func(t *testing.T) {
		buf := filepath.Join(makePrint(t, nil, "BUF_DIR"), "buf")
		if out, err := exec.CommandContext(t.Context(), "git", "-C", repoRoot, "check-ignore", buf).CombinedOutput(); err != nil {
			t.Errorf("git does not ignore %s: %v\n%s", buf, err, out)
		}
	})
}

func TestFloorBuildProblems_NamesEachBrokenRecipe(t *testing.T) {
	const (
		collect = "for floor in $F; do floors=\"$floors $floor\"; done; "
		loop    = collect + "go get $floors; "
		oneEach = "for floor in $F; do go get $floor; done; "
	)
	for name, tc := range map[string]struct{ recipe, want string }{
		"resolved again":  {"go get tool@v1; " + loop + "go get tool@v1; go build tool", ""},
		"not again":       {"go get tool@v1; " + loop + "go build tool", "not resolved again"},
		"again too late":  {"go get tool@v1; " + loop + "go build tool; go get tool@v1", "not resolved again"},
		"never resolved":  {loop + "go build tool", "never resolved"},
		"no floors":       {"go get tool@v1; go build tool", "no floors"},
		"no build at all": {"go get tool@v1; " + loop, "not built"},
		"one get each":    {"go get tool@v1; " + oneEach + "go get tool@v1; go build tool", "one go get each"},
		"never applied":   {"go get tool@v1; " + collect + "go get tool@v1; go build tool", "never applies its floors together"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(floorBuildProblems(tc.recipe, []string{"tool"}), "\n")
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}

// openTofuBuildSteps are the steps of the toolchain image's OpenTofu build, in
// their order: the pinned commit, checked and tagged with its release, then the
// floors applied together, the tool resolved again, and the release build's
// flags. Without the tag Go stamps the binary v0.0.0, which the image scan
// reports for every advisory OpenTofu ever fixed (#4663).
var openTofuBuildSteps = []string{
	`tofu_commit="$(pin OPENTOFU_COMMIT)"`,
	`git fetch -q --depth 1 https://github.com/opentofu/opentofu.git "${tofu_commit}";`,
	`[ "$(git rev-parse HEAD)" = "${tofu_commit}" ] || {`,
	`[ "$(cat version/VERSION)" = "${tofu_version#v}" ] || {`,
	`git tag "${tofu_version}";`,
	floorLoop,
	`go get $floors;`,
	`go get ./cmd/tofu;`,
	`go build -mod=readonly -trimpath -ldflags "-s -w -X 'github.com/opentofu/opentofu/version.dev=no'" -o "${GOBIN}/tofu" ./cmd/tofu;`,
}

// openTofuBuildProblems names each step of openTofuBuildSteps the recipe lacks
// or runs out of order, and a download of OpenTofu's release binary.
func openTofuBuildProblems(recipe string) []string {
	var problems []string
	if strings.Contains(recipe, "opentofu/opentofu/releases/download") {
		problems = append(problems, "downloads the OpenTofu release binary, which links vulnerable modules")
	}
	rest := recipe
	for _, step := range openTofuBuildSteps {
		i := strings.Index(rest, step)
		if i < 0 {
			problems = append(problems, "no "+step+" after the step before it")
			continue
		}
		rest = rest[i+len(step):]
	}
	for _, env := range []string{"GOSUMDB", "GONOSUMDB", "GOINSECURE", "GOPRIVATE", "GOFLAGS=-mod=mod"} {
		if strings.Contains(recipe, env) {
			problems = append(problems, "sets "+env+"; the modules are checked against go.sum and the checksum database")
		}
	}
	return problems
}

func TestToolchainImage_BuildsOpenTofuFromSource(t *testing.T) {
	const file = "build/docker/devcontainer/Dockerfile"
	data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range openTofuBuildProblems(string(data)) {
		t.Errorf("%s: %s", file, problem)
	}
	mk, err := os.ReadFile(filepath.Join("..", "..", "pkg", "version", "toolchain.mk"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^OPENTOFU_COMMIT := [0-9a-f]{40}$`).Match(mk) {
		t.Error("toolchain.mk pins no OPENTOFU_COMMIT, the full commit of the OPENTOFU_VERSION tag")
	}
	if !regexp.MustCompile(`(?m)^GO_TOOL_DEPENDENCY_FLOORS := .*github\.com/go-jose/go-jose/v4@v4\.1\.([6-9]|[1-9][0-9])\b`).Match(mk) {
		t.Error("GO_TOOL_DEPENDENCY_FLOORS raises github.com/go-jose/go-jose/v4 to no version from v4.1.6 on")
	}
}

func TestOpenTofuBuildProblems_NamesEachBrokenRecipe(t *testing.T) {
	good := strings.Join(openTofuBuildSteps, " ")
	for name, tc := range map[string]struct{ recipe, want string }{
		"good":             {good, ""},
		"release binary":   {good + " curl https://github.com/opentofu/opentofu/releases/download/v1/tofu.tar.gz", "release binary"},
		"no commit check":  {strings.Replace(good, openTofuBuildSteps[2], "", 1), "git rev-parse HEAD"},
		"no version check": {strings.Replace(good, openTofuBuildSteps[3], "", 1), "version/VERSION"},
		"no release tag":   {strings.Replace(good, openTofuBuildSteps[4], "", 1), "git tag"},
		"not again":        {strings.Replace(good, openTofuBuildSteps[7], "", 1), "go get ./cmd/tofu"},
		"again too late":   {strings.Replace(good, openTofuBuildSteps[7], "", 1) + " " + openTofuBuildSteps[7], "go build"},
		"no sum database":  {good + " GOSUMDB=off", "GOSUMDB"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(openTofuBuildProblems(tc.recipe), "\n")
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}
