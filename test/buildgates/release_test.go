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
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #3466: every alpha tag publishes, in one release run with no manual step,
// a pre-release carrying the binaries, the images and the SDK tarball.

const (
	releaseWorkflowPath = ".github/workflows/release.yml"
	// releaseAlphaTag is a tag the release must fire on.
	releaseAlphaTag = "v0.16.3-alpha"
	releaseVersion  = "${{ needs.create-release.outputs.version }}"
	releaseImageNS  = "${{ needs.create-release.outputs.image_namespace }}"
)

type releaseStep struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

type releaseJob struct {
	Needs       any               `yaml:"needs"`
	Environment any               `yaml:"environment"`
	Permissions any               `yaml:"permissions"`
	Outputs     map[string]string `yaml:"outputs"`
	Steps       []releaseStep     `yaml:"steps"`
}

type releaseWorkflow struct {
	On struct {
		Push struct {
			Tags []string `yaml:"tags"`
		} `yaml:"push"`
	} `yaml:"on"`
	Permissions any                   `yaml:"permissions"`
	Env         map[string]string     `yaml:"env"`
	Jobs        map[string]releaseJob `yaml:"jobs"`
}

// pinnedAction is an action reference pinned to a full commit SHA.
var pinnedAction = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$`)

// releasePermissions is the most a release token may hold.
var releasePermissions = map[string]bool{"contents": true, "packages": true}

func permissionProblems(where string, perms any) []string {
	switch p := perms.(type) {
	case nil:
		return nil
	case map[string]any:
		var problems []string
		for _, scope := range slices.Sorted(func(yield func(string) bool) {
			for k := range p {
				if !yield(k) {
					return
				}
			}
		}) {
			level, _ := p[scope].(string)
			if level == "none" {
				continue
			}
			if !releasePermissions[scope] {
				problems = append(problems, where+" grants "+scope+": "+level+", beyond contents: write and packages: write")
			}
		}
		return problems
	default:
		return []string{where + " permissions are " + strings.TrimSpace(asString(perms)) + ", not a contents/packages map"}
	}
}

func asString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func jobNeeds(j releaseJob) []string {
	switch n := j.Needs.(type) {
	case string:
		return []string{n}
	case []any:
		var out []string
		for _, v := range n {
			s, _ := v.(string)
			out = append(out, s)
		}
		return out
	}
	return nil
}

func uploadedFiles(j releaseJob) []string {
	var files []string
	for _, st := range j.Steps {
		if strings.HasPrefix(st.Uses, "softprops/action-gh-release@") {
			for _, f := range strings.Split(st.With["files"], "\n") {
				if f = strings.TrimSpace(f); f != "" {
					files = append(files, f)
				}
			}
		}
	}
	return files
}

// imagePushed reports whether job pushes the image built from dockerfile
// under the repository's own namespace: a pushing build-push step tagged
// from a metadata step whose image is <registry>/<image_namespace>/<image>.
func imagePushed(j releaseJob, dockerfile, image string) bool {
	var meta, push bool
	for _, st := range j.Steps {
		switch {
		case strings.HasPrefix(st.Uses, "docker/metadata-action@"):
			meta = st.With["images"] == "${{ env.REGISTRY }}/"+releaseImageNS+"/"+image
		case strings.HasPrefix(st.Uses, "docker/build-push-action@"):
			if st.With["file"] == dockerfile && st.With["push"] == "true" && st.With["tags"] == "${{ steps.meta.outputs.tags }}" {
				push = true
			}
		}
	}
	return meta && push
}

// shellCommentRe is a comment that takes a whole line of a script.
var shellCommentRe = regexp.MustCompile(`(?m)^[ \t]*#.*$`)

// inlineBuilds is what a release build job must leave to
// scripts/release-build.sh (#3809).
var inlineBuilds = []struct {
	what string
	re   *regexp.Regexp
}{
	{"go build", regexp.MustCompile(`\bgo[\s\\]+build\b`)},
	{"-ldflags", regexp.MustCompile(`-ldflags`)},
	{"a pkg/version stamp", regexp.MustCompile(`pkg/version\.`)},
	{"date", regexp.MustCompile("(?m)(?:^|[\\s;|&(/`])date(?:[\\s;|&)`]|$)")},
}

// releaseBuildProblems lists what keeps a job from building its binaries with
// scripts/release-build.sh alone, in the one digest-pinned toolchain image.
func releaseBuildProblems(name string, job releaseJob) []string {
	const image = `"$GO_TOOLCHAIN_IMAGE"`
	var problems, operands []string
	add := func(p string) { problems = append(problems, "job "+name+" "+p) }
	callsScript := false
	for _, st := range job.Steps {
		for _, action := range []string{"docker/setup-qemu-action", "actions/setup-go"} {
			if strings.HasPrefix(st.Uses, action+"@") {
				add("sets up " + action + ": its binaries cross-compile in GO_TOOLCHAIN_IMAGE")
			}
		}
		script := shellCommentRe.ReplaceAllString(st.Run, "")
		callsScript = callsScript || strings.Contains(script, "scripts/release-build.sh")
		for _, b := range inlineBuilds {
			if b.re.MatchString(script) {
				add("runs " + b.what + " in step " + st.Name + ": scripts/release-build.sh does that")
			}
		}
		if strings.Contains(script, "--platform") {
			add("passes --platform in step " + st.Name + ": every leg cross-compiles on the runner's platform")
		}
		ops, err := imageOperands(st.Run)
		if err != nil {
			add("step " + st.Name + ": " + err.Error())
		}
		operands = append(operands, ops...)
	}
	if !callsScript {
		add("does not call scripts/release-build.sh")
	}
	if len(operands) != 1 {
		add("has " + strconv.Itoa(len(operands)) + " docker create or docker run commands, want 1")
	}
	for _, op := range operands {
		if op != image {
			add("builds in " + op + ", not in " + image)
		}
	}
	return problems
}

// releaseProblems lists what keeps the release workflow from publishing a
// complete pre-release on an alpha tag.
func releaseProblems(raw []byte) []string {
	var wf releaseWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return []string{"parse: " + err.Error()}
	}
	var problems []string
	add := func(p string) { problems = append(problems, p) }

	fires := false
	for _, pat := range wf.On.Push.Tags {
		if ok, _ := path.Match(pat, releaseAlphaTag); ok {
			fires = true
		}
	}
	if !fires {
		add("on.push.tags does not match " + releaseAlphaTag)
	}

	top, _ := wf.Permissions.(map[string]any)
	if top["contents"] != "write" || top["packages"] != "write" {
		add("top-level permissions lack contents: write and packages: write")
	}
	problems = append(problems, permissionProblems("workflow", wf.Permissions)...)

	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range wf.Jobs {
			if !yield(k) {
				return
			}
		}
	}) {
		job := wf.Jobs[name]
		if job.Environment != nil {
			add("job " + name + " names an environment: a release must need no approval")
		}
		problems = append(problems, permissionProblems("job "+name, job.Permissions)...)
		for _, st := range job.Steps {
			if st.Uses != "" && !strings.HasPrefix(st.Uses, "./") && !pinnedAction.MatchString(st.Uses) {
				add("job " + name + " uses " + st.Uses + ": not pinned by commit SHA")
			}
		}
	}

	create, ok := wf.Jobs["create-release"]
	if !ok {
		return append(problems, "no create-release job")
	}
	prerelease := false
	for _, st := range create.Steps {
		if strings.HasPrefix(st.Uses, "softprops/action-gh-release@") &&
			strings.Contains(st.With["prerelease"], "contains(steps.get_version.outputs.version, 'alpha')") &&
			st.With["draft"] == "false" {
			prerelease = true
		}
	}
	if !prerelease {
		add("create-release does not publish an alpha tag as a non-draft pre-release")
	}
	nsStep := strings.TrimSuffix(strings.TrimPrefix(create.Outputs["image_namespace"], "${{ steps."), ".outputs.namespace }}")
	nsFromRepo := false
	for _, st := range create.Steps {
		if st.ID == nsStep && strings.Contains(st.Run, `namespace=${GITHUB_REPOSITORY,,}`) {
			nsFromRepo = true
		}
	}
	if !nsFromRepo {
		add("create-release output image_namespace is not this repository's lower-cased owner/name")
	}
	if strings.Contains(string(raw), "jeremyhahn/quicbaas") {
		add("an image path names jeremyhahn/quicbaas*, a namespace outside this repository")
	}

	// Every artifact, and which job uploads it.
	wantFiles := map[string][]string{
		"build-binaries": {
			"quicbaasd-" + releaseVersion + "-linux-${{ matrix.arch }}${{ matrix.variant == 'fips' && '-fips' || '' }}",
			"quicbaasd-" + releaseVersion + "-linux-${{ matrix.arch }}${{ matrix.variant == 'fips' && '-fips' || '' }}.sha256",
			"quicbaas-" + releaseVersion + "-linux-${{ matrix.arch }}${{ matrix.variant == 'fips' && '-fips' || '' }}",
			"quicbaas-" + releaseVersion + "-linux-${{ matrix.arch }}${{ matrix.variant == 'fips' && '-fips' || '' }}.sha256",
		},
		"build-darwin-binaries": {
			"quicbaasd-" + releaseVersion + "-darwin-${{ matrix.arch }}",
			"quicbaasd-" + releaseVersion + "-darwin-${{ matrix.arch }}.sha256",
			"quicbaas-" + releaseVersion + "-darwin-${{ matrix.arch }}",
			"quicbaas-" + releaseVersion + "-darwin-${{ matrix.arch }}.sha256",
		},
		"build-sdk": {
			"go-quicbaas-sdk-" + releaseVersion + ".tgz",
			"go-quicbaas-sdk-" + releaseVersion + ".tgz.sha256",
			"go-quicbaas-sdk-" + releaseVersion + ".tgz.integrity",
		},
	}
	for _, jobName := range slices.Sorted(func(yield func(string) bool) {
		for k := range wantFiles {
			if !yield(k) {
				return
			}
		}
	}) {
		got := uploadedFiles(wf.Jobs[jobName])
		for _, f := range wantFiles[jobName] {
			if !slices.Contains(got, f) {
				add("job " + jobName + " does not upload " + f)
			}
		}
	}

	if img := wf.Env["GO_TOOLCHAIN_IMAGE"]; !digestPinnedRe.MatchString(img) {
		add("env GO_TOOLCHAIN_IMAGE is " + strconv.Quote(img) + ", not name:tag@sha256:<digest>")
	}
	for _, name := range []string{"build-binaries", "build-darwin-binaries"} {
		problems = append(problems, releaseBuildProblems(name, wf.Jobs[name])...)
	}

	sdk := wf.Jobs["build-sdk"]
	packs, checks := false, false
	for _, st := range sdk.Steps {
		packs = packs || strings.Contains(st.Run, "npm pack --json")
		checks = checks || strings.Contains(st.Run, "go run ./scripts/release/sdkpack")
	}
	if !packs || !checks {
		add("job build-sdk does not npm pack the SDK and check it with scripts/release/sdkpack")
	}

	for _, img := range []struct{ job, file, image string }{
		{"build-docker", "Dockerfile", "${{ env.IMAGE_NAME_DAEMON }}"},
		{"build-docker-cli", "Dockerfile.cli", "${{ env.IMAGE_NAME_CLI }}"},
		{"build-docker-fips", "Dockerfile.fips", "${{ env.IMAGE_NAME_DAEMON }}"},
	} {
		if !imagePushed(wf.Jobs[img.job], img.file, img.image) {
			add("job " + img.job + " does not push " + img.file + " under " + releaseImageNS)
		}
	}

	// The master checksums wait for every uploaded .sha256.
	for _, j := range []string{"build-binaries", "build-darwin-binaries", "build-sdk"} {
		if !slices.Contains(jobNeeds(wf.Jobs["create-checksums"]), j) {
			add("create-checksums does not need " + j)
		}
	}
	return problems
}

func readRelease(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, releaseWorkflowPath))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestReleasePublishesACompleteAlphaPreRelease(t *testing.T) {
	for _, p := range releaseProblems(readRelease(t)) {
		t.Error(p)
	}
}

func TestReleaseProblemsCatchesRegressions(t *testing.T) {
	const (
		buildStep   = "      - name: Build binaries\n"
		startBuild  = "          docker start -a \"$CID\"\n"
		darwinSteps = "        arch: [amd64, arm64]\n    steps:\n"
	)
	raw := string(readRelease(t))
	mutations := []struct {
		name, old, new, want string
	}{
		{"approval environment", "  build-sdk:\n", "  build-sdk:\n    environment: release\n", "names an environment"},
		{"extra permission", "  packages: write\n", "  packages: write\n  id-token: write\n", "grants id-token"},
		{"job write-all", "  build-sdk:\n", "  build-sdk:\n    permissions: write-all\n", "not a contents/packages map"},
		{"unpinned action", "uses: docker/login-action@8aa5831fb8d48d8f76594c7ddde61ae58019f550 # v4.8.0", "uses: docker/login-action@v4", "not pinned"},
		{"old image namespace", "IMAGE_NAME_DAEMON: quicbaasd", "IMAGE_NAME_DAEMON: jeremyhahn/quicbaasd", "outside this repository"},
		{"no SDK integrity", "            go-quicbaas-sdk-${{ needs.create-release.outputs.version }}.tgz.integrity\n", "", ".tgz.integrity"},
		{"no SDK check", "go run ./scripts/release/sdkpack", "true", "scripts/release/sdkpack"},
		{"no image push", "push: true", "push: false", "does not push"},
		{"no linux checksum", "            quicbaasd-${{ needs.create-release.outputs.version }}-linux-${{ matrix.arch }}${{ matrix.variant == 'fips' && '-fips' || '' }}.sha256\n", "", "-linux-"},
		{"draft release", "draft: false", "draft: true", "pre-release"},
		{"no alpha tags", "      - 'v*'\n", "      - 'v[0-9]*.[0-9]*.[0-9]'\n", "does not match"},
		{"inline go build", startBuild, startBuild + "          go build -o dist/quicbaasd ./cmd/quicbaasd\n", "job build-binaries runs go build"},
		{"clock stamp", "SOURCE_DATE_EPOCH=$(git log -1 --format=%ct)", "SOURCE_DATE_EPOCH=$(date +%s)", "job build-binaries runs date"},
		{"QEMU back", buildStep, "      - uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0\n" + buildStep, "job build-binaries sets up docker/setup-qemu-action"},
		{"setup-go back", darwinSteps, darwinSteps + "      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0\n", "job build-darwin-binaries sets up actions/setup-go"},
		{"toolchain image by tag", "-alpine@sha256:", "-alpine-", "env GO_TOOLCHAIN_IMAGE is"},
	}
	for _, m := range mutations {
		t.Run(m.name, func(t *testing.T) {
			if !strings.Contains(raw, m.old) {
				t.Fatalf("release.yml no longer contains %q", m.old)
			}
			var hit bool
			for _, p := range releaseProblems([]byte(strings.Replace(raw, m.old, m.new, 1))) {
				hit = hit || strings.Contains(p, m.want)
			}
			if !hit {
				t.Errorf("mutation not caught: want a problem containing %q", m.want)
			}
		})
	}
}

// TestSDKPackShipsOnlyDist pins package.json's files field: npm packs only
// what it names, so the tarball carries dist and not src or test.
func TestSDKPackShipsOnlyDist(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot, "sdk/typescript/package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Files []string `json:"files"`
		Main  string   `json:"main"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pkg.Files, []string{"dist"}) {
		t.Errorf("sdk/typescript/package.json files = %q, want [dist]", pkg.Files)
	}
	if !strings.HasPrefix(pkg.Main, "dist/") {
		t.Errorf("main = %q is not in dist: the packed SDK would not load", pkg.Main)
	}
}

// TestReleaseIsInTheActionlintGate pins release.yml in make actionlint.
func TestReleaseIsInTheActionlintGate(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^ACTIONLINT_FILES \?= (.*)$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("Makefile sets no ACTIONLINT_FILES")
	}
	if !slices.Contains(strings.Fields(string(m[1])), releaseWorkflowPath) {
		t.Errorf("ACTIONLINT_FILES = %q, want it to name %s", m[1], releaseWorkflowPath)
	}
}
