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
)

// fipsGateTarget is the scoped FIPS gate (#772): a Makefile target that runs
// the root module under fips140=only minus FIPS_EXCLUDE. It is not a leg of
// ci.yml's required unit-pass matrix yet: SPEC security-hardening makes it a
// required check in a CI change of its own, not in this row's PR.
const fipsGateTarget = "test-fips-gate"

// fipsExcludeLine is the only accepted shape of a FIPS_EXCLUDE entry: one
// package directory and a comment that cites the issue fixing it.
var fipsExcludeLine = regexp.MustCompile(`^FIPS_EXCLUDE \+= (\./[A-Za-z0-9/_.-]+) +# .*#\d+`)

// fipsExcludeAssign is any assignment to FIPS_EXCLUDE that GNU Make accepts:
// `FIPS_EXCLUDE+=`, `FIPS_EXCLUDE ?=`, `override FIPS_EXCLUDE :=` and the rest,
// not only the canonical `FIPS_EXCLUDE +=`.
var fipsExcludeAssign = regexp.MustCompile(`^\s*(?:(?:override|export)\s+)*FIPS_EXCLUDE\s*(?:\+|:{1,3}|\?|!)?=`)

// fipsExcludeInit is the list's one empty initializer.
const fipsExcludeInit = "FIPS_EXCLUDE :="

// fipsExcludeEntries returns the package paths of the Makefile's
// FIPS_EXCLUDE += lines, in order, and every other assignment to
// FIPS_EXCLUDE but the empty initializer, which is not well formed.
func fipsExcludeEntries(makefile string) (paths, malformed []string) {
	for _, line := range strings.Split(makefile, "\n") {
		if !fipsExcludeAssign.MatchString(line) || strings.TrimSpace(line) == fipsExcludeInit {
			continue
		}
		m := fipsExcludeLine.FindStringSubmatch(line)
		if m == nil {
			malformed = append(malformed, line)
			continue
		}
		paths = append(paths, m[1])
	}
	return paths, malformed
}

// fipsExcludeEvaluated returns FIPS_EXCLUDE as GNU Make evaluates it after
// reading makefile in dir, whatever spelling put entries in it. The
// environment's make variables are dropped so a parent make cannot pass its
// own FIPS_EXCLUDE down.
func fipsExcludeEvaluated(t *testing.T, dir, makefile string) string {
	t.Helper()
	const target = "buildgates-fips-exclude-value"
	cmd := exec.Command("make", "-s", "--no-print-directory", "-C", dir, "-f", makefile,
		"--eval", target+": ; @echo '[$(strip $(FIPS_EXCLUDE))]'", target) // #nosec G204 -- fixed make binary, test-owned arguments
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "GNUMAKEFLAGS", "FIPS_EXCLUDE":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("make cannot evaluate FIPS_EXCLUDE in %s: %v", makefile, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "[") || !strings.HasSuffix(last, "]") {
		t.Fatalf("make printed no FIPS_EXCLUDE value for %s:\n%s", makefile, out)
	}
	return strings.TrimSuffix(strings.TrimPrefix(last, "["), "]")
}

// TestFIPSGateExcludesOnlyWithAnIssue pins the rules of the scoped FIPS
// gate's exclusion list: Make evaluates it empty, as docs/plans/1660.md
// requires, and every assignment to it, in any spelling, names one existing
// package directory, once, and cites the issue that removes it from the list.
func TestFIPSGateExcludesOnlyWithAnIssue(t *testing.T) {
	if got := fipsExcludeEvaluated(t, repoRoot, "Makefile"); got != "" {
		t.Errorf("Make evaluates FIPS_EXCLUDE to %q, want it empty: the gate runs every package "+
			"(docs/plans/1660.md); fix the package instead of excluding it", got)
	}
	makefile := readFile(t, filepath.Join(repoRoot, "Makefile"))
	if !strings.Contains(makefile, "\n"+fipsGateTarget+":") {
		t.Fatal("Makefile has no test-fips-gate target")
	}
	if !strings.Contains(makefile, "\nFIPS_EXCLUDE :=\n") {
		t.Fatal("Makefile does not start FIPS_EXCLUDE empty with `FIPS_EXCLUDE :=`")
	}

	paths, malformed := fipsExcludeEntries(makefile)
	for _, line := range malformed {
		t.Errorf("FIPS_EXCLUDE entry is not `FIPS_EXCLUDE += ./<dir>  # <reason> (#<issue>)`: %q", line)
	}
	seen := map[string]bool{}
	for _, path := range paths {
		if seen[path] {
			t.Errorf("FIPS_EXCLUDE lists %s twice", path)
		}
		seen[path] = true
		info, err := os.Stat(filepath.Join(repoRoot, path))
		if err != nil {
			t.Errorf("FIPS_EXCLUDE entry %s is stale and excludes nothing: %v", path, err)
			continue
		}
		if !info.IsDir() {
			t.Errorf("FIPS_EXCLUDE entry %s is not a package directory", path)
		}
	}
}

// TestFIPSGateExclusionCheckSeesEverySpelling proves the exclusion checks
// above are not fooled by a spelling the line parser once skipped:
// `FIPS_EXCLUDE+=./pkg/security`, with the empty initializer still in place,
// drops the package from the real run. Make's evaluated list shows it, and
// the line check reports the assignment as malformed.
func TestFIPSGateExclusionCheckSeesEverySpelling(t *testing.T) {
	cases := []struct{ name, line, want string }{
		{"no spaces", "FIPS_EXCLUDE+=./pkg/security", "./pkg/security"},
		{"posix simple", "FIPS_EXCLUDE ::= ./pkg/iam", "./pkg/iam"},
		{"override", "override FIPS_EXCLUDE += ./pkg/xkms", "./pkg/xkms"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mf := fipsExcludeInit + "\n" + tc.line + "\n"
			if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(mf), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := fipsExcludeEvaluated(t, dir, "Makefile"); got != tc.want {
				t.Errorf("Make evaluates FIPS_EXCLUDE to %q, want %q", got, tc.want)
			}
			paths, malformed := fipsExcludeEntries(mf)
			if len(paths) != 0 || !slices.Equal(malformed, []string{tc.line}) {
				t.Errorf("fipsExcludeEntries(%q) = %q, malformed %q; want the line reported malformed", tc.line, paths, malformed)
			}
		})
	}
}

// TestFIPSGateRunsUnderFIPSOnly checks that the gate's recipe runs the tests
// under GODEBUG=fips140=only, uncached, and passes the exclusions to go list.
func TestFIPSGateRunsUnderFIPSOnly(t *testing.T) {
	makefile := filepath.Join(repoRoot, "Makefile")
	// The Makefile's own default, whatever the caller sets: nightly's shard runs
	// this test under a make whose MAKEFLAGS carries FIPS_TEST_MODULE down.
	t.Setenv("MAKEFLAGS", "")
	t.Setenv("FIPS_TEST_MODULE", "")
	if err := os.Unsetenv("FIPS_TEST_MODULE"); err != nil {
		t.Fatal(err)
	}
	out := makeDryRun(t, makefile, fipsGateTarget, "SHARDS=1")
	want := []string{
		"GOFIPS140=" + fipsModulePin(t) + " GODEBUG=fips140=only",
		"-count=1",
	}
	if paths, _ := fipsExcludeEntries(readFile(t, makefile)); len(paths) > 0 {
		want = append(want, "go list "+paths[0])
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("make -n test-fips-gate does not contain %q:\n%s", w, out)
		}
	}

	t.Setenv("FIPS_TEST_MODULE", "latest")
	out = makeDryRun(t, makefile, fipsGateTarget, "SHARDS=1")
	if w := "GOFIPS140=latest GODEBUG=fips140=only"; !strings.Contains(out, w) {
		t.Errorf("FIPS_TEST_MODULE=latest make -n test-fips-gate does not contain %q:\n%s", w, out)
	}
}

// TestFIPSGateRefusesABadExclusion runs the gate's recipe for real over a
// one-package scope. An exclusion that names no package, and one that leaves
// nothing to test, both fail before any test runs. The second also proves that
// FIPS_EXCLUDE is wired into the package filter: were it not, the gate would
// run the package and succeed. A dry run cannot show either with the list
// empty.
func TestFIPSGateRefusesABadExclusion(t *testing.T) {
	// The nightly FIPS shard runs these tests under a make given SHARD=1 SHARDS=2.
	t.Setenv("MAKEFLAGS", " -- SHARD=1 SHARDS=2")
	t.Setenv("SHARD", "1")
	t.Setenv("SHARDS", "2")
	const scope = "./pkg/policy/documents"
	cases := []struct{ name, exclude, want string }{
		{"names no package", "./pkg/no-such-package", "a FIPS_EXCLUDE entry names no package"},
		{"leaves nothing to test", scope, "FIPS_EXCLUDE leaves no package to test"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("make", "-s", "--no-print-directory", "-C", repoRoot, fipsGateTarget,
				"SHARD=0", "SHARDS=1", "FIPS_PKGS="+scope, "FIPS_EXCLUDE="+tc.exclude) // #nosec G204 -- fixed make binary, test-owned arguments
			cmd.Env = strippedMakeEnv()
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("make %s FIPS_EXCLUDE=%s succeeded, want a refusal:\n%s", fipsGateTarget, tc.exclude, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("make %s FIPS_EXCLUDE=%s failed without %q:\n%s", fipsGateTarget, tc.exclude, tc.want, out)
			}
		})
	}
}

// TestFIPSGateSelectsEveryPackage runs the gate's recipe for real over the
// whole module with the test command replaced by echo, and checks that it
// would test exactly the packages go list finds: no implicit filter (the
// /proto$ one go_packages applies) drops a package, api/proto with its
// handwritten tests included.
func TestFIPSGateSelectsEveryPackage(t *testing.T) {
	// The nightly FIPS shard runs these tests under a make given SHARD=1 SHARDS=2.
	t.Setenv("MAKEFLAGS", " -- SHARD=1 SHARDS=2")
	t.Setenv("SHARD", "1")
	t.Setenv("SHARDS", "2")
	list := exec.Command("go", "list", "./...") // #nosec G204 -- fixed go binary and arguments
	list.Dir = repoRoot
	all, err := list.Output()
	if err != nil {
		t.Fatalf("go list ./...: %v", err)
	}
	want := strings.Fields(string(all))

	cmd := exec.Command("make", "-s", "--no-print-directory", "-C", repoRoot, fipsGateTarget,
		"SHARD=0", "SHARDS=1", "FIPS_PKGS=./...", "GOTEST=echo") // #nosec G204 -- fixed make binary, test-owned arguments
	cmd.Env = strippedMakeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make %s GOTEST=echo: %v\n%s", fipsGateTarget, err, out)
	}
	var got []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "-count=1 ") {
			got = strings.Fields(line)[2:]
		}
	}
	if got == nil {
		t.Fatalf("make %s GOTEST=echo printed no package list:\n%s", fipsGateTarget, out)
	}
	if !slices.Contains(got, modulePath+"/api/proto") {
		t.Errorf("the gate does not select %s/api/proto", modulePath)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the gate selects %d packages, go list ./... finds %d: they differ", len(got), len(want))
	}
}

// fipsGateJob is ci.yml's job that runs the scoped FIPS gate on push.
const fipsGateJob = "fips-gate"

// TestFIPSGateRunsOnPush holds SPEC security-hardening's gate line to ci.yml:
// a job runs make test-fips-gate, in both shards, on a push to main, and
// stays out of CI Gate until a CI change of its own makes it required
// (nonGatingJobs, which TestNonGatingJobsCannotHideAJob keeps honest).
func TestFIPSGateRunsOnPush(t *testing.T) {
	wf := readFile(t, ciWorkflowPath)
	if !regexp.MustCompile(`(?m)^on:\n  push:\n(?:    #.*\n)*    branches: \[main\]`).MatchString(wf) {
		t.Fatalf("%s does not run on a push to main", ciWorkflowPath)
	}
	_, bodies := ciJobs(t, wf)
	job, ok := bodies[fipsGateJob]
	if !ok {
		// ci.yml is a protected path: the job lands with a CI change of its
		// own (#2846, docs/plans/1660.md slice 2). Until then no push runs
		// the gate, and this test says so instead of passing.
		t.Skipf("%s has no %q job yet: no push runs make %s (protected path, #2846)", ciWorkflowPath, fipsGateJob, fipsGateTarget)
	}
	for _, w := range []string{
		"github.event_name == 'push'",
		"shard: [0, 1]",
		"run: make " + fipsGateTarget + " SHARD=${{ matrix.shard }} SHARDS=2",
	} {
		if !strings.Contains(job, w) {
			t.Errorf("ci.yml job %s does not contain %q", fipsGateJob, w)
		}
	}
	if !nonGatingJobs[fipsGateJob] { // the CI change that adds the job adds the entry
		t.Errorf("ci.yml job %s is not in nonGatingJobs: it is not a required check until a CI change of its own", fipsGateJob)
	}
}

// fipsDocCitation is one test the Scoped FIPS Gate section of the
// security-hardening guide cites for a refusal: `TestName` (`path_test.go`).
// docHeading is the start of the next heading of level 1 to 3: where a
// `###` section of the guide ends.
var docHeading = regexp.MustCompile(`\n#{1,3} `)

var fipsDocCitation = regexp.MustCompile("`(Test\\w+)` \\(`([\\w./-]+_test\\.go)`\\)")

// TestFIPSGateDocCitesTestsThatExist holds the guide's Scoped FIPS Gate section
// to the code: every refusal it names cites the test that pins it, and each
// cited test is defined in the file the guide names.
// fipsDocRefusals are the refusals the Scoped FIPS Gate section keeps as
// behaviour: each is a bullet starting with lead, and that bullet itself must
// cite every test in want. A citation in another bullet does not count, so one
// refusal's tests cannot stand in for another's.
var fipsDocRefusals = []struct {
	lead string
	want []string
}{
	{"Webhook HMAC secrets shorter than", []string{
		"TestEnsureWebhook_RefusesASecretShorterThan112Bits",
		"TestVerifyWebhook_RefusesASecretShorterThan112Bits",
	}},
	{"In FIPS mode, RSA-PSS signing refuses", []string{
		"TestXKMSBackend_SignPSS_RefusesBadDigestAndSaltLength",
	}},
}

// fipsDocSection returns the guide's Scoped FIPS Gate section.
func fipsDocSection(t *testing.T) string {
	t.Helper()
	doc := readFile(t, filepath.Join(repoRoot, "docs", "security-hardening", "engineering.md"))
	start := strings.Index(doc, "### Scoped FIPS Gate")
	if start < 0 {
		t.Fatal("docs/security-hardening/engineering.md has no Scoped FIPS Gate section")
	}
	section := doc[start:]
	if loc := docHeading.FindStringIndex(section[1:]); loc != nil {
		section = section[:loc[0]+1]
	}
	return section
}

// fipsRefusalCitationProblems reports, per refusal in fipsDocRefusals, a
// missing bullet or a wanted test the bullet does not cite.
func fipsRefusalCitationProblems(section string) []string {
	var problems []string
	for _, r := range fipsDocRefusals {
		start := strings.Index(section, "\n- "+r.lead)
		if start < 0 {
			problems = append(problems, fmt.Sprintf("no bullet for the refusal %q", r.lead))
			continue
		}
		bullet := section[start+1:]
		if end := regexp.MustCompile(`\n(?:- |\n)`).FindStringIndex(bullet); end != nil {
			bullet = bullet[:end[0]]
		}
		cited := map[string]bool{}
		for _, c := range fipsDocCitation.FindAllStringSubmatch(bullet, -1) {
			cited[c[1]] = true
		}
		for _, w := range r.want {
			if !cited[w] {
				problems = append(problems, fmt.Sprintf("the refusal %q does not cite %s", r.lead, w))
			}
		}
	}
	return problems
}

// TestFIPSGateDocCitesTestsThatExist holds the guide's Scoped FIPS Gate section
// to the code: each refusal it names cites, in its own bullet, the tests that
// pin it, and each cited test is defined in the file the guide names.
func TestFIPSGateDocCitesTestsThatExist(t *testing.T) {
	section := fipsDocSection(t)
	for _, p := range fipsRefusalCitationProblems(section) {
		t.Error("docs/security-hardening/engineering.md Scoped FIPS Gate: " + p)
	}
	for _, c := range fipsDocCitation.FindAllStringSubmatch(section, -1) {
		name, file := c[1], c[2]
		src, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(file))) // #nosec G304 -- path from the repo's own docs, under repoRoot
		if err != nil {
			t.Errorf("the guide cites %s in %s, which cannot be read: %v", name, file, err)
			continue
		}
		if !strings.Contains(string(src), "func "+name+"(t *testing.T)") {
			t.Errorf("the guide cites %s in %s, which does not define it", name, file)
		}
	}
}

// TestFIPSGateDocChecksEachRefusalAlone proves a refusal's citations are
// checked on their own: with the RSA-PSS citation deleted, the webhook
// bullet's three citations still clear any count, yet the RSA-PSS refusal is
// reported; with a webhook citation moved into the RSA-PSS bullet, the
// webhook refusal is.
func TestFIPSGateDocChecksEachRefusalAlone(t *testing.T) {
	section := fipsDocSection(t)
	if p := fipsRefusalCitationProblems(section); len(p) != 0 {
		t.Fatalf("the guide itself has problems: %q", p)
	}
	pss := "(`TestXKMSBackend_SignPSS_RefusesBadDigestAndSaltLength` (`pkg/kms/xkms_backend_pss_test.go`))"
	verify := "(`TestVerifyWebhook_RefusesASecretShorterThan112Bits` (`pkg/sdlc/forge_gitea_test.go`),"
	for _, tc := range []struct{ name, from, to, want string }{
		{"RSA-PSS citation deleted", pss, "", "RSA-PSS signing refuses\" does not cite TestXKMSBackend_SignPSS"},
		{"webhook citation moved", verify, "(", "Webhook HMAC secrets shorter than\" does not cite TestVerifyWebhook"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(section, tc.from) {
				t.Fatalf("the guide no longer contains %q; update this test", tc.from)
			}
			mutated := strings.Replace(section, tc.from, tc.to, 1)
			if tc.to == "(" {
				mutated = strings.Replace(mutated, pss, pss+" "+strings.TrimSuffix(tc.from, ","), 1)
			}
			problems := strings.Join(fipsRefusalCitationProblems(mutated), "\n")
			if !strings.Contains(problems, tc.want) {
				t.Errorf("with the %s, problems = %q, want one containing %q", tc.name, problems, tc.want)
			}
		})
	}
}

// TestFIPSConformanceStatesTheGateIsNotRequired holds test-fips-conformance's
// closing note to CI: while test-fips-gate is not one of UNIT_PASSES (the
// required unit-pass matrix), the note says it is not a required check and
// names nightly's test-fips-shard as the automatic full run, rather than
// implying every package is enforced.
func TestFIPSConformanceStatesTheGateIsNotRequired(t *testing.T) {
	if slices.Contains(unitPassLegs(t), fipsGateTarget) {
		t.Skip(fipsGateTarget + " is a required unit pass; the note's caveat no longer applies")
	}
	out := makeDryRun(t, filepath.Join(repoRoot, "Makefile"), "test-fips-conformance", "SHARDS=1")
	for _, w := range []string{"make test-fips-gate", "not a required check", "test-fips-shard"} {
		if !strings.Contains(out, w) {
			t.Errorf("make -n test-fips-conformance does not say %q:\n%s", w, out)
		}
	}
}
