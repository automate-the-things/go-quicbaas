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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #4181: every FIPS artifact is built with the one Go Cryptographic Module
// that pkg/version/toolchain.mk pins, and the release refuses one that does
// not record it.

const (
	fipsCheckScript = "scripts/check-fips-module.sh"
	fipsPinCommand  = "sh " + fipsCheckScript + " --pin"
	// releaseBuildScript builds the release binaries and checks each of them.
	releaseBuildScript = "scripts/release-build.sh"
	// fipsClaim is the only claim allowed about a FIPS artifact.
	fipsClaim = "Built on the Go Cryptographic Module v1.26.0, NIST certificate 5581, run in its approved mode."
)

var (
	fipsPinLine    = regexp.MustCompile(`(?m)^FIPS_MODULE := (\S+)$`)
	fipsRecordLine = regexp.MustCompile(`(?m)^FIPS_MODULE_RECORD := (\S+)$`)
	fipsPinShape   = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	fipsHash       = regexp.MustCompile(`^[0-9a-f]{8}$`)

	// fipsLiteral is a literal given to a variable that selects the module, by
	// `=`, a make assignment, YAML's `:` or Docker's `ENV NAME value`.
	fipsLiteral = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])(GOFIPS140|FIPS_TEST_MODULE)(?:\s*[:?+!]*=\s*|["']?:\s+|\s+)["']?([A-Za-z0-9][A-Za-z0-9._-]*)`)
	// fipsPinSet is any assignment to the pin itself.
	fipsPinSet = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])FIPS_MODULE(?:_RECORD)?\s*(?:[:?+!]*=|:\s)`)

	fipsClaimVersion = regexp.MustCompile(`Go Cryptographic Module (v\d+(?:\.\d+)*)`)
	fipsBadClaim     = regexp.MustCompile(`(?i)complian(?:t|ce)|validated|certified`)
)

func fipsToolchain(t *testing.T) string {
	t.Helper()
	return readFile(t, filepath.Join(repoRoot, "pkg", "version", "toolchain.mk"))
}

// fipsModulePin is the FIPS_MODULE that pkg/version/toolchain.mk pins.
func fipsModulePin(t *testing.T) string {
	t.Helper()
	m := fipsPinLine.FindStringSubmatch(fipsToolchain(t))
	if m == nil {
		t.Fatal("pkg/version/toolchain.mk has no FIPS_MODULE line")
	}
	return m[1]
}

// fipsPinProblems reports what is wrong with the two pin lines of toolchain.mk.
func fipsPinProblems(body string) []string {
	pins := fipsPinLine.FindAllStringSubmatch(body, -1)
	records := fipsRecordLine.FindAllStringSubmatch(body, -1)
	if len(pins) != 1 || len(records) != 1 {
		return []string{fmt.Sprintf("toolchain.mk has %d FIPS_MODULE and %d FIPS_MODULE_RECORD lines, want one of each", len(pins), len(records))}
	}
	var problems []string
	pin, record := pins[0][1], records[0][1]
	if !fipsPinShape.MatchString(pin) {
		problems = append(problems, fmt.Sprintf("FIPS_MODULE %q is not a module version", pin))
	}
	if hash, ok := strings.CutPrefix(record, pin+"-"); !ok || !fipsHash.MatchString(hash) {
		problems = append(problems, fmt.Sprintf("FIPS_MODULE_RECORD %q is not %s- and eight hex digits", record, pin))
	}
	return problems
}

func TestFIPSModuleHasOnePin(t *testing.T) {
	for _, p := range fipsPinProblems(fipsToolchain(t)) {
		t.Error(p)
	}
}

func TestFIPSPinProblems_Mutations(t *testing.T) {
	const pin, record = "FIPS_MODULE := v1.26.0\n", "FIPS_MODULE_RECORD := v1.26.0-cd900eea\n"
	cases := []struct {
		name, body string
		reported   bool
	}{
		{"both", pin + record, false},
		{"no pin", record, true},
		{"no record", pin, true},
		{"two pins", pin + pin + record, true},
		{"empty pin", "FIPS_MODULE :=\n" + record, true},
		{"alias", "FIPS_MODULE := certified\nFIPS_MODULE_RECORD := certified-cd900eea\n", true},
		{"record of another version", pin + "FIPS_MODULE_RECORD := v1.0.0-c2097c7c\n", true},
		{"bare record", pin + "FIPS_MODULE_RECORD := v1.26.0\n", true},
		{"short hash", pin + "FIPS_MODULE_RECORD := v1.26.0-cd900ee\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fipsPinProblems(tc.body); (len(got) > 0) != tc.reported {
				t.Errorf("fipsPinProblems(%q) = %v, want reported=%v", tc.body, got, tc.reported)
			}
		})
	}
}

// fipsLiteralProblems reports each line of a build file that gives the module
// a literal value, or that sets the pin. Comment lines do not count, and
// `GOFIPS140=off` is allowed in scripts/release-build.sh.
func fipsLiteralProblems(name, body string) []string {
	var problems []string
	for i, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") {
			continue
		}
		for _, m := range fipsLiteral.FindAllStringSubmatch(line, -1) {
			// `NAME value` with a space is an assignment only in a Dockerfile.
			if !strings.ContainsAny(m[0], "=:") && !strings.HasPrefix(line, "ENV ") {
				continue
			}
			if name == "scripts/release-build.sh" && m[2] == "off" {
				continue
			}
			problems = append(problems, fmt.Sprintf("%s:%d: %s is the literal %s, want the pin of toolchain.mk", name, i+1, m[1], m[2]))
		}
		if fipsPinSet.MatchString(line) {
			problems = append(problems, fmt.Sprintf("%s:%d: sets the pin outside toolchain.mk: %s", name, i+1, line))
		}
		if name == "Dockerfile.fips" && strings.Contains(line, " go build ") && !strings.Contains(line, `pin="$(`+fipsPinCommand+`)" && GOFIPS140="${pin}" `) {
			problems = append(problems, fmt.Sprintf("%s:%d: go build does not take GOFIPS140 from %s", name, i+1, fipsPinCommand))
		}
	}
	return problems
}

func TestFIPSModuleIsNeverALiteral(t *testing.T) {
	files := []string{"Makefile", "Dockerfile", "Dockerfile.cli", "Dockerfile.fips", releaseWorkflowPath, ".github/workflows/nightly.yml"}
	scripts, err := filepath.Glob(filepath.Join(repoRoot, "scripts", "*.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range scripts {
		if !strings.HasSuffix(s, "_test.sh") {
			files = append(files, "scripts/"+filepath.Base(s))
		}
	}
	for _, need := range []string{fipsCheckScript, "scripts/release-build.sh"} {
		if !slices.Contains(files, need) {
			t.Errorf("%s is missing", need)
		}
	}
	for _, f := range files {
		for _, p := range fipsLiteralProblems(f, readFile(t, filepath.Join(repoRoot, filepath.FromSlash(f)))) {
			t.Error(p)
		}
	}
}

func TestFIPSLiteralProblems_Mutations(t *testing.T) {
	cases := []struct {
		name, file, body string
		reported         bool
	}{
		{"make latest", "Makefile", "\tCGO_ENABLED=0 GOFIPS140=latest $(GOBUILD)\n", true},
		{"make variable", "Makefile", "GOFIPS140 := v1.26.0\n", true},
		{"test module", "Makefile", "FIPS_TEST_MODULE ?= latest\n", true},
		{"second pin", "Makefile", "FIPS_MODULE := v1.0.0\n", true},
		{"docker arg", "Dockerfile.fips", "ARG GOFIPS140=v1.0.0\n", true},
		{"docker env", "Dockerfile.fips", "ENV GOFIPS140 v1.0.0\n", true},
		{"docker build without the pin", "Dockerfile.fips", "RUN CGO_ENABLED=0 go build ./cmd/quicbaas\n", true},
		{"yaml", "nightly.yml", "      GOFIPS140: latest\n", true},
		{"quoted yaml", "nightly.yml", "      GOFIPS140: 'v1.0.0'\n", true},
		{"quoted export", "release.yml", "export GOFIPS140=\"v1.26.0\"\n", true},
		{"off elsewhere", "release.yml", "export GOFIPS140=off\n", true},
		{"off in release-build.sh", "scripts/release-build.sh", "export GOFIPS140=off\n", false},
		{"make reference", "Makefile", "\tGOFIPS140=$(FIPS_MODULE) $(GOBUILD)\n", false},
		{"make default", "Makefile", "FIPS_TEST_MODULE ?= $(FIPS_MODULE)\n", false},
		{"shell reference", "nightly.yml", "echo \"GOFIPS140=${module}\" >> \"$GITHUB_ENV\"\n", false},
		{"docker pin", "Dockerfile.fips", "RUN pin=\"$(sh scripts/check-fips-module.sh --pin)\" && GOFIPS140=\"${pin}\" CGO_ENABLED=0 go build ./cmd/quicbaas\n", false},
		{"prose", "Makefile", "\techo \"GOFIPS140 not set (standard build)\"\n", false},
		{"unset", "release.yml", "unset GOFIPS140\n", false},
		{"comment", "Makefile", "# GOFIPS140=latest\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fipsLiteralProblems(tc.file, tc.body); (len(got) > 0) != tc.reported {
				t.Errorf("fipsLiteralProblems(%q, %q) = %v, want reported=%v", tc.file, tc.body, got, tc.reported)
			}
		})
	}
}

// fipsWorkflow is the part of a workflow the checks below read.
type fipsWorkflow struct {
	Jobs map[string]struct {
		releaseJob `yaml:",inline"`
		Env        map[string]string `yaml:"env"`
		Strategy   struct {
			FailFast *bool `yaml:"fail-fast"`
			Matrix   struct {
				Shard   []string            `yaml:"shard"`
				Module  []string            `yaml:"module"`
				Exclude []map[string]string `yaml:"exclude"`
			} `yaml:"matrix"`
		} `yaml:"strategy"`
	} `yaml:"jobs"`
}

// trimmedLines returns the lines of a script without indentation, blank
// lines and comment lines.
func trimmedLines(script string) []string {
	var lines []string
	for _, l := range strings.Split(script, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			lines = append(lines, l)
		}
	}
	return lines
}

// containsRun reports whether want is a run of consecutive lines in lines.
func containsRun(lines, want []string) bool {
	for i := 0; i+len(want) <= len(lines); i++ {
		if slices.Equal(lines[i:i+len(want)], want) {
			return true
		}
	}
	return false
}

// fipsReleaseWorkflow is the part of release.yml that decides whether a binary
// was checked before it is uploaded.
type fipsReleaseWorkflow struct {
	Jobs map[string]struct {
		ContinueOnError any `yaml:"continue-on-error"`
		Strategy        struct {
			Matrix struct {
				Include []map[string]string `yaml:"include"`
			} `yaml:"matrix"`
		} `yaml:"strategy"`
		Steps []fipsReleaseStep `yaml:"steps"`
	} `yaml:"jobs"`
}

type fipsReleaseStep struct {
	releaseStep     `yaml:",inline"`
	Env             map[string]string `yaml:"env"`
	ContinueOnError any               `yaml:"continue-on-error"`
}

// logicalLines returns trimmedLines with each continued line joined to the
// next one.
func logicalLines(script string) []string {
	var lines []string
	continued := false
	for _, l := range trimmedLines(script) {
		text, more := strings.CutSuffix(l, `\`)
		text = strings.TrimSpace(text)
		if continued {
			lines[len(lines)-1] += " " + text
		} else {
			lines = append(lines, text)
		}
		continued = more
	}
	return lines
}

// releaseBuildCall is the command that prepares the build container, with the
// arguments of the build script. No operator can follow the script.
var releaseBuildCall = regexp.MustCompile(`^CID=\$\(docker create [^|;&]* sh ` + regexp.QuoteMeta(releaseBuildScript) + ` ([^()|;&]*)\)$`)

// fipsBuildCallProblems reports what is wrong with the calls of the build
// script in one step, and whether the step has any.
func fipsBuildCallProblems(st fipsReleaseStep, fips bool) (called bool, problems []string) {
	const start = `docker start -a "$CID"`
	want := "standard"
	if fips {
		want = `"$VARIANT"`
	}
	lines := logicalLines(st.Run)
	for i, l := range lines {
		if !strings.Contains(l, releaseBuildScript) {
			continue
		}
		called = true
		m := releaseBuildCall.FindStringSubmatch(l)
		if m == nil {
			problems = append(problems, "does not call sh "+releaseBuildScript+" as the whole command of docker create, so its failure can be lost: "+l)
			continue
		}
		if args := strings.Fields(m[1]); len(args) != 4 || args[3] != want {
			problems = append(problems, fmt.Sprintf("calls %s with %q, want the variant %s", releaseBuildScript, args, want))
		}
		if !slices.Contains(lines[i+1:], start) {
			problems = append(problems, "does not run the build container with the plain command "+start)
		}
	}
	if !called {
		return false, nil
	}
	if fips && st.Env["VARIANT"] != "${{ matrix.variant }}" {
		problems = append(problems, fmt.Sprintf("sets VARIANT to %q, want ${{ matrix.variant }}", st.Env["VARIANT"]))
	}
	if slices.Contains(lines, "set +e") {
		problems = append(problems, "turns off set -e")
	}
	if continuesOnError(st.ContinueOnError) {
		problems = append(problems, "continues on error")
	}
	return true, problems
}

// continuesOnError reports a continue-on-error that is set to anything but
// false; an expression counts as set.
func continuesOnError(v any) bool { return v != nil && v != false }

// fipsReleaseProblems reports each job of release.yml that uploads binaries
// without building them, in the mode of their name, with
// scripts/release-build.sh, and what keeps that script from checking a binary
// before it writes the checksum.
func fipsReleaseProblems(raw, script string) []string {
	var wf fipsReleaseWorkflow
	if err := yaml.Unmarshal([]byte(raw), &wf); err != nil {
		return []string{fmt.Sprintf("release.yml: %v", err)}
	}
	problems := fipsBuildScriptProblems(script)
	uploads := 0
	for name, job := range wf.Jobs {
		var plain releaseJob
		for _, st := range job.Steps {
			plain.Steps = append(plain.Steps, st.releaseStep)
		}
		binaries, fips := false, false
		for _, f := range uploadedFiles(plain) {
			if strings.HasPrefix(f, "quicbaasd-") || strings.HasPrefix(f, "quicbaas-") {
				binaries = true
				fips = fips || strings.Contains(f, "-fips")
			}
		}
		if !binaries {
			continue
		}
		uploads++
		built := false
		for _, st := range job.Steps {
			if strings.HasPrefix(st.Uses, "softprops/action-gh-release@") {
				break
			}
			called, callProblems := fipsBuildCallProblems(st, fips)
			built = built || (called && st.If == "")
			for _, p := range callProblems {
				problems = append(problems, fmt.Sprintf("%s: step %q %s", name, st.Name, p))
			}
		}
		if !built {
			problems = append(problems, name+" uploads binaries without an unconditional step before it that calls sh "+releaseBuildScript)
		}
		if continuesOnError(job.ContinueOnError) {
			problems = append(problems, name+" continues on error")
		}
		if !fips {
			continue
		}
		for _, arch := range []string{"amd64", "arm64"} {
			for _, variant := range []string{"standard", "fips"} {
				if !slices.ContainsFunc(job.Strategy.Matrix.Include, func(leg map[string]string) bool {
					return leg["arch"] == arch && leg["variant"] == variant
				}) {
					problems = append(problems, fmt.Sprintf("%s has no %s leg for %s", name, variant, arch))
				}
			}
		}
	}
	if uploads != 2 {
		problems = append(problems, fmt.Sprintf("%d jobs upload binaries, want build-binaries and build-darwin-binaries", uploads))
	}
	return problems
}

var (
	// releasePinRead reads the pin; only die may follow a failure.
	releasePinRead = regexp.MustCompile(`^fips=\$\(` + regexp.QuoteMeta(fipsPinCommand) + `\)(?: \|\| die "[^"]*")?$`)
	releasePinSet  = regexp.MustCompile(`(?:^|[\s;])fips=`)
	// releaseCheckSkip is a line that can lead around the lines after it.
	releaseCheckSkip = regexp.MustCompile(`^(?:if|case|while|until|for|\{|\()(?:\s|$)|^(?:continue|break)\b|\|\||&&`)
)

// fipsBuildScriptProblems reports what keeps scripts/release-build.sh from
// building with the pinned module, or from checking every binary between its
// build and its checksum.
func fipsBuildScriptProblems(script string) []string {
	const check = "sh " + fipsCheckScript + ` "$variant" "$out/$name"`
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, releaseBuildScript+" "+fmt.Sprintf(format, args...))
	}
	lines := logicalLines(script)
	if len(lines) == 0 || lines[0] != "set -eu" || slices.Contains(lines, "set +e") {
		add("does not run under set -eu from its first command")
	}

	// The module: off, or the pin for the fips variant, and nothing else.
	pinAt, sets := -1, 0
	for i, l := range lines {
		if releasePinSet.MatchString(l) {
			sets++
		}
		if i >= 2 && i+1 < len(lines) && releasePinRead.MatchString(l) &&
			lines[i-2] == "fips=off" && lines[i-1] == `if [ "$variant" = fips ]; then` && lines[i+1] == "fi" {
			pinAt = i
		}
	}
	if pinAt < 0 || sets != 2 {
		add("does not take the module of the fips variant, and of it alone, from %s", fipsPinCommand)
	}

	loopAt, buildAt, checkAt, sumAt, exportAt := -1, -1, -1, -1, -1
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "for cmd in "):
			loopAt = i
		case strings.HasPrefix(l, "export ") && slices.Contains(strings.Fields(l), `GOFIPS140="$fips"`):
			exportAt = i
		case strings.Contains(l, "go build "):
			buildAt = i
			if !strings.HasSuffix(l, ` -o "$out/$name" "./cmd/$cmd"`) {
				add("builds another file than the one it checks: %s", l)
			}
		case l == check:
			checkAt = i
		case sumAt < 0 && (strings.Contains(l, "sha256sum") || strings.Contains(l, "shasum")):
			sumAt = i
		}
	}
	if exportAt < pinAt || exportAt < 0 || exportAt > loopAt || strings.Count(strings.Join(lines, "\n"), "GOFIPS140") != 1 {
		add(`does not export GOFIPS140="$fips", once, between the pin and the build`)
	}
	switch {
	case checkAt < 0:
		add("does not run the plain command %s", check)
	case loopAt < 0 || buildAt < loopAt || checkAt < buildAt || sumAt < checkAt:
		add("does not check each binary between its build and its checksum")
	case slices.ContainsFunc(lines[buildAt+1:checkAt], releaseCheckSkip.MatchString):
		add("can skip the check of a binary")
	}
	return problems
}

// fipsMutation is a change to a file that its check must report.
type fipsMutation struct{ name, from, to string }

func runFIPSMutations(t *testing.T, body string, check func(string) []string, cases []fipsMutation) {
	t.Helper()
	if p := check(body); len(p) != 0 {
		t.Fatalf("the unchanged file has problems: %q", p)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(body, tc.from) {
				t.Fatalf("the file no longer contains %q; update this test", tc.from)
			}
			p := check(strings.Replace(body, tc.from, tc.to, 1))
			if len(p) == 0 {
				t.Error("the change is not reported")
			}
			t.Logf("reported: %q", p)
		})
	}
}

func TestFIPSReleaseChecksEveryBinaryBeforeUpload(t *testing.T) {
	workflow := string(readRelease(t))
	script := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(releaseBuildScript)))
	const (
		linuxCall  = " \\\n            sh " + releaseBuildScript + ` dist linux "$ARCH" "$VARIANT")` + "\n"
		darwinCall = " \\\n            sh " + releaseBuildScript + ` dist darwin "$ARCH" standard)` + "\n"
		run        = `          docker cp . "$CID":/src` + "\n" + `          docker start -a "$CID"`
		darwinStep = "      - name: Build binaries\n        env:\n          VERSION: " + releaseVersion + "\n          ARCH: ${{ matrix.arch }}\n        run: |"
		uses       = "      - name: Early upload\n        uses: softprops/action-gh-release@0\n\n"
		fipsArm    = "arch: arm64\n            variant: fips"
	)
	t.Run("workflow", func(t *testing.T) {
		check := func(body string) []string { return fipsReleaseProblems(body, script) }
		runFIPSMutations(t, workflow, check, []fipsMutation{
			{"linux call removed", linuxCall, ")\n"},
			{"darwin call removed", darwinCall, ")\n"},
			{"linux build cannot fail", linuxCall + run, linuxCall + run + " || true"},
			{"darwin build cannot fail", darwinCall + run, darwinCall + run + " || true"},
			{"linux call cannot fail", `"$VARIANT")`, `"$VARIANT" || true)`},
			{"darwin container not run", darwinCall + run, darwinCall},
			{"fips leg built as standard", "VARIANT: ${{ matrix.variant }}", "VARIANT: standard"},
			{"fips job passes standard", `dist linux "$ARCH" "$VARIANT"`, `dist linux "$ARCH" standard`},
			{"fips job passes no variant", `dist linux "$ARCH" "$VARIANT"`, `dist linux "$ARCH"`},
			{"darwin passes another variant", `dist darwin "$ARCH" standard`, `dist darwin "$ARCH" "$VARIANT"`},
			{"fips leg missing", fipsArm, "arch: arm64\n            variant: standard"},
			{"standard leg missing", "arch: amd64\n            variant: standard", "arch: amd64\n            variant: fips"},
			{"conditional build", darwinStep, strings.Replace(darwinStep, "        env:", "        if: github.server_url == 'https://github.com'\n        env:", 1)},
			{"build step continues on error", darwinStep, strings.Replace(darwinStep, "        env:", "        continue-on-error: true\n        env:", 1)},
			{"job continues on error", "  build-darwin-binaries:\n", "  build-darwin-binaries:\n    continue-on-error: true\n"},
			{"upload before the build", darwinStep, uses + darwinStep},
			{"third job uploads binaries", "            go-quicbaas-sdk-" + releaseVersion + ".tgz\n", "            quicbaas-sdk\n"},
		})
	})
	t.Run("script", func(t *testing.T) {
		const (
			check = "  sh " + fipsCheckScript + ` "$variant" "$out/$name"` + "\n"
			sums  = `  chmod 0755 "$out/$name"
  if command -v sha256sum > /dev/null 2>&1; then
    (cd "$out" && sha256sum "$name" > "$name.sha256")
  else
    (cd "$out" && shasum -a 256 "$name" > "$name.sha256")
  fi
`
			pin = "fips=$(" + fipsPinCommand + ")"
		)
		problems := func(body string) []string { return fipsReleaseProblems(workflow, body) }
		runFIPSMutations(t, script, problems, []fipsMutation{
			{"check removed", check, "  true\n"},
			{"check cannot fail", check, strings.TrimSuffix(check, "\n") + " || true\n"},
			{"fips checked as standard", check, strings.Replace(check, `"$variant"`, "standard", 1)},
			{"CLI not checked", check, `  [ "$cmd" = quicbaas ] || ` + strings.TrimSpace(check) + "\n"},
			{"standard not checked", check, "  if [ \"$variant\" = fips ]; then\n" + check + "  fi\n"},
			{"another file checked", check, strings.Replace(check, "$name", "quicbaasd", 1)},
			{"check behind the checksum", check + sums, sums + check},
			{"literal module", pin, "fips=v1.0.0"},
			{"pin read cannot fail", pin + ` || die "cannot read the FIPS module pin"`, pin + " || true"},
			{"module overwritten", "\nversion=${VERSION:-}\n", "\nfips=off\nversion=${VERSION:-}\n"},
			{"inherited module", ` GOFIPS140="$fips"`, ""},
			{"export of another value", `GOFIPS140="$fips"`, "GOFIPS140=off"},
			{"module unset for the build", "  go build -trimpath", "  env -u GOFIPS140 go build -trimpath"},
			{"no set -eu", "\nset -eu\n", "\nset -u\n"},
			{"set -e turned off", "\nset -eu\n", "\nset -eu\nset +e\n"},
		})
	})
}

// fipsNightlyProblems reports what nightly's job fips lacks to run both
// modules over both shards under fips140=only.
func fipsNightlyProblems(raw string) []string {
	var wf fipsWorkflow
	if err := yaml.Unmarshal([]byte(raw), &wf); err != nil {
		return []string{fmt.Sprintf("nightly.yml: %v", err)}
	}
	job, ok := wf.Jobs["fips"]
	if !ok {
		return []string{"nightly.yml has no job fips"}
	}
	var problems []string
	matrix := job.Strategy.Matrix
	if !slices.Equal(matrix.Module, []string{"pinned", "latest"}) {
		problems = append(problems, fmt.Sprintf("modules are %q, want pinned and latest", matrix.Module))
	}
	if !slices.Equal(matrix.Shard, []string{"0", "1"}) || len(matrix.Exclude) != 0 {
		problems = append(problems, fmt.Sprintf("shards are %q with %d exclusions, want 0 and 1 with none", matrix.Shard, len(matrix.Exclude)))
	}
	if job.Env["GODEBUG"] != "fips140=only" {
		problems = append(problems, fmt.Sprintf("GODEBUG is %q, want fips140=only", job.Env["GODEBUG"]))
	}
	if v, ok := job.Env["GOFIPS140"]; ok {
		problems = append(problems, fmt.Sprintf("the job sets GOFIPS140 to %q for every leg", v))
	}
	if job.Strategy.FailFast == nil || *job.Strategy.FailFast {
		problems = append(problems, "fail-fast is not false")
	}
	selectAt, buildAt, testAt := -1, -1, -1
	for i, st := range job.Steps {
		lines := trimmedLines(st.Run)
		switch {
		case containsRun(lines, []string{
			`if [ "$FIPS_LEG" = latest ]; then`, "module=latest", "else", `module="$(` + fipsPinCommand + `)"`, "fi",
			`echo "GOFIPS140=${module}" >> "$GITHUB_ENV"`,
		}):
			selectAt = i
		case slices.Contains(lines, "go build ./..."):
			buildAt = i
		case strings.Contains(st.Run, "make test-fips-shard ") && strings.Contains(st.Run, `FIPS_TEST_MODULE="$GOFIPS140"`):
			testAt = i
		}
	}
	if selectAt < 0 || buildAt < selectAt || testAt < selectAt {
		problems = append(problems, fmt.Sprintf("steps select, build and test the module at %d, %d, %d, want them in that order", selectAt, buildAt, testAt))
	}
	return problems
}

func TestFIPSNightlyRunsBothModules(t *testing.T) {
	body := readFile(t, filepath.Join(repoRoot, ".github", "workflows", "nightly.yml"))
	runFIPSMutations(t, body, fipsNightlyProblems, []fipsMutation{
		{"pinned leg removed", "module: [pinned, latest]", "module: [latest]"},
		{"latest leg removed", "module: [pinned, latest]", "module: [pinned]"},
		{"shard removed", "shard: [0, 1]\n        module", "shard: [0]\n        module"},
		{"weaker mode", "GODEBUG: fips140=only", "GODEBUG: fips140=on"},
		{"fail fast", "fail-fast: false\n      matrix:\n        shard: [0, 1]\n        module", "fail-fast: true\n      matrix:\n        shard: [0, 1]\n        module"},
		{"pin not read", `module="$(` + fipsPinCommand + `)"`, "module=latest"},
		{"tests ignore the leg", ` FIPS_TEST_MODULE="$GOFIPS140"`, ""},
	})
}

// fipsClaimProblems reports a file that lacks the claim sentence, names
// another module version, or claims more about FIPS than the sentence does.
func fipsClaimProblems(body, pin string) []string {
	var problems []string
	if !strings.Contains(body, fipsClaim) {
		problems = append(problems, "the claim sentence is missing: "+fipsClaim)
	}
	for i, line := range strings.Split(body, "\n") {
		for _, m := range fipsClaimVersion.FindAllStringSubmatch(line, -1) {
			if m[1] != pin {
				problems = append(problems, fmt.Sprintf("line %d names module %s, want %s", i+1, m[1], pin))
			}
		}
		if strings.Contains(strings.ToLower(line), "fips") && fipsBadClaim.MatchString(line) {
			problems = append(problems, fmt.Sprintf("line %d claims too much: %s", i+1, strings.TrimSpace(line)))
		}
	}
	return problems
}

func TestFIPSClaimIsTheCertificates(t *testing.T) {
	pin := fipsModulePin(t)
	for _, f := range []string{releaseWorkflowPath, "Dockerfile.fips"} {
		for _, p := range fipsClaimProblems(readFile(t, filepath.Join(repoRoot, filepath.FromSlash(f))), pin) {
			t.Errorf("%s: %s", f, p)
		}
	}
	for _, tc := range []struct {
		name, body string
		reported   bool
	}{
		{"claim", fipsClaim, false},
		{"mode name", fipsClaim + "\nDaemon, FIPS 140-3 mode", false},
		{"no claim", "FIPS 140-3 mode", true},
		{"other version", fipsClaim + "\nGo Cryptographic Module v1.0.0", true},
		{"compliant", fipsClaim + "\nFIPS 140-3 compliant daemon", true},
		{"compliance", fipsClaim + "\nwith FIPS 140-3 Compliance", true},
		{"validated", fipsClaim + "\nFIPS-validated cryptography", true},
		{"certified", fipsClaim + "\nFIPS certified", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := fipsClaimProblems(tc.body, "v1.26.0"); (len(got) > 0) != tc.reported {
				t.Errorf("fipsClaimProblems(%q) = %v, want reported=%v", tc.body, got, tc.reported)
			}
		})
	}
}

// fipsProductClaim is a claim about the product that no text makes: FIPS next
// to a word of conformity. fipsTextModule is a module a text names in a command.
var (
	fipsProductClaim = regexp.MustCompile(`(?i)FIPS(?:[ -]?140(?:-[23])?)?[ -](?:complian(?:t|ce)|certified|validated)`)
	fipsTextModule   = regexp.MustCompile(`GOFIPS140=([A-Za-z0-9][A-Za-z0-9.-]*)`)
)

// fipsTextProblems reports every line of a document, help text or comment that
// claims more than the claim sentence or names a module other than the pin.
func fipsTextProblems(body, pin string) []string {
	var problems []string
	for i, line := range strings.Split(body, "\n") {
		if fipsProductClaim.MatchString(line) {
			problems = append(problems, fmt.Sprintf("line %d claims too much: %s", i+1, strings.TrimSpace(line)))
		}
		for _, re := range []*regexp.Regexp{fipsClaimVersion, fipsTextModule} {
			for _, m := range re.FindAllStringSubmatch(line, -1) {
				if m[1] != pin {
					problems = append(problems, fmt.Sprintf("line %d names module %s, want %s", i+1, m[1], pin))
				}
			}
		}
	}
	return problems
}

// TestFIPSTextsClaimOnlyTheModule holds the README, the guides, the help texts
// and the package comments to the claim sentence. docs/plans is left out: a
// plan records what was true when it was written.
func TestFIPSTextsClaimOnlyTheModule(t *testing.T) {
	pin := fipsModulePin(t)
	for _, f := range []string{"README.md", "docs/security-hardening/engineering.md", "pkg/fips/doc.go"} {
		// A comment or a guide may wrap the sentence over lines.
		text := strings.Join(strings.Fields(strings.ReplaceAll(readFile(t, filepath.Join(repoRoot, filepath.FromSlash(f))), "\n//", "\n")), " ")
		if !strings.Contains(text, fipsClaim) {
			t.Errorf("%s: the claim sentence is missing: %s", f, fipsClaim)
		}
	}
	files := []string{filepath.Join(repoRoot, "README.md")}
	for _, dir := range []string{"docs", "cmd", "pkg"} {
		found := 0
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path == filepath.Join(repoRoot, "docs", "plans") {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if strings.HasSuffix(name, ".md") || (strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")) {
				files = append(files, path)
				found++
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if found == 0 {
			t.Errorf("no text found under %s", dir)
		}
	}
	for _, f := range files {
		for _, p := range fipsTextProblems(readFile(t, f), pin) {
			t.Errorf("%s: %s", f, p)
		}
	}
}

func TestFIPSTextProblems_Mutations(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		reported   bool
	}{
		{"claim", fipsClaim, false},
		{"mode", "make build-fips # FIPS 140-3 mode", false},
		{"pinned command", "GOFIPS140=v1.26.0 go build ./cmd/quicbaasd", false},
		{"approved algorithm", "only FIPS-approved algorithms", false},
		{"reference", "GOFIPS140=$(FIPS_MODULE)", false},
		{"compliant", "FIPS 140-3 compliant build", true},
		{"compliance heading", "## FIPS 140-3 Compliance", true},
		{"anchor", "(engineering.md#fips-140-3-compliance)", true},
		{"hyphen", "a FIPS-validated library", true},
		{"certified", "FIPS certified", true},
		{"latest", "GOFIPS140=latest go build", true},
		{"old module", "GOFIPS140=v1.0.0 go build", true},
		{"other version in prose", "Go Cryptographic Module v1.0.0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := fipsTextProblems(tc.body, "v1.26.0"); (len(got) > 0) != tc.reported {
				t.Errorf("fipsTextProblems(%q) = %v, want reported=%v", tc.body, got, tc.reported)
			}
		})
	}
}

// writeFIPSFile writes a test-owned file with its directory.
func writeFIPSFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// TestFIPSCheckScript runs the script against a stub go that prints one
// `go version -m` output, so each record is judged without a build.
func TestFIPSCheckScript(t *testing.T) {
	const (
		head     = "bin: go1.27.5\n\tpath\tgithub.com/jeremyhahn/go-quicbaas/cmd/quicbaas\n\tbuild\t-compiler=gc\n"
		on       = "\tbuild\tDefaultGODEBUG=fips140=on\n"
		recorded = "\tbuild\tGOFIPS140=v1.26.0-cd900eea\n"
	)
	module := func(v string) string { return head + on + "\tbuild\tGOFIPS140=" + v + "\n" }
	cases := []struct {
		name, mode, info string
		ok               bool
	}{
		{"pinned", "fips", module("v1.26.0-cd900eea"), true},
		{"pinned among GODEBUG settings", "fips", head + "\tbuild\tDefaultGODEBUG=a=1,fips140=on,b=2\n" + recorded, true},
		{"latest", "fips", module("latest"), false},
		{"v1.0.0", "fips", module("v1.0.0-c2097c7c"), false},
		{"bare version", "fips", module("v1.26.0"), false},
		{"other hash", "fips", module("v1.26.0-00000000"), false},
		{"longer version", "fips", module("v1.26.01-cd900eea"), false},
		{"dot is not a wildcard", "fips", module("v1x26.0-cd900eea"), false},
		{"record as a prefix", "fips", module("v1.26.0-cd900eea1"), false},
		{"no record", "fips", head + on, false},
		{"record outside a build line", "fips", head + on + "\tdep\tGOFIPS140=v1.26.0-cd900eea\n", false},
		{"no DefaultGODEBUG", "fips", head + recorded, false},
		{"fips140=only is not on", "fips", head + "\tbuild\tDefaultGODEBUG=fips140=only\n" + recorded, false},
		{"fips no build information", "fips", "bin: go1.27.5\n", false},
		{"standard", "standard", head, true},
		{"standard with the pin", "standard", module("v1.26.0-cd900eea"), false},
		{"standard with latest", "standard", module("latest"), false},
		{"standard no build information", "standard", "", false},
	}
	script, err := filepath.Abs(filepath.Join(repoRoot, filepath.FromSlash(fipsCheckScript)))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	info, bin, plain := filepath.Join(dir, "info"), filepath.Join(dir, "bin"), filepath.Join(dir, "plain")
	writeFIPSFile(t, filepath.Join(dir, "stub", "go"), "#!/bin/sh\n[ \"$1 $2\" = 'version -m' ] || exit 9\ncat \"$STUB_INFO\"\nexit \"$STUB_RC\"\n", 0o700)
	writeFIPSFile(t, bin, "", 0o600)
	writeFIPSFile(t, plain, "", 0o600)
	t.Setenv("PATH", filepath.Join(dir, "stub")+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("STUB_INFO", info)
	t.Setenv("STUB_RC", "0")
	run := func(args ...string) (string, error) {
		out, err := exec.Command("sh", append([]string{script}, args...)...).CombinedOutput()
		return string(out), err
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeFIPSFile(t, info, tc.info, 0o600)
			out, err := run(tc.mode, bin)
			if (err == nil) != tc.ok {
				t.Errorf("%s: err = %v, want pass=%v\n%s", tc.mode, err, tc.ok, out)
			}
			if !strings.Contains(out, bin) {
				t.Errorf("the output does not name %s:\n%s", bin, out)
			}
		})
	}

	for _, mode := range []string{"fips", "standard"} {
		good := head
		if mode == "fips" {
			good = module("v1.26.0-cd900eea")
		}
		t.Run(mode+" refuses its arguments", func(t *testing.T) {
			writeFIPSFile(t, info, good, 0o600)
			missing := filepath.Join(dir, "missing")
			if out, err := run(mode, bin, plain); err != nil {
				t.Fatalf("two good binaries: %v\n%s", err, out)
			}
			if out, err := run(mode); err == nil {
				t.Errorf("no binary passes:\n%s", out)
			}
			if out, err := run(mode, bin, missing); err == nil || !strings.Contains(out, missing) {
				t.Errorf("a missing second file: err = %v:\n%s", err, out)
			}
			t.Setenv("STUB_RC", "1")
			if out, err := run(mode, bin); err == nil || !strings.Contains(out, bin) {
				t.Errorf("a failing go version -m: err = %v:\n%s", err, out)
			}
		})
	}
	for _, args := range [][]string{nil, {"other", bin}, {"--pin", bin}} {
		if out, err := run(args...); err == nil {
			t.Errorf("arguments %q pass:\n%s", args, out)
		}
	}
}

// TestFIPSCheckScriptPrintsThePin runs copies of the script beside toolchain.mk
// files, which it finds from its own path and not the working directory.
func TestFIPSCheckScriptPrintsThePin(t *testing.T) {
	script := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(fipsCheckScript)))
	for _, tc := range []struct{ name, mk, want string }{
		{"repository", fipsToolchain(t), fipsModulePin(t)},
		{"no newline at the end", "FIPS_MODULE := v9.8.7", "v9.8.7"},
		{"only the record", "FIPS_MODULE_RECORD := v1.26.0-cd900eea\n", ""},
		{"commented out", "# FIPS_MODULE := v1.26.0\n", ""},
		{"empty", "FIPS_MODULE :=\n", ""},
		{"twice", "FIPS_MODULE := v1.26.0\nFIPS_MODULE := v1.0.0\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFIPSFile(t, filepath.Join(dir, "scripts", "check.sh"), script, 0o600)
			writeFIPSFile(t, filepath.Join(dir, "pkg", "version", "toolchain.mk"), tc.mk, 0o600)
			cmd := exec.Command("sh", filepath.Join(dir, "scripts", "check.sh"), "--pin")
			cmd.Dir = t.TempDir()
			out, err := cmd.Output()
			if got := strings.TrimSpace(string(out)); got != tc.want || (err == nil) != (tc.want != "") {
				t.Errorf("--pin printed %q, err = %v, want %q", got, err, tc.want)
			}
		})
	}
}
