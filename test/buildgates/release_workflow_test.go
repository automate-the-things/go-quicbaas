package buildgates

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Issue #3466: every alpha tag publishes, in one release run and with no
// manual step, a GitHub pre-release carrying the server and CLI binaries (each
// with a .sha256), the server and CLI images under this repository's own
// package namespace, and the TypeScript SDK as go-quicbaas-sdk-<ver>.tgz with
// its .sha256 and npm sha512 integrity string.

var (
	releaseWorkflowPath = filepath.Join(workflowsDir, "release.yml")
	sdkPackageJSONPath  = filepath.Join(repoRoot, "sdk", "typescript", "package.json")
)

const (
	// releaseAlphaTag is the kind of tag the release must publish.
	releaseAlphaTag = "v0.16.3-alpha"
	// releaseVersionExpr is the version every asset name carries.
	releaseVersionExpr = "${{ needs.create-release.outputs.version }}"
	// releaseAction uploads release assets and creates the release.
	releaseAction = "softprops/action-gh-release"
	// releaseImageNamespace is the repository's own package namespace, the one
	// its GITHUB_TOKEN can write.
	releaseImageNamespace = "${{ github.repository }}"
	// releaseImagePrefix is how a pushed image name starts.
	releaseImagePrefix = "${{ env.REGISTRY }}/${{ env.IMAGE_NAMESPACE }}/"
)

// releasePinned is an action reference pinned by a full commit SHA.
var releasePinned = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$`)

// releaseMatrixRef is a ${{ matrix.<key> }} reference.
var releaseMatrixRef = regexp.MustCompile(`\$\{\{\s*matrix\.([A-Za-z0-9_-]+)\s*\}\}`)

// releaseAllowedPermissions are the most the release workflow's token may hold.
var releaseAllowedPermissions = map[string]bool{"contents": true, "packages": true}

// releaseRequiredAssets are the asset lines the release must upload: the
// prefix of each binary's name and the SDK tarball's names.
var releaseRequiredAssets = []struct {
	what    string
	prefix  string
	suffix  string
	exactly bool
}{
	{what: "the linux server binary", prefix: "quicbaasd-" + releaseVersionExpr + "-linux-"},
	{what: "the linux server binary's .sha256", prefix: "quicbaasd-" + releaseVersionExpr + "-linux-", suffix: ".sha256"},
	{what: "the linux CLI binary", prefix: "quicbaas-" + releaseVersionExpr + "-linux-"},
	{what: "the linux CLI binary's .sha256", prefix: "quicbaas-" + releaseVersionExpr + "-linux-", suffix: ".sha256"},
	{what: "the darwin server binary", prefix: "quicbaasd-" + releaseVersionExpr + "-darwin-"},
	{what: "the darwin CLI binary", prefix: "quicbaas-" + releaseVersionExpr + "-darwin-"},
	{what: "the SDK tarball", prefix: "go-quicbaas-sdk-" + releaseVersionExpr + ".tgz", exactly: true},
	{what: "the SDK tarball's .sha256", prefix: "go-quicbaas-sdk-" + releaseVersionExpr + ".tgz.sha256", exactly: true},
	{what: "the SDK tarball's npm integrity string", prefix: "go-quicbaas-sdk-" + releaseVersionExpr + ".tgz.integrity", exactly: true},
}

// releaseRequiredImages maps each Dockerfile the release must push to the
// image name it is pushed under.
var releaseRequiredImages = map[string]string{
	"Dockerfile":     releaseImagePrefix + "quicbaasd",
	"Dockerfile.cli": releaseImagePrefix + "quicbaas",
}

// releaseStep is one step of a job, with ${{ matrix.* }} resolved for one
// matrix entry.
type releaseStep struct {
	job  string
	uses string
	run  string
	with map[string]string
	id   string
}

// releaseMatrixEntries lists a job's matrix include entries, or one empty
// entry when the job has no matrix include.
func releaseMatrixEntries(job *yaml.Node) []map[string]string {
	inc := mapValue(mapValue(mapValue(job, "strategy"), "matrix"), "include")
	if inc == nil || inc.Kind != yaml.SequenceNode || len(inc.Content) == 0 {
		return []map[string]string{{}}
	}
	var out []map[string]string
	for _, e := range inc.Content {
		m := map[string]string{}
		if e.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(e.Content); i += 2 {
				m[e.Content[i].Value] = e.Content[i+1].Value
			}
		}
		out = append(out, m)
	}
	return out
}

// releaseResolve replaces each ${{ matrix.<key> }} the entry defines.
func releaseResolve(s string, entry map[string]string) string {
	return releaseMatrixRef.ReplaceAllStringFunc(s, func(ref string) string {
		if v, ok := entry[releaseMatrixRef.FindStringSubmatch(ref)[1]]; ok {
			return v
		}
		return ref
	})
}

// releasePermissionProblems lists what a permissions node grants beyond
// contents: write and packages: write.
func releasePermissionProblems(where string, perm *yaml.Node) []string {
	if perm == nil {
		return nil
	}
	if perm.Kind != yaml.MappingNode {
		return []string{fmt.Sprintf("%s: permissions %q is not the contents/packages mapping", where, perm.Value)}
	}
	var problems []string
	for i := 0; i+1 < len(perm.Content); i += 2 {
		k, v := perm.Content[i].Value, perm.Content[i+1].Value
		if !releaseAllowedPermissions[k] && v != "none" {
			problems = append(problems, fmt.Sprintf("%s: permission %s: %s exceeds contents: write and packages: write", where, k, v))
		}
	}
	return problems
}

// releaseWorkflowProblems lists every way release.yml, the SDK's package.json
// and the Makefile's actionlint gate fall short of issue #3466.
func releaseWorkflowProblems(workflow []byte, packageJSON []byte, makefile string) []string {
	var problems []string
	var doc yaml.Node
	if err := yaml.Unmarshal(workflow, &doc); err != nil || len(doc.Content) == 0 {
		return []string{fmt.Sprintf("release.yml does not parse: %v", err)}
	}
	root := doc.Content[0]

	// An alpha tag triggers the release.
	tagged := false
	for _, p := range scalarList(mapValue(mapValue(mapValue(root, "on"), "push"), "tags")) {
		if ok, _ := path.Match(p, releaseAlphaTag); ok {
			tagged = true
		}
	}
	if !tagged {
		problems = append(problems, fmt.Sprintf("no on.push.tags pattern matches %s", releaseAlphaTag))
	}

	env := mapValue(root, "env")
	if r := mapValue(env, "REGISTRY"); r == nil || r.Value != "ghcr.io" {
		problems = append(problems, "env.REGISTRY is not ghcr.io")
	}
	if n := mapValue(env, "IMAGE_NAMESPACE"); n == nil || n.Value != releaseImageNamespace {
		problems = append(problems, fmt.Sprintf("env.IMAGE_NAMESPACE is not %s, the repository's own package namespace", releaseImageNamespace))
	}

	if mapValue(root, "permissions") == nil {
		problems = append(problems, "release.yml sets no top-level permissions")
	}
	problems = append(problems, releasePermissionProblems("release.yml", mapValue(root, "permissions"))...)

	jobs := mapValue(root, "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return append(problems, "release.yml has no jobs")
	}
	var steps []releaseStep
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		name, job := jobs.Content[i].Value, jobs.Content[i+1]
		if mapValue(job, "environment") != nil {
			problems = append(problems, fmt.Sprintf("job %s has an environment: a release waits on no approval", name))
		}
		problems = append(problems, releasePermissionProblems("job "+name, mapValue(job, "permissions"))...)
		if u := mapValue(job, "uses"); u != nil && !strings.HasPrefix(u.Value, "./") && !releasePinned.MatchString(u.Value) {
			problems = append(problems, fmt.Sprintf("job %s uses %s, not pinned by commit SHA", name, u.Value))
		}
		list := mapValue(job, "steps")
		if list == nil || list.Kind != yaml.SequenceNode {
			continue
		}
		for _, entry := range releaseMatrixEntries(job) {
			for _, st := range list.Content {
				s := releaseStep{job: name, with: map[string]string{}}
				if u := mapValue(st, "uses"); u != nil {
					s.uses = u.Value
				}
				if r := mapValue(st, "run"); r != nil {
					s.run = r.Value
				}
				if id := mapValue(st, "id"); id != nil {
					s.id = id.Value
				}
				if w := mapValue(st, "with"); w != nil && w.Kind == yaml.MappingNode {
					for j := 0; j+1 < len(w.Content); j += 2 {
						s.with[w.Content[j].Value] = releaseResolve(w.Content[j+1].Value, entry)
					}
				}
				steps = append(steps, s)
			}
		}
	}

	// Every action is pinned by commit SHA.
	unpinned := map[string]bool{}
	for _, s := range steps {
		if s.uses != "" && !strings.HasPrefix(s.uses, "./") && !strings.HasPrefix(s.uses, "docker://") && !releasePinned.MatchString(s.uses) && !unpinned[s.uses] {
			unpinned[s.uses] = true
			problems = append(problems, fmt.Sprintf("job %s uses %s, not pinned by commit SHA", s.job, s.uses))
		}
	}

	// One step creates the release, as a pre-release on an alpha tag.
	prerelease := false
	assets := map[string]bool{}
	for _, s := range steps {
		if !strings.HasPrefix(s.uses, releaseAction+"@") {
			continue
		}
		if strings.Contains(s.with["prerelease"], "'alpha'") && s.with["draft"] != "true" {
			prerelease = true
		}
		for _, line := range strings.Split(s.with["files"], "\n") {
			if line = strings.TrimSpace(line); line != "" {
				assets[line] = true
			}
		}
	}
	if !prerelease {
		problems = append(problems, "no "+releaseAction+" step publishes an alpha tag as a (non-draft) pre-release")
	}
	for _, want := range releaseRequiredAssets {
		found := false
		for a := range assets {
			switch {
			case want.exactly:
				found = found || a == want.prefix
			case want.suffix != "":
				found = found || (strings.HasPrefix(a, want.prefix) && strings.HasSuffix(a, want.suffix))
			default:
				found = found || (strings.HasPrefix(a, want.prefix) && !strings.HasSuffix(a, ".sha256"))
			}
		}
		if !found {
			problems = append(problems, fmt.Sprintf("the release does not upload %s (%s...%s)", want.what, want.prefix, want.suffix))
		}
	}

	// The server and CLI images are pushed under the repository's namespace.
	metaImages := map[string][]string{} // job -> images of its metadata steps, per matrix entry
	for _, s := range steps {
		if strings.HasPrefix(s.uses, "docker/metadata-action@") && s.id == "meta" {
			metaImages[s.job] = append(metaImages[s.job], strings.TrimSpace(s.with["images"]))
		}
	}
	pushed := map[string]string{}
	pushIdx := map[string]int{}
	for _, s := range steps {
		if !strings.HasPrefix(s.uses, "docker/build-push-action@") || s.with["push"] != "true" {
			continue
		}
		i := pushIdx[s.job]
		pushIdx[s.job]++
		if s.with["tags"] != "${{ steps.meta.outputs.tags }}" || i >= len(metaImages[s.job]) {
			problems = append(problems, fmt.Sprintf("job %s pushes %s with tags other than its metadata step's", s.job, s.with["file"]))
			continue
		}
		pushed[s.with["file"]] = metaImages[s.job][i]
	}
	for file, image := range releaseRequiredImages {
		got, ok := pushed[file]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("no job pushes the %s image", file))
		case got != image:
			problems = append(problems, fmt.Sprintf("the %s image is pushed as %s, not %s under the repository's own namespace", file, got, image))
		}
	}

	// The SDK is packed, and the tarball checked before it is uploaded.
	var packs, verifies bool
	for _, s := range steps {
		packs = packs || strings.Contains(s.run, "npm pack")
		verifies = verifies || (strings.Contains(s.run, "tar -tzf") && strings.Contains(s.run, "openssl dgst -sha512"))
	}
	if !packs {
		problems = append(problems, "no step runs npm pack for the TypeScript SDK")
	}
	if !verifies {
		problems = append(problems, "no step checks the SDK tarball's file list and its sha512 integrity string")
	}
	var pkg struct {
		Files []string `json:"files"`
	}
	if err := json.Unmarshal(packageJSON, &pkg); err != nil {
		problems = append(problems, fmt.Sprintf("sdk/typescript/package.json does not parse: %v", err))
	} else if len(pkg.Files) != 1 || pkg.Files[0] != "dist" {
		problems = append(problems, fmt.Sprintf(`sdk/typescript/package.json "files" is %q, want ["dist"]: the tarball ships only the built dist output`, pkg.Files))
	}

	// release.yml is in the actionlint gate.
	linted := false
	for _, line := range strings.Split(makefile, "\n") {
		if strings.HasPrefix(line, "ACTIONLINT_FILES") && strings.Contains(line, ".github/workflows/release.yml") {
			linted = true
		}
	}
	if !linted {
		problems = append(problems, "the Makefile's ACTIONLINT_FILES leaves release.yml out of the actionlint gate")
	}
	return problems
}

func readReleaseInputs(t *testing.T) (string, string, string) {
	t.Helper()
	return readFile(t, releaseWorkflowPath), readFile(t, sdkPackageJSONPath), readFile(t, makefilePath)
}

// TestReleaseWorkflowPublishesTheAlphaPrerelease holds release.yml to issue
// #3466.
func TestReleaseWorkflowPublishesTheAlphaPrerelease(t *testing.T) {
	wf, pkg, mk := readReleaseInputs(t)
	for _, p := range releaseWorkflowProblems([]byte(wf), []byte(pkg), mk) {
		t.Error(p)
	}
}

// TestReleaseWorkflowProblemsCatchesEachGap breaks the real files one way at a
// time and checks the gate reports each break.
func TestReleaseWorkflowProblemsCatchesEachGap(t *testing.T) {
	wf, pkg, mk := readReleaseInputs(t)
	cases := []struct {
		name         string
		wf, pkg, mk  string
		wantFragment string
	}{
		{
			name:         "an approval environment",
			wf:           strings.Replace(wf, "  build-sdk:\n", "  build-sdk:\n    environment: release\n", 1),
			wantFragment: "has an environment",
		},
		{
			name:         "a wider token",
			wf:           strings.Replace(wf, "permissions:\n  contents: write\n", "permissions:\n  contents: write\n  id-token: write\n", 1),
			wantFragment: "id-token: write exceeds",
		},
		{
			name:         "write-all",
			wf:           strings.Replace(wf, "permissions:\n  contents: write\n  packages: write\n", "permissions: write-all\n", 1),
			wantFragment: "not the contents/packages mapping",
		},
		{
			name:         "an action pinned by tag",
			wf:           regexp.MustCompile(`docker/login-action@[0-9a-f]{40}`).ReplaceAllString(wf, "docker/login-action@v3"),
			wantFragment: "docker/login-action@v3, not pinned",
		},
		{
			name:         "images under another namespace",
			wf:           strings.Replace(wf, "IMAGE_NAMESPACE: ${{ github.repository }}", "IMAGE_NAMESPACE: someone-else", 1),
			wantFragment: "IMAGE_NAMESPACE is not",
		},
		{
			name:         "a draft release",
			wf:           strings.Replace(wf, "draft: false", "draft: true", 1),
			wantFragment: "pre-release",
		},
		{
			name:         "no SDK integrity asset",
			wf:           strings.Replace(wf, ".tgz.integrity\n", ".tgz.sig\n", 1),
			wantFragment: "npm integrity string",
		},
		{
			name:         "no npm pack",
			wf:           strings.ReplaceAll(wf, "npm pack", "npm publish"),
			wantFragment: "npm pack",
		},
		{
			name:         "the CLI image not pushed",
			wf:           strings.Replace(wf, "dockerfile: Dockerfile.cli", "dockerfile: Dockerfile.other", 1),
			wantFragment: "Dockerfile.cli image",
		},
		{
			name:         "package.json ships everything",
			pkg:          strings.Replace(pkg, `"files"`, `"unused"`, 1),
			wantFragment: `want ["dist"]`,
		},
		{
			name:         "release.yml out of actionlint",
			mk:           strings.Replace(mk, " .github/workflows/release.yml", "", 1),
			wantFragment: "actionlint gate",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, p, m := wf, pkg, mk
			if c.wf != "" {
				w = c.wf
			}
			if c.pkg != "" {
				p = c.pkg
			}
			if c.mk != "" {
				m = c.mk
			}
			if w == wf && p == pkg && m == mk {
				t.Fatal("the mutation changed nothing: the fixture text drifted from the real files")
			}
			problems := releaseWorkflowProblems([]byte(w), []byte(p), m)
			for _, got := range problems {
				if strings.Contains(got, c.wantFragment) {
					return
				}
			}
			t.Errorf("no problem mentions %q; got %q", c.wantFragment, problems)
		})
	}
}
