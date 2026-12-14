package buildgates

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// releaseWorkflowPath is the workflow every v* tag runs (go-quicbaas#3466).
var releaseWorkflowPath = filepath.Join(workflowsDir, "release.yml")

// releaseVersion is how release.yml's upload steps name the tag's version.
const releaseVersion = "${{ needs.create-release.outputs.version }}"

// releaseImageNamespace is the one image namespace the release's GITHUB_TOKEN
// can push to: this repository's own packages.
const releaseImageNamespace = "${{ github.repository }}/"

// pinnedAction is an action reference pinned by a full commit SHA.
var pinnedAction = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$`)

// releaseAllowedPermissions is the most the release may ask for.
var releaseAllowedPermissions = map[string]string{"contents": "write", "packages": "write"}

// releaseAssets are the files the release must upload: the server and CLI
// binaries with their .sha256 (names unchanged), and the SDK tarball with its
// .sha256 and npm integrity string.
var releaseAssets = []string{
	"quicbaasd-" + releaseVersion + "-linux-${{ matrix.arch }}",
	"quicbaasd-" + releaseVersion + "-linux-${{ matrix.arch }}${{ matrix.variant == 'fips' && '-fips' || '' }}.sha256",
	"quicbaas-" + releaseVersion + "-linux-${{ matrix.arch }}",
	"quicbaas-" + releaseVersion + "-linux-${{ matrix.arch }}${{ matrix.variant == 'fips' && '-fips' || '' }}.sha256",
	"quicbaasd-" + releaseVersion + "-darwin-${{ matrix.arch }}.sha256",
	"quicbaas-" + releaseVersion + "-darwin-${{ matrix.arch }}.sha256",
	"go-quicbaas-sdk-" + releaseVersion + ".tgz",
	"go-quicbaas-sdk-" + releaseVersion + ".tgz.sha256",
	"go-quicbaas-sdk-" + releaseVersion + ".tgz.integrity",
	"checksums.txt",
}

// releaseImages are the images the release must push, by Dockerfile, each
// named by an env entry under releaseImageNamespace.
var releaseImages = map[string]string{
	"Dockerfile":     "IMAGE_NAME_DAEMON",
	"Dockerfile.cli": "IMAGE_NAME_CLI",
}

// releaseStep is one step of a release.yml job.
type releaseStep struct {
	job  string
	node *yaml.Node
}

func (s releaseStep) str(key string) string {
	if v := mapValue(s.node, key); v != nil {
		return v.Value
	}
	return ""
}

func (s releaseStep) with(key string) string {
	if v := mapValue(mapValue(s.node, "with"), key); v != nil {
		return v.Value
	}
	return ""
}

// releaseWorkflowProblems lists every way release.yml fails to publish a
// complete pre-release on an alpha tag with no manual step.
func releaseWorkflowProblems(body []byte) ([]string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, fmt.Errorf("empty document")
	}
	root := doc.Content[0]
	var problems []string

	// Trigger: a push of a v* tag, which an alpha tag matches.
	tags := mapValue(mapValue(mapValue(root, "on"), "push"), "tags")
	alpha := false
	if tags != nil {
		for _, t := range tags.Content {
			if ok, _ := filepath.Match(t.Value, "v0.17.0-alpha"); ok {
				alpha = true
			}
		}
	}
	if !alpha {
		problems = append(problems, "on.push.tags matches no v*-alpha tag")
	}

	// Permissions: contents: write and packages: write at most.
	problems = append(problems, permissionProblems("workflow", mapValue(root, "permissions"))...)

	env := mapValue(root, "env")
	if v := mapValue(env, "REGISTRY"); v == nil || v.Value != "ghcr.io" {
		problems = append(problems, "env.REGISTRY is not ghcr.io")
	}

	jobs := mapValue(root, "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return append(problems, "no jobs mapping"), nil
	}
	var steps []releaseStep
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		id, job := jobs.Content[i].Value, jobs.Content[i+1]
		if mapValue(job, "environment") != nil {
			problems = append(problems, fmt.Sprintf("job %q has an environment: a release waits on no approval", id))
		}
		problems = append(problems, permissionProblems("job "+id, mapValue(job, "permissions"))...)
		if v := mapValue(job, "uses"); v != nil && !pinnedAction.MatchString(v.Value) {
			problems = append(problems, fmt.Sprintf("job %q calls %q, not pinned by commit SHA", id, v.Value))
		}
		if seq := mapValue(job, "steps"); seq != nil {
			for _, st := range seq.Content {
				steps = append(steps, releaseStep{job: id, node: st})
			}
		}
	}

	uploaded := map[string]bool{}
	pushed := map[string]bool{}
	prerelease := false
	packs := false
	for _, st := range steps {
		uses := st.str("uses")
		if uses != "" && !pinnedAction.MatchString(uses) {
			problems = append(problems, fmt.Sprintf("job %q step %q uses %q, not pinned by commit SHA", st.job, st.str("name"), uses))
		}
		if strings.Contains(st.str("run"), "npm pack") {
			packs = true
		}
		action, _, _ := strings.Cut(uses, "@")
		switch action {
		case "softprops/action-gh-release":
			for _, f := range strings.Split(st.with("files"), "\n") {
				if f = strings.TrimSpace(f); f != "" {
					uploaded[f] = true
				}
			}
			if strings.Contains(st.with("prerelease"), "'alpha'") {
				prerelease = true
			}
		case "docker/build-push-action":
			if st.with("push") == "true" && st.str("if") == "" {
				pushed[st.with("file")] = true
			}
		}
	}
	if !prerelease {
		problems = append(problems, "no release step marks an alpha tag as a pre-release")
	}
	if !packs {
		problems = append(problems, "no step runs npm pack on the TypeScript SDK")
	}
	for _, want := range releaseAssets {
		if !uploadedPrefix(uploaded, want) {
			problems = append(problems, fmt.Sprintf("no release step uploads %s", want))
		}
	}
	for dockerfile, name := range releaseImages {
		if !pushed[dockerfile] {
			problems = append(problems, fmt.Sprintf("no unconditional build-push step pushes the %s image", dockerfile))
		}
		if v := mapValue(env, name); v == nil || !strings.HasPrefix(v.Value, releaseImageNamespace) {
			problems = append(problems, fmt.Sprintf("env.%s is not under this repository's package namespace %s", name, releaseImageNamespace))
		}
	}
	return problems, nil
}

// uploadedPrefix reports whether an uploaded file is want or want plus the
// fips suffix expression (the linux binaries' names).
func uploadedPrefix(uploaded map[string]bool, want string) bool {
	if uploaded[want] {
		return true
	}
	for f := range uploaded {
		if strings.HasPrefix(f, want) {
			return true
		}
	}
	return false
}

// permissionProblems lists the grants beyond releaseAllowedPermissions.
func permissionProblems(where string, perms *yaml.Node) []string {
	if perms == nil {
		return nil
	}
	if perms.Kind != yaml.MappingNode {
		return []string{fmt.Sprintf("%s permissions are %q, not a contents/packages mapping", where, perms.Value)}
	}
	var problems []string
	for i := 0; i+1 < len(perms.Content); i += 2 {
		k, v := perms.Content[i].Value, perms.Content[i+1].Value
		if v == "none" || v == "read" && releaseAllowedPermissions[k] != "" {
			continue
		}
		if releaseAllowedPermissions[k] != v {
			problems = append(problems, fmt.Sprintf("%s grants %s: %s beyond contents: write and packages: write", where, k, v))
		}
	}
	return problems
}

// TestReleaseWorkflowPublishesTheCompletePreRelease holds issue #3466 on
// release.yml: binaries, images under the repository's namespace and the SDK
// tarball, no approval environment, no wider permissions, SHA-pinned actions.
func TestReleaseWorkflowPublishesTheCompletePreRelease(t *testing.T) {
	body, err := os.ReadFile(releaseWorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	problems, err := releaseWorkflowProblems(body)
	if err != nil {
		t.Fatalf("parse release.yml: %v", err)
	}
	for _, p := range problems {
		t.Errorf("release.yml: %s", p)
	}
}

// TestReleaseWorkflowProblemsCatchesEachGap mutates the real release.yml one
// gap at a time and requires the checker to name it.
func TestReleaseWorkflowProblemsCatchesEachGap(t *testing.T) {
	body := readFile(t, releaseWorkflowPath)
	cases := map[string]struct{ old, new, want string }{
		"unpinned action":         {"actions/checkout@d23441a48e516b6c34aea4fa41551a30e30af803", "actions/checkout@v6", "not pinned by commit SHA"},
		"foreign image namespace": {"IMAGE_NAME_CLI: ${{ github.repository }}/quicbaas", "IMAGE_NAME_CLI: jeremyhahn/quicbaas", "env.IMAGE_NAME_CLI"},
		"approval environment":    {"    name: Create Release\n", "    name: Create Release\n    environment: release\n", "environment"},
		"wider permissions":       {"  packages: write\n", "  packages: write\n  actions: write\n", "actions: write"},
		"no SDK upload":           {".tgz.integrity\n", ".tgz.int\n", ".tgz.integrity"},
		"gated push":              {"      - name: Build and push image\n", "      - name: Build and push image\n        if: false\n", "pushes the"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(body, c.old) {
				t.Fatalf("release.yml lacks %q", c.old)
			}
			problems, err := releaseWorkflowProblems([]byte(strings.Replace(body, c.old, c.new, 1)))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.Join(problems, "\n"), c.want) {
				t.Fatalf("problems %q do not name %q", problems, c.want)
			}
		})
	}
}

// TestSDKPackageShipsDistOnly holds the SDK's package.json files field to the
// built dist output, so npm pack ships no tests or sources.
func TestSDKPackageShipsDistOnly(t *testing.T) {
	var pkg struct {
		Name  string   `json:"name"`
		Files []string `json:"files"`
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(repoRoot, "sdk", "typescript", "package.json"))), &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg.Name != "@quicbaas/sdk" {
		t.Fatalf("name = %q, want @quicbaas/sdk", pkg.Name)
	}
	if len(pkg.Files) == 0 {
		t.Fatal("package.json has no files field: npm pack would ship tests and sources")
	}
	for _, f := range pkg.Files {
		if f != "dist" && !strings.HasPrefix(f, "dist/") && !strings.HasPrefix(f, "!dist/") {
			t.Errorf("files entry %q is outside dist", f)
		}
	}
}

// TestActionlintGateCoversRelease requires release.yml in make actionlint.
func TestActionlintGateCoversRelease(t *testing.T) {
	for _, line := range strings.Split(readFile(t, filepath.Join(repoRoot, "Makefile")), "\n") {
		if strings.HasPrefix(line, "ACTIONLINT_FILES ") {
			if !strings.Contains(line, ".github/workflows/release.yml") {
				t.Fatalf("ACTIONLINT_FILES leaves out release.yml: %s", line)
			}
			return
		}
	}
	t.Fatal("Makefile has no ACTIONLINT_FILES line")
}
