package buildgates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #3466: every alpha tag publishes one complete GitHub pre-release with no
// manual step: the binaries with their .sha256, the server and CLI images
// under this repository's own package namespace, and the TypeScript SDK
// tarball with its .sha256 and npm integrity string.

// releaseWorkflowPath is the release workflow, relative to the module root.
const releaseWorkflowPath = ".github/workflows/release.yml"

// releaseVersion is the version the asset names are templated on.
const releaseVersion = "${{ needs.create-release.outputs.version }}"

// releaseAllowedPermissions is the most a release run's token may hold.
var releaseAllowedPermissions = map[string]string{"contents": "write", "packages": "write"}

// pinnedAction is an action reference pinned to a full commit SHA.
var pinnedAction = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$`)

type releaseWorkflow struct {
	On struct {
		Push struct {
			Tags []string `yaml:"tags"`
		} `yaml:"push"`
	} `yaml:"on"`
	Permissions yaml.Node             `yaml:"permissions"`
	Jobs        map[string]releaseJob `yaml:"jobs"`
}

type releaseJob struct {
	Needs       yaml.Node         `yaml:"needs"`
	Environment yaml.Node         `yaml:"environment"`
	Permissions yaml.Node         `yaml:"permissions"`
	Outputs     map[string]string `yaml:"outputs"`
	Steps       []releaseStep     `yaml:"steps"`
}

type releaseStep struct {
	Name string            `yaml:"name"`
	ID   string            `yaml:"id"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

// needs lists the jobs a job waits for, whether written as one name or a list.
func (j releaseJob) needs() []string {
	switch j.Needs.Kind {
	case yaml.ScalarNode:
		return []string{j.Needs.Value}
	case yaml.SequenceNode:
		var out []string
		for _, n := range j.Needs.Content {
			out = append(out, n.Value)
		}
		return out
	}
	return nil
}

// permissionProblems lists what a permissions block grants beyond
// contents: write and packages: write. A string form (write-all, read-all)
// is refused: it names every scope.
func permissionProblems(where string, n yaml.Node) []string {
	switch n.Kind {
	case 0:
		return nil
	case yaml.MappingNode:
		var out []string
		for i := 0; i+1 < len(n.Content); i += 2 {
			scope, level := n.Content[i].Value, n.Content[i+1].Value
			allowed, ok := releaseAllowedPermissions[scope]
			if !ok && level != "none" {
				out = append(out, fmt.Sprintf("%s grants %s: %s, beyond contents: write and packages: write", where, scope, level))
			}
			if ok && level != allowed && level != "read" && level != "none" {
				out = append(out, fmt.Sprintf("%s grants %s: %s", where, scope, level))
			}
		}
		return out
	default:
		return []string{fmt.Sprintf("%s grants %q: a release run holds contents: write and packages: write only", where, n.Value)}
	}
}

// uploadedFiles lists every file a softprops/action-gh-release step uploads.
func uploadedFiles(wf releaseWorkflow) []string {
	var out []string
	for _, job := range wf.Jobs {
		for _, st := range job.Steps {
			if !strings.HasPrefix(st.Uses, "softprops/action-gh-release@") {
				continue
			}
			for _, f := range strings.Split(st.With["files"], "\n") {
				if f = strings.TrimSpace(f); f != "" {
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// hasAsset reports whether files holds an asset whose name starts with
// prefix, with or without the .sha256 beside it.
func hasAsset(files []string, prefix string, sum bool) bool {
	for _, f := range files {
		name := path.Base(f)
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".sha256") == sum {
			return true
		}
	}
	return false
}

// imageProblems lists what is wrong with how image (quicbaasd or quicbaas) is
// published: create-release must name it under this repository's own package
// namespace (from GITHUB_REPOSITORY), and a job must log in with the run's
// token and push the metadata step's tags of exactly that name.
func imageProblems(wf releaseWorkflow, output, image string) []string {
	var out []string
	create := wf.Jobs["create-release"]
	ref := "${{ needs.create-release.outputs." + output + " }}"
	stepOut, ok := create.Outputs[output]
	if !ok {
		return []string{fmt.Sprintf("create-release has no %s output naming the %s image", output, image)}
	}
	named := false
	for _, st := range create.Steps {
		if st.ID == "" || !strings.Contains(stepOut, "steps."+st.ID+".outputs.") {
			continue
		}
		if strings.Contains(st.Run, "${GITHUB_REPOSITORY}") && strings.Contains(st.Run, "/"+image+"\"") {
			named = true
		}
	}
	if !named {
		out = append(out, fmt.Sprintf("create-release's %s output is not %s under this repository's own package namespace (GITHUB_REPOSITORY)", output, image))
	}

	pushed := false
	for _, job := range wf.Jobs {
		meta, login, push := "", false, false
		for _, st := range job.Steps {
			switch {
			case strings.HasPrefix(st.Uses, "docker/metadata-action@") && st.With["images"] == ref:
				meta = st.ID
			case strings.HasPrefix(st.Uses, "docker/login-action@") && st.With["password"] == "${{ secrets.GITHUB_TOKEN }}":
				login = true
			case strings.HasPrefix(st.Uses, "docker/build-push-action@") && st.With["push"] == "true" &&
				meta != "" && st.With["tags"] == "${{ steps."+meta+".outputs.tags }}":
				push = true
			}
		}
		if meta != "" && login && push {
			pushed = true
		}
	}
	if !pushed {
		out = append(out, fmt.Sprintf("no job logs in with GITHUB_TOKEN and pushes the %s image named %s", image, ref))
	}
	return out
}

// releaseProblems lists every way release.yml falls short of #3466.
func releaseProblems(raw []byte) []string {
	var wf releaseWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return []string{fmt.Sprintf("parse %s: %v", releaseWorkflowPath, err)}
	}
	var out []string

	// An alpha tag starts the run.
	triggered := false
	for _, pat := range wf.On.Push.Tags {
		if ok, err := path.Match(pat, "v0.16.3-alpha"); err == nil && ok {
			triggered = true
		}
	}
	if !triggered {
		out = append(out, "no push.tags pattern matches an alpha tag such as v0.16.3-alpha")
	}

	// No more than contents: write and packages: write, and no approval gate.
	if wf.Permissions.Kind == 0 {
		out = append(out, "the workflow sets no permissions: the token would hold the repository default")
	}
	out = append(out, permissionProblems("the workflow", wf.Permissions)...)
	names := make([]string, 0, len(wf.Jobs))
	for name := range wf.Jobs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		job := wf.Jobs[name]
		out = append(out, permissionProblems("job "+name, job.Permissions)...)
		if job.Environment.Kind != 0 {
			out = append(out, fmt.Sprintf("job %s waits on environment %q: a release takes no manual approval", name, job.Environment.Value))
		}
		for _, st := range job.Steps {
			if st.Uses == "" || strings.HasPrefix(st.Uses, "./") {
				continue
			}
			if !pinnedAction.MatchString(st.Uses) {
				out = append(out, fmt.Sprintf("job %s step %q uses %s, not pinned by commit SHA", name, st.Name, st.Uses))
			}
		}
	}

	// A pre-release, published at once.
	create, ok := wf.Jobs["create-release"]
	if !ok {
		return append(out, "no create-release job")
	}
	prerelease := false
	for _, st := range create.Steps {
		if strings.HasPrefix(st.Uses, "softprops/action-gh-release@") {
			prerelease = strings.Contains(st.With["prerelease"], "'alpha'") && st.With["draft"] != "true"
		}
	}
	if !prerelease {
		out = append(out, "create-release does not publish an alpha tag as a non-draft pre-release")
	}

	// The binaries, each with its .sha256.
	files := uploadedFiles(wf)
	for _, bin := range []string{"quicbaasd", "quicbaas"} {
		for _, osName := range []string{"linux", "darwin"} {
			prefix := bin + "-" + releaseVersion + "-" + osName + "-"
			if !hasAsset(files, prefix, false) || !hasAsset(files, prefix, true) {
				out = append(out, fmt.Sprintf("the release does not upload %s<arch> with its .sha256", prefix))
			}
		}
	}

	// The images, in this repository's own package namespace.
	out = append(out, imageProblems(wf, "image_daemon", "quicbaasd")...)
	out = append(out, imageProblems(wf, "image_cli", "quicbaas")...)

	// The SDK tarball, checked, with its .sha256 and integrity string.
	sdk := "go-quicbaas-sdk-" + releaseVersion + ".tgz"
	for _, suffix := range []string{"", ".sha256", ".integrity"} {
		found := false
		for _, f := range files {
			found = found || path.Base(f) == sdk+suffix
		}
		if !found {
			out = append(out, fmt.Sprintf("the release does not upload %s", sdk+suffix))
		}
	}
	sdkJob := ""
	for _, name := range names {
		for _, st := range wf.Jobs[name].Steps {
			if strings.Contains(st.Run, "scripts/sdk-pack.sh pack ") {
				sdkJob = name
			}
		}
	}
	if sdkJob == "" {
		out = append(out, "no job packs the SDK with scripts/sdk-pack.sh pack, which refuses a tarball beyond dist/ or with a mismatched integrity")
	} else {
		checksums := false
		for _, n := range wf.Jobs["create-checksums"].needs() {
			checksums = checksums || n == sdkJob
		}
		if !checksums {
			out = append(out, fmt.Sprintf("create-checksums does not wait for %s: checksums.txt would miss the SDK", sdkJob))
		}
	}
	return out
}

func readRelease(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, releaseWorkflowPath))
	if err != nil {
		t.Fatalf("read %s: %v", releaseWorkflowPath, err)
	}
	return raw
}

func TestReleasePublishesACompletePreRelease(t *testing.T) {
	for _, p := range releaseProblems(readRelease(t)) {
		t.Error(p)
	}
}

// TestReleaseProblemsCatchesEachGap breaks the real workflow one way at a time
// and asserts the gate names the break.
func TestReleaseProblemsCatchesEachGap(t *testing.T) {
	raw := string(readRelease(t))
	if len(releaseProblems([]byte(raw))) != 0 {
		t.Fatal("release.yml must pass before it is broken")
	}
	cases := []struct {
		name, old, new, want string
	}{
		{"an approval environment", "    name: Package TypeScript SDK\n", "    name: Package TypeScript SDK\n    environment: release\n", "manual approval"},
		{"a broader workflow permission", "  packages: write\n", "  packages: write\n  id-token: write\n", "grants id-token"},
		{"write-all on a job", "    name: Package TypeScript SDK\n", "    name: Package TypeScript SDK\n    permissions: write-all\n", "write-all"},
		{"no permissions", "permissions:\n  contents: write\n  packages: write\n", "", "sets no permissions"},
		{"an action pinned by tag", "actions/setup-node@249970729cb0ef3589644e2896645e5dc5ba9c38", "actions/setup-node@v6", "not pinned by commit SHA"},
		{"a draft release", "draft: false", "draft: true", "pre-release"},
		{"no alpha tag trigger", "      - 'v*'\n", "      - 'release-*'\n", "alpha tag"},
		{"a binary checksum dropped", "-linux-${{ matrix.arch }}${{ matrix.variant == 'fips' && '-fips' || '' }}.sha256\n", "-linux-${{ matrix.arch }}${{ matrix.variant == 'fips' && '-fips' || '' }}.sum\n", "with its .sha256"},
		{"an image outside the namespace", `"${REGISTRY}" "${GITHUB_REPOSITORY}"`, `"${REGISTRY}" "someone-else"`, "own package namespace"},
		{"an image never pushed", "          push: true\n", "          push: false\n", "pushes the quicbaasd image"},
		{"no SDK integrity", ".tgz.integrity\n", ".tgz.sha512\n", ".tgz.integrity"},
		{"an unchecked SDK pack", "./scripts/sdk-pack.sh pack ", "npm pack ", "scripts/sdk-pack.sh pack"},
		{"checksums before the SDK", "build-darwin-binaries, package-sdk]\n", "build-darwin-binaries]\n", "checksums.txt would miss the SDK"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(raw, tc.old) {
				t.Fatalf("release.yml no longer holds %q", tc.old)
			}
			broken := strings.ReplaceAll(raw, tc.old, tc.new)
			problems := releaseProblems([]byte(broken))
			if !strings.Contains(strings.Join(problems, "\n"), tc.want) {
				t.Fatalf("problems = %q, want one naming %q", problems, tc.want)
			}
		})
	}
}

// TestActionlintGateHoldsRelease pins release.yml in the actionlint gate.
func TestActionlintGateHoldsRelease(t *testing.T) {
	mk, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(mk), "\n") {
		if strings.HasPrefix(line, "ACTIONLINT_FILES ?=") {
			if !strings.Contains(line, releaseWorkflowPath) {
				t.Fatalf("%q leaves %s out of the actionlint gate", line, releaseWorkflowPath)
			}
			return
		}
	}
	t.Fatal("the Makefile sets no ACTIONLINT_FILES")
}

// TestSDKPackageShipsOnlyDist pins the files field that keeps sources and
// tests out of the packed SDK.
func TestSDKPackageShipsOnlyDist(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot, "sdk/typescript/package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Files []string `yaml:"files"`
	}
	if err := yaml.Unmarshal(raw, &pkg); err != nil {
		t.Fatalf("parse package.json: %v", err)
	}
	if len(pkg.Files) != 1 || pkg.Files[0] != "dist" {
		t.Fatalf(`package.json files = %q, want ["dist"]`, pkg.Files)
	}
}

// sdkTarball builds a gzipped npm-style tarball of entries (name to content).
func sdkTarball(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		body := entries[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func npmIntegrity(b []byte) string {
	sum := sha512.Sum512(b)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

// TestSDKPackVerifyRefusesABadTarball drives sdk-pack.sh verify, the check the
// release runs on the packed SDK before it uploads it.
func TestSDKPackVerifyRefusesABadTarball(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH: sdk-pack.sh computes the integrity string with it")
	}
	good := map[string]string{
		"package/package.json":     `{"name":"@quicbaas/sdk"}`,
		"package/dist/index.js":    "export {};\n",
		"package/dist/index.d.ts":  "export {};\n",
		"package/dist/rest.js.map": "{}\n",
	}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range good {
			m[k] = v
		}
		for k, v := range extra {
			if v == "" {
				delete(m, k)
			} else {
				m[k] = v
			}
		}
		return m
	}
	cases := []struct {
		name      string
		entries   map[string]string
		integrity func(tgz []byte) string
		want      string // empty: verify passes
	}{
		{"only dist and package.json", good, npmIntegrity, ""},
		{"a source file", with(map[string]string{"package/src/index.ts": "x"}), npmIntegrity, "outside the built dist output"},
		{"a test file", with(map[string]string{"package/test/rest.test.ts": "x"}), npmIntegrity, "outside the built dist output"},
		{"a path out of dist", with(map[string]string{"package/dist/../secret": "x"}), npmIntegrity, "leaves dist"},
		{"no dist", map[string]string{"package/package.json": "{}"}, npmIntegrity, "no built dist output"},
		{"a mismatched integrity", good, func([]byte) string { return npmIntegrity([]byte("other")) }, "integrity is"},
		{"no integrity", good, func([]byte) string { return "" }, "no integrity string"},
	}
	dir := t.TempDir()
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tgz := sdkTarball(t, tc.entries)
			file := filepath.Join(dir, fmt.Sprintf("sdk-%d.tgz", i))
			if err := os.WriteFile(file, tgz, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts/sdk-pack.sh"), "verify", file, tc.integrity(tgz))
			outb, err := cmd.CombinedOutput()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("verify refused a good tarball: %v\n%s", err, outb)
				}
				return
			}
			if err == nil {
				t.Fatalf("verify passed, want a refusal naming %q\n%s", tc.want, outb)
			}
			if !strings.Contains(string(outb), tc.want) {
				t.Fatalf("verify said %q, want %q", outb, tc.want)
			}
		})
	}
}
