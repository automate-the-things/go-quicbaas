package buildgates

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #3466: every alpha tag publishes a complete GitHub pre-release with no
// manual step. release.yml must carry the server and CLI binaries with their
// .sha256, the server and CLI images under this repository's own package
// namespace, and the TypeScript SDK tarball with its .sha256 and npm
// integrity string; it holds no approval environment, asks for no more than
// contents: write and packages: write, pins every action by commit SHA and
// sits in the actionlint gate.

var (
	releaseWorkflowPath = filepath.Join(workflowsDir, "release.yml")
	sdkPackageJSONPath  = filepath.Join(repoRoot, "sdk", "typescript", "package.json")
)

// releaseVersionExpr is how release.yml's jobs name the tag's version.
const releaseVersionExpr = "${{ needs.create-release.outputs.version }}"

// releaseImagePrefixExpr is the image namespace create-release derives from
// the repository the run belongs to.
const releaseImagePrefixExpr = "${{ needs.create-release.outputs.image_prefix }}"

// releaseAlphaTags are tags that must start a release run.
var releaseAlphaTags = []string{"v0.16.3-alpha", "v0.17.0-alpha.1"}

// releasePermissions is the most release.yml may ask for.
var releasePermissions = map[string]string{"contents": "write", "packages": "write"}

// pinnedActionRe is an action pinned by a full commit SHA.
var pinnedActionRe = regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)

type releaseStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

type releaseJob struct {
	Permissions yaml.Node         `yaml:"permissions"`
	Environment yaml.Node         `yaml:"environment"`
	Uses        string            `yaml:"uses"`
	Outputs     map[string]string `yaml:"outputs"`
	Steps       []releaseStep     `yaml:"steps"`
}

type releaseWorkflow struct {
	On struct {
		Push struct {
			Tags []string `yaml:"tags"`
		} `yaml:"push"`
	} `yaml:"on"`
	Permissions yaml.Node             `yaml:"permissions"`
	Jobs        map[string]releaseJob `yaml:"jobs"`
}

// actionName is the owner/repo part of a step's uses.
func actionName(uses string) string {
	name, _, _ := strings.Cut(uses, "@")
	return name
}

// permissionProblems lists what a permissions node grants beyond
// releasePermissions. top requires exactly releasePermissions.
func permissionProblems(where string, n *yaml.Node, top bool) []string {
	if n.Kind == 0 {
		if top {
			return []string{where + ": no permissions block; the default token grant is wider than contents: write and packages: write"}
		}
		return nil
	}
	if n.Kind != yaml.MappingNode {
		if n.Kind == yaml.ScalarNode && n.Value == "" && !top {
			return nil
		}
		return []string{fmt.Sprintf("%s: permissions %q is not a scope map limited to contents: write and packages: write", where, n.Value)}
	}
	var got map[string]string
	if err := n.Decode(&got); err != nil {
		return []string{where + ": permissions: " + err.Error()}
	}
	var problems []string
	for scope, level := range got {
		allowed, ok := releasePermissions[scope]
		switch {
		case level == "none":
		case !ok:
			problems = append(problems, fmt.Sprintf("%s: permissions grant %s: %s", where, scope, level))
		case level != "read" && level != allowed:
			problems = append(problems, fmt.Sprintf("%s: permissions grant %s: %s", where, scope, level))
		}
	}
	if top {
		for scope, level := range releasePermissions {
			if got[scope] != level {
				problems = append(problems, fmt.Sprintf("%s: permissions lack %s: %s", where, scope, level))
			}
		}
	}
	slices.Sort(problems)
	return problems
}

// releaseProblems lists everything release.yml, the SDK's package.json and
// the Makefile's actionlint gate lack for #3466's pre-release.
func releaseProblems(workflow, packageJSON, makefile []byte) []string {
	var wf releaseWorkflow
	if err := yaml.Unmarshal(workflow, &wf); err != nil {
		return []string{"release.yml does not parse: " + err.Error()}
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	for _, tag := range releaseAlphaTags {
		if !slices.ContainsFunc(wf.On.Push.Tags, func(p string) bool { ok, _ := path.Match(p, tag); return ok }) {
			add("release.yml: tag %s starts no release run (on.push.tags %v)", tag, wf.On.Push.Tags)
		}
	}

	problems = append(problems, permissionProblems("release.yml", &wf.Permissions, true)...)

	jobNames := make([]string, 0, len(wf.Jobs))
	for name := range wf.Jobs {
		jobNames = append(jobNames, name)
	}
	slices.Sort(jobNames)

	var files []string
	var steps []releaseStep
	prerelease := false
	for _, name := range jobNames {
		job := wf.Jobs[name]
		if job.Environment.Kind != 0 {
			add("release.yml: job %s names an environment; a release needs no approval step", name)
		}
		problems = append(problems, permissionProblems("release.yml: job "+name, &job.Permissions, false)...)
		if job.Uses != "" && !strings.HasPrefix(job.Uses, "./") && !pinnedActionRe.MatchString(job.Uses) {
			add("release.yml: job %s uses %s, not pinned by commit SHA", name, job.Uses)
		}
		for _, st := range job.Steps {
			steps = append(steps, st)
			if st.Uses == "" || strings.HasPrefix(st.Uses, "./") {
				continue
			}
			if !pinnedActionRe.MatchString(st.Uses) {
				add("release.yml: job %s step %q uses %s, not pinned by commit SHA", name, st.Name, st.Uses)
			}
			if actionName(st.Uses) != "softprops/action-gh-release" {
				continue
			}
			for _, f := range strings.Split(st.With["files"], "\n") {
				if f = strings.TrimSpace(f); f != "" {
					files = append(files, f)
				}
			}
			if strings.Contains(st.With["prerelease"], "'alpha'") && st.With["draft"] != "true" {
				prerelease = true
			}
		}
	}
	if !prerelease {
		add("release.yml: no release step publishes an alpha tag as a non-draft pre-release")
	}

	// The binaries, each with its .sha256, under the existing asset names.
	for _, bin := range []string{"quicbaasd", "quicbaas"} {
		for _, os := range []string{"linux", "darwin"} {
			prefix := bin + "-" + releaseVersionExpr + "-" + os + "-${{ matrix.arch }}"
			for _, suffix := range []string{"", ".sha256"} {
				want := prefix
				if !slices.ContainsFunc(files, func(f string) bool {
					rest, ok := strings.CutPrefix(f, want)
					if !ok {
						return false
					}
					if suffix == "" {
						return !strings.HasSuffix(rest, ".sha256")
					}
					return strings.HasSuffix(rest, suffix)
				}) {
					add("release.yml: no release asset %s<variant>%s", want, suffix)
				}
			}
		}
	}

	// The SDK tarball, its .sha256 and its npm integrity string.
	sdk := "go-quicbaas-sdk-" + releaseVersionExpr + ".tgz"
	for _, want := range []string{sdk, sdk + ".sha256", sdk + ".integrity"} {
		if !slices.Contains(files, want) {
			add("release.yml: no release asset %s", want)
		}
	}
	packStep := slices.IndexFunc(steps, func(st releaseStep) bool { return strings.Contains(st.Run, "npm pack") })
	if packStep < 0 {
		add("release.yml: no step packs the TypeScript SDK (npm pack)")
	} else {
		run := steps[packStep].Run
		for _, want := range []string{"tar -tzf", "openssl dgst -sha512", ".integrity"} {
			if !strings.Contains(run, want) {
				add("release.yml: the SDK pack step does not check the tarball with %q", want)
			}
		}
	}

	// The images, under this repository's own package namespace.
	create, ok := wf.Jobs["create-release"]
	if !ok || !strings.Contains(create.Outputs["image_prefix"], "image_prefix") {
		add("release.yml: create-release does not output image_prefix")
	}
	if !slices.ContainsFunc(create.Steps, func(st releaseStep) bool {
		return strings.Contains(st.Run, "image_prefix=") && strings.Contains(st.Run, "${GITHUB_REPOSITORY,,}")
	}) {
		add("release.yml: create-release does not derive image_prefix from this repository (${GITHUB_REPOSITORY,,})")
	}
	images := map[string]bool{}
	for _, st := range steps {
		if actionName(st.Uses) == "docker/metadata-action" {
			img := st.With["images"]
			if !strings.HasPrefix(img, releaseImagePrefixExpr+"/") {
				add("release.yml: step %q tags image %s outside this repository's namespace %s", st.Name, img, releaseImagePrefixExpr)
			}
			images[img] = true
		}
	}
	pushed := map[string]bool{}
	for _, st := range steps {
		if actionName(st.Uses) == "docker/build-push-action" && st.With["push"] == "true" {
			pushed[st.With["file"]] = st.With["tags"] == "${{ steps.meta.outputs.tags }}"
		}
	}
	for _, img := range []string{"quicbaasd", "quicbaas"} {
		if !images[releaseImagePrefixExpr+"/"+img] {
			add("release.yml: no image %s/%s", releaseImagePrefixExpr, img)
		}
	}
	for _, dockerfile := range []string{"Dockerfile", "Dockerfile.cli"} {
		if !pushed[dockerfile] {
			add("release.yml: no step pushes the %s image with the metadata tags", dockerfile)
		}
	}

	// The SDK tarball ships the built dist output only.
	var pkg struct {
		Files []string `json:"files"`
	}
	if err := json.Unmarshal(packageJSON, &pkg); err != nil {
		add("sdk/typescript/package.json does not parse: %v", err)
	} else if !slices.Equal(pkg.Files, []string{"dist"}) {
		add("sdk/typescript/package.json: files is %q; a pack must ship only [\"dist\"]", pkg.Files)
	}

	// release.yml sits in the actionlint gate.
	lintFiles := regexp.MustCompile(`(?m)^ACTIONLINT_FILES \?= (.*)$`).FindSubmatch(makefile)
	if lintFiles == nil || !slices.Contains(strings.Fields(string(lintFiles[1])), ".github/workflows/release.yml") {
		add("Makefile: ACTIONLINT_FILES leaves .github/workflows/release.yml out of the actionlint gate")
	}
	return problems
}

func releaseInputs(t *testing.T) (workflow, packageJSON, makefile []byte) {
	t.Helper()
	return []byte(readFile(t, releaseWorkflowPath)), []byte(readFile(t, sdkPackageJSONPath)), []byte(readFile(t, makefilePath))
}

// TestReleasePublishesAlphaPreRelease holds #3466 on the repository's own
// release.yml, SDK package.json and actionlint gate.
func TestReleasePublishesAlphaPreRelease(t *testing.T) {
	wf, pkg, mk := releaseInputs(t)
	if p := releaseProblems(wf, pkg, mk); len(p) > 0 {
		t.Errorf("an alpha tag does not publish a complete pre-release:\n%s", strings.Join(p, "\n"))
	}
}

// TestReleaseProblems_Mutations breaks one requirement at a time in a
// workflow that meets them all and expects releaseProblems to name it.
func TestReleaseProblems_Mutations(t *testing.T) {
	good := []byte(goodReleaseWorkflow)
	goodPkg := []byte(`{"name":"@quicbaas/sdk","files":["dist"]}`)
	goodMk := []byte("ACTIONLINT_FILES ?= .github/workflows/ci.yml .github/workflows/release.yml\n")
	if p := releaseProblems(good, goodPkg, goodMk); len(p) > 0 {
		t.Fatalf("the reference inputs have problems: %v", p)
	}
	pin := "actions/checkout@d23441a48e516b6c34aea4fa41551a30e30af803"
	for _, c := range []struct {
		name, from, to, want string
		pkg, mk              string
	}{
		{name: "no alpha tag", from: "- 'v*'", to: "- 'release-*'", want: "tag v0.16.3-alpha starts no release run"},
		{name: "approval environment", from: "  create-release:\n", to: "  create-release:\n    environment: release\n", want: "names an environment"},
		{name: "wider top permissions", from: "  packages: write\n", to: "  packages: write\n  id-token: write\n", want: "permissions grant id-token: write"},
		{name: "write-all", from: "permissions:\n  contents: write\n  packages: write\n", to: "permissions: write-all\n", want: `permissions "write-all"`},
		{name: "wider job permissions", from: "    runs-on: ubuntu-latest\n    outputs:", to: "    runs-on: ubuntu-latest\n    permissions:\n      actions: write\n    outputs:", want: "job create-release: permissions grant actions: write"},
		{name: "unpinned action", from: pin, to: "actions/checkout@v6", want: "not pinned by commit SHA"},
		{name: "not a pre-release", from: "prerelease: ${{ contains(steps.get_version.outputs.version, 'alpha') }}", to: "prerelease: false", want: "non-draft pre-release"},
		{name: "no linux binary", from: "            quicbaasd-${{ needs.create-release.outputs.version }}-linux-${{ matrix.arch }}\n", to: "", want: "no release asset quicbaasd-${{ needs.create-release.outputs.version }}-linux-${{ matrix.arch }}<variant>\n"},
		{name: "no binary checksum", from: "quicbaas-${{ needs.create-release.outputs.version }}-darwin-${{ matrix.arch }}.sha256", to: "quicbaas-checksums", want: "-darwin-${{ matrix.arch }}<variant>.sha256"},
		{name: "no SDK tarball", from: "            go-quicbaas-sdk-${{ needs.create-release.outputs.version }}.tgz\n", to: "", want: "no release asset go-quicbaas-sdk-${{ needs.create-release.outputs.version }}.tgz\n"},
		{name: "no SDK integrity", from: "            go-quicbaas-sdk-${{ needs.create-release.outputs.version }}.tgz.integrity\n", to: "", want: "no release asset go-quicbaas-sdk-${{ needs.create-release.outputs.version }}.tgz.integrity\n"},
		{name: "no integrity check", from: "openssl dgst -sha512", to: "true", want: "openssl dgst -sha512"},
		{name: "no SDK pack", from: "npm pack", to: "npm publish", want: "no step packs the TypeScript SDK"},
		{name: "foreign image namespace", from: "images: ${{ needs.create-release.outputs.image_prefix }}/quicbaasd", to: "images: ghcr.io/jeremyhahn/quicbaasd", want: "outside this repository's namespace"},
		{name: "image prefix not from the repository", from: "${GITHUB_REPOSITORY,,}", to: "jeremyhahn", want: "does not derive image_prefix"},
		{name: "CLI image not pushed", from: "push: true # cli", to: "push: false # cli", want: "pushes the Dockerfile.cli image"},
		{name: "SDK ships sources", pkg: `{"name":"@quicbaas/sdk"}`, want: "a pack must ship only"},
		{name: "release.yml out of actionlint", mk: "ACTIONLINT_FILES ?= .github/workflows/ci.yml\n", want: "out of the actionlint gate"},
	} {
		t.Run(c.name, func(t *testing.T) {
			wf, p, m := goodReleaseWorkflow, string(goodPkg), string(goodMk)
			if c.from != "" {
				if !strings.Contains(wf, c.from) {
					t.Fatalf("the reference workflow lacks %q", c.from)
				}
				wf = strings.Replace(wf, c.from, c.to, 1)
			}
			if c.pkg != "" {
				p = c.pkg
			}
			if c.mk != "" {
				m = c.mk
			}
			got := strings.Join(releaseProblems([]byte(wf), []byte(p), []byte(m)), "\n") + "\n"
			if !strings.Contains(got, c.want) {
				t.Errorf("want a problem containing %q, got:\n%s", c.want, got)
			}
		})
	}
}

// goodReleaseWorkflow is the smallest workflow that meets every #3466
// requirement; the mutations break it one requirement at a time.
const goodReleaseWorkflow = `name: Release
on:
  push:
    tags:
      - 'v*'
permissions:
  contents: write
  packages: write
jobs:
  create-release:
    runs-on: ubuntu-latest
    outputs:
      version: ${{ steps.get_version.outputs.version }}
      image_prefix: ${{ steps.get_version.outputs.image_prefix }}
    steps:
      - uses: actions/checkout@d23441a48e516b6c34aea4fa41551a30e30af803 # v6.1.0
      - id: get_version
        run: |
          echo "version=${GITHUB_REF#refs/tags/v}" >> "$GITHUB_OUTPUT"
          echo "image_prefix=${REGISTRY}/${GITHUB_REPOSITORY,,}" >> "$GITHUB_OUTPUT"
      - uses: softprops/action-gh-release@3bb12739c298aeb8a4eeaf626c5b8d85266b0e65 # v2.6.2
        with:
          draft: false
          prerelease: ${{ contains(steps.get_version.outputs.version, 'alpha') }}
  build-binaries:
    needs: create-release
    runs-on: ubuntu-latest
    steps:
      - uses: softprops/action-gh-release@3bb12739c298aeb8a4eeaf626c5b8d85266b0e65 # v2.6.2
        with:
          files: |
            quicbaasd-${{ needs.create-release.outputs.version }}-linux-${{ matrix.arch }}
            quicbaasd-${{ needs.create-release.outputs.version }}-linux-${{ matrix.arch }}.sha256
            quicbaas-${{ needs.create-release.outputs.version }}-linux-${{ matrix.arch }}
            quicbaas-${{ needs.create-release.outputs.version }}-linux-${{ matrix.arch }}.sha256
            quicbaasd-${{ needs.create-release.outputs.version }}-darwin-${{ matrix.arch }}
            quicbaasd-${{ needs.create-release.outputs.version }}-darwin-${{ matrix.arch }}.sha256
            quicbaas-${{ needs.create-release.outputs.version }}-darwin-${{ matrix.arch }}
            quicbaas-${{ needs.create-release.outputs.version }}-darwin-${{ matrix.arch }}.sha256
  build-sdk:
    needs: create-release
    runs-on: ubuntu-latest
    steps:
      - run: |
          npm pack --json > pack.json
          tar -tzf go-quicbaas-sdk.tgz
          openssl dgst -sha512 -binary go-quicbaas-sdk.tgz
          printf '%s\n' "$INTEGRITY" > go-quicbaas-sdk.tgz.integrity
      - uses: softprops/action-gh-release@3bb12739c298aeb8a4eeaf626c5b8d85266b0e65 # v2.6.2
        with:
          files: |
            go-quicbaas-sdk-${{ needs.create-release.outputs.version }}.tgz
            go-quicbaas-sdk-${{ needs.create-release.outputs.version }}.tgz.sha256
            go-quicbaas-sdk-${{ needs.create-release.outputs.version }}.tgz.integrity
  build-docker:
    needs: create-release
    runs-on: ubuntu-latest
    steps:
      - id: meta
        uses: docker/metadata-action@c299e40c65443455700f0fdfc63efafe5b349051 # v5.10.0
        with:
          images: ${{ needs.create-release.outputs.image_prefix }}/quicbaasd
      - uses: docker/build-push-action@10e90e3645eae34f1e60eeb005ba3a3d33f178e8 # v6.19.2
        with:
          file: Dockerfile
          push: true
          tags: ${{ steps.meta.outputs.tags }}
  build-docker-cli:
    needs: create-release
    runs-on: ubuntu-latest
    steps:
      - id: meta
        uses: docker/metadata-action@c299e40c65443455700f0fdfc63efafe5b349051 # v5.10.0
        with:
          images: ${{ needs.create-release.outputs.image_prefix }}/quicbaas
      - uses: docker/build-push-action@10e90e3645eae34f1e60eeb005ba3a3d33f178e8 # v6.19.2
        with:
          file: Dockerfile.cli
          push: true # cli
          tags: ${{ steps.meta.outputs.tags }}
`
