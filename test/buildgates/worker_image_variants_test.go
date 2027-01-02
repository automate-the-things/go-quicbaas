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
	"archive/tar"
	"bytes"
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// variantsWorkflowPath is the workflow that builds, scans and publishes the
// worker image variants (#2700).
var variantsWorkflowPath = filepath.Join(workflowsDir, "worker-image-variants.yml")

// variantSteps are the variant job's steps the publish-path test selects; the
// harness runs them in the workflow's YAML order, and checkVariantStepOrder
// fails unless every gate precedes the push. A renamed or removed step fails the test, so no gate can drop
// out of the path unnoticed.
var variantSteps = []string{
	"Is this variant tag already published?",
	"Build the variant",
	"Scan the image for secrets",
	"Scan every layer tarball for secrets",
	"Scan the image for vulnerabilities",
	"Push and check the digest resolves",
	"Move current to this variant",
}

// variantNotPublishedIf is the `if:` of every step that builds, scans or
// pushes: they run only when the existence check found no published tag.
const variantNotPublishedIf = "${{ steps.existing.outputs.exists != 'true' }}"

const (
	variantRepo           = "ghcr.io/owner/quicbaas-software-factory-worker-go-xkms"
	variantTag            = "base-0123456789ab"
	variantPkgPath        = "/users/owner/packages/container/quicbaas-software-factory-worker-go-xkms"
	variantPushedDigest   = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	variantExistingDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	variantBaseDigest     = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// fakeVariantDocker stands in for docker: the variant tag's lookup answers
// per FAKE_TAG until a push succeeded, then names the pushed digest (or a
// bad one under FAKE_RESOLVE=bad); `current` names what imagetools create
// last set; save copies the image tarball the test prepared. The base's
// `current` names the digest in the state file base-current, is not found
// without that file, gives an empty answer when the file says empty, and fails
// with the text of FAKE_BASE_ERR when that is set. Every call is logged with
// all its arguments.
const fakeVariantDocker = `#!/usr/bin/env bash
set -eu
echo "docker $*" >> "$FAKE_LOG"
st="$FAKE_STATE"
case "$1" in
  build) exit 0 ;;
  push)
    if [ "${FAKE_PUSH:-}" = fail ]; then echo "push failed" >&2; exit 1; fi
    touch "$st/pushed"; exit 0 ;;
  save)
    out=""
    while [ $# -gt 0 ]; do if [ "$1" = -o ]; then out="$2"; fi; shift; done
    cp "$FAKE_IMAGE_TAR" "$out"; exit 0 ;;
  buildx) ;;
  *) echo "fake docker: unexpected $*" >&2; exit 2 ;;
esac
[ "$2" = imagetools ] || { echo "fake docker: unexpected $*" >&2; exit 2; }
case "$3" in
  create)
    for a in "$@"; do case "$a" in *@sha256:*) printf '%s' "${a#*@}" > "$st/current" ;; esac; done
    exit 0 ;;
  inspect) ref="$4" ;;
  *) echo "fake docker: unexpected $*" >&2; exit 2 ;;
esac
case "$ref" in
  */quicbaas-software-factory-worker:current)
    if [ -n "${FAKE_BASE_ERR:-}" ]; then echo "$FAKE_BASE_ERR" >&2; exit 1; fi
    [ -f "$st/base-current" ] || { echo "ERROR: $ref: not found" >&2; exit 1; }
    named="$(cat "$st/base-current")"
    if [ "$named" = empty ]; then exit 0; fi
    printf '{"digest":"%s"}\n' "$named" ;;
  *:current)
    [ -f "$st/current" ] || { echo "manifest unknown" >&2; exit 1; }
    printf '{"digest":"%s"}\n' "$(cat "$st/current")" ;;
  *)
    if [ -f "$st/pushed" ]; then
      if [ "${FAKE_RESOLVE:-}" = bad ]; then echo '{"digest":"null"}'; else printf '{"digest":"%s"}\n' "$FAKE_PUSHED_DIGEST"; fi
    else
      case "$FAKE_TAG" in
        present) printf '{"digest":"%s"}\n' "$FAKE_EXISTING_DIGEST" ;;
        absent) echo "ERROR: manifest unknown" >&2; exit 1 ;;
        denied) echo "denied: denied" >&2; exit 1 ;;
        *) echo "connection reset" >&2; exit 1 ;;
      esac
    fi ;;
esac
`

// fakeVariantTrivy stands in for trivy: FAKE_TRIVY=secret or vuln fails that
// image scan, and FAKE_TRIVY=layer makes the layer scan report a finding the
// real check-secret-findings.sh does not allow. The layer scan logs each file
// it is given and fails when a folder or a file cannot be read, as trivy fs
// fails on a walk error.
const fakeVariantTrivy = `#!/usr/bin/env bash
set -eu
echo "trivy $*" >> "$FAKE_LOG"
case "$1" in
  image)
    case " $* " in
      *" --scanners secret "*) if [ "${FAKE_TRIVY:-}" = secret ]; then echo "secret found" >&2; exit 1; fi ;;
      *" --scanners vuln "*) if [ "${FAKE_TRIVY:-}" = vuln ]; then echo "HIGH vulnerability" >&2; exit 1; fi ;;
      *) echo "fake trivy: unexpected $*" >&2; exit 2 ;;
    esac
    exit 0 ;;
  fs)
    out=""
    dir="${!#}"
    (cd "$dir" && find . -type f | sort | while IFS= read -r f; do echo "layer-file $f"; done) >> "$FAKE_LOG"
    if ! (cd "$dir" && find . -type f -exec cat {} + > /dev/null); then
      echo "fake trivy: cannot read every file under $dir" >&2; exit 3
    fi
    while [ $# -gt 0 ]; do if [ "$1" = --output ]; then out="$2"; fi; shift; done
    if [ "${FAKE_TRIVY:-}" = layer ]; then
      printf '%s\n' '{"SchemaVersion":2,"Results":[{"Target":"1/leak.txt","Secrets":[{"RuleID":"aws-access-key-id"}]}]}' > "$out"
    else
      printf '%s\n' '{"SchemaVersion":2,"Results":[]}' > "$out"
    fi
    exit 0 ;;
esac
echo "fake trivy: unexpected $*" >&2; exit 2
`

// fakeVariantGh stands in for gh: FAKE_GH is the packages API's answer, and
// run download writes FAKE_ARTIFACT as the digest artifact, or fails as gh does
// when the run has no such artifact.
const fakeVariantGh = `#!/usr/bin/env bash
echo "gh $*" >> "$FAKE_LOG"
if [ "$1 ${2:-}" = "run download" ]; then
  out=""
  while [ $# -gt 0 ]; do if [ "$1" = --dir ]; then out="$2"; fi; shift; done
  if [ -z "${FAKE_ARTIFACT:-}" ]; then echo "no artifact matches any of the names" >&2; exit 1; fi
  mkdir -p "$out"
  printf '%s\n' "$FAKE_ARTIFACT" > "$out/worker-image-digest.txt"
  exit 0
fi
case "${FAKE_GH:-}" in
  404) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;;
  200) exit 0 ;;
  *) echo "gh: Forbidden (HTTP 403)" >&2; exit 1 ;;
esac
`

type variantStepDef struct {
	name, ifExpr, run string
	env               map[string]string
}

// variantJobSteps walks the variant job's steps in YAML order. all is every
// step's name in that order ("" for an unnamed step); defs is the steps named
// in variantSteps, in that same YAML order, with their env, `if:` and run
// body. A variantSteps name that is missing or appears twice fails the test.
func variantJobSteps(t *testing.T) (all []string, defs []variantStepDef) {
	t.Helper()
	steps := mapValue(ciJobNode([]byte(readFile(t, variantsWorkflowPath)), "variant"), "steps")
	if steps == nil {
		t.Fatalf("%s has no variant job with steps", variantsWorkflowPath)
	}
	want := map[string]bool{}
	for _, name := range variantSteps {
		want[name] = true
	}
	seen := map[string]bool{}
	for _, s := range steps.Content {
		name := ""
		if n := mapValue(s, "name"); n != nil {
			name = n.Value
		}
		all = append(all, name)
		if !want[name] {
			continue
		}
		if seen[name] {
			t.Fatalf("%s's variant job has step %q twice", variantsWorkflowPath, name)
		}
		seen[name] = true
		env := map[string]string{}
		if e := mapValue(s, "env"); e != nil {
			for i := 0; i+1 < len(e.Content); i += 2 {
				env[e.Content[i].Value] = e.Content[i+1].Value
			}
		}
		ifExpr := ""
		if i := mapValue(s, "if"); i != nil {
			ifExpr = i.Value
		}
		r := mapValue(s, "run")
		if r == nil || r.Value == "" {
			t.Fatalf("step %q has no run body", name)
		}
		defs = append(defs, variantStepDef{name: name, ifExpr: ifExpr, run: r.Value, env: env})
	}
	for _, name := range variantSteps {
		if !seen[name] {
			t.Fatalf("%s's variant job has no step %q", variantsWorkflowPath, name)
		}
	}
	return all, defs
}

// checkVariantStepOrder returns an error unless every gate that must pass
// before publishing (the existence check, the build, both secret scans and
// the vulnerability scan) comes before the push step, and the push comes
// before current moves. names is the variant job's step names in YAML order.
func checkVariantStepOrder(names []string) error {
	pos := map[string]int{}
	for i, n := range names {
		if _, dup := pos[n]; dup && n != "" {
			return fmt.Errorf("step %q appears twice", n)
		}
		pos[n] = i
	}
	push, move := variantSteps[5], variantSteps[6]
	for _, n := range []string{push, move} {
		if _, ok := pos[n]; !ok {
			return fmt.Errorf("no step %q", n)
		}
	}
	for _, gate := range variantSteps[:5] {
		p, ok := pos[gate]
		if !ok {
			return fmt.Errorf("no step %q", gate)
		}
		if p > pos[push] {
			return fmt.Errorf("step %q runs after %q: a failing gate would not stop the push", gate, push)
		}
	}
	if pos[move] < pos[push] {
		return fmt.Errorf("step %q runs before %q", move, push)
	}
	return nil
}

// variantImageTar builds the tarball the fake `docker save` writes: a
// manifest, a config and one layer holding a harmless file. With folderModes
// two more layers follow, whose folders have the modes 0644 and 0555.
func variantImageTar(t *testing.T, folderModes bool) []byte {
	t.Helper()
	type entry struct {
		name string // a folder when it ends in a slash
		mode int64
		body string
	}
	pack := func(entries ...entry) string {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		for _, e := range entries {
			h := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
			if strings.HasSuffix(e.name, "/") {
				h.Typeflag = tar.TypeDir
			}
			if err := w.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	manifest := `[{"Config":"c.json","Layers":["l1.tar"]}]`
	layers := []entry{{"l1.tar", 0o644, pack(entry{"hello.txt", 0o644, "hello\n"})}}
	if folderModes {
		manifest = `[{"Config":"c.json","Layers":["l1.tar","l2.tar","l3.tar"]}]`
		layers = append(layers,
			entry{"l2.tar", 0o644, pack(
				entry{"etc/", 0o755, ""}, entry{"etc/claude-code/", 0o644, ""}, entry{"etc/claude-code/managed", 0o644, "two\n"})},
			entry{"l3.tar", 0o644, pack(
				entry{"etc/", 0o755, ""}, entry{"etc/quicbaas/", 0o755, ""}, entry{"etc/quicbaas/hooks/", 0o555, ""}, entry{"etc/quicbaas/hooks/hook", 0o644, "three\n"})},
		)
	}
	return []byte(pack(append([]entry{{"manifest.json", 0o644, manifest}, {"c.json", 0o644, `{}`}}, layers...)...))
}

// cleanWritable gives the owner back full access to every folder under dir
// when the test ends, before t.TempDir removes dir: folders a failed step left
// behind would otherwise add a removal error to the step's own failure. Call it
// after t.TempDir.
func cleanWritable(t *testing.T, dir string) {
	t.Helper()
	t.Cleanup(func() {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return os.Chmod(p, 0o700)
			}
			return nil
		})
		if err != nil {
			t.Errorf("make %s writable again: %v", dir, err)
		}
	})
}

type variantCase struct {
	name                                  string
	tag, gh, trivy, push, resolve         string
	baseCurrent, baseErr                  string // the base's `current`: what it names (empty: the run's base digest), or its lookup error
	folderModes                           bool
	wantPass, wantBuild, wantPush         bool
	wantFailStep, wantGhPath, wantCurrent string
	wantNote                              string // why `current` did not move
}

type variantResult struct {
	failedStep string
	layersLeft bool // the layer scan's work folder is still there after the job
	log        []string
	output     string
}

// runVariantJob runs the variant job's steps in order with the fakes first
// on PATH, skipping the build, scan and push steps when the tag exists and
// stopping at the first step that fails, as the runner does.
func runVariantJob(t *testing.T, c variantCase) variantResult {
	t.Helper()
	for _, tool := range []string{"bash", "jq", "tar", "grep"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("the variant workflow's scripts need %s: %v", tool, err)
		}
	}
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	all, defs := variantJobSteps(t)
	if err := checkVariantStepOrder(all); err != nil {
		t.Fatalf("%s: %v", variantsWorkflowPath, err)
	}
	dir := t.TempDir()
	bin, state, tmp, runner := filepath.Join(dir, "bin"), filepath.Join(dir, "state"), filepath.Join(dir, "tmp"), filepath.Join(dir, "runner")
	for _, d := range []string{bin, state, tmp, runner} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cleanWritable(t, runner)
	write := func(path string, body []byte, mode os.FileMode) {
		if err := os.WriteFile(path, body, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "docker"), []byte(fakeVariantDocker), 0o755)
	write(filepath.Join(bin, "trivy"), []byte(fakeVariantTrivy), 0o755)
	write(filepath.Join(bin, "gh"), []byte(fakeVariantGh), 0o755)
	imageTar, logPath, summary := filepath.Join(dir, "image.tar"), filepath.Join(dir, "calls.log"), filepath.Join(dir, "summary.md")
	write(imageTar, variantImageTar(t, c.folderModes), 0o644)
	write(logPath, nil, 0o644)
	write(summary, nil, 0o644)
	write(filepath.Join(state, "base-current"), []byte(cmp.Or(c.baseCurrent, variantBaseDigest)), 0o644)

	outputs := map[string]map[string]string{}
	exprs := map[string]func() string{
		"${{ steps.resolve.outputs.repo }}":                                  func() string { return variantRepo },
		"${{ steps.resolve.outputs.tag }}":                                   func() string { return variantTag },
		"${{ steps.resolve.outputs.df }}":                                    func() string { return "deployments/agents/software-factory-worker/variants/go-xkms.Dockerfile" },
		"${{ steps.resolve.outputs.base }}":                                  func() string { return "ghcr.io/owner/quicbaas-software-factory-worker@" + variantBaseDigest },
		"${{ steps.resolve.outputs.repo }}:${{ steps.resolve.outputs.tag }}": func() string { return variantRepo + ":" + variantTag },
		"${{ secrets.GITHUB_TOKEN }}":                                        func() string { return "fake-token" },
		"${{ github.event.repository.owner.type }}":                          func() string { return "User" },
		"${{ steps.push.outputs.digest || steps.existing.outputs.digest }}": func() string {
			if d := outputs["push"]["digest"]; d != "" {
				return d
			}
			return outputs["existing"]["digest"]
		},
	}
	ids := map[string]string{"Is this variant tag already published?": "existing", "Push and check the digest resolves": "push"}

	res := variantResult{}
	var out strings.Builder
	for i, d := range defs {
		switch d.ifExpr {
		case "":
		case variantNotPublishedIf:
			if outputs["existing"]["exists"] == "true" {
				continue
			}
		default:
			t.Fatalf("step %q has `if: %s`, which the test does not model", d.name, d.ifExpr)
		}
		script, ghOut := filepath.Join(dir, "step.sh"), filepath.Join(dir, "output-"+string(rune('a'+i)))
		write(script, []byte(d.run), 0o644)
		write(ghOut, nil, 0o644)
		env := []string{
			"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"HOME=" + dir,
			"TMPDIR=" + tmp,
			"RUNNER_TEMP=" + runner,
			"GITHUB_OUTPUT=" + ghOut,
			"GITHUB_STEP_SUMMARY=" + summary,
			"GITHUB_REPOSITORY_OWNER=owner",
			"FAKE_LOG=" + logPath,
			"FAKE_STATE=" + state,
			"FAKE_IMAGE_TAR=" + imageTar,
			"FAKE_PUSHED_DIGEST=" + variantPushedDigest,
			"FAKE_EXISTING_DIGEST=" + variantExistingDigest,
			"FAKE_TAG=" + c.tag,
			"FAKE_GH=" + c.gh,
			"FAKE_TRIVY=" + c.trivy,
			"FAKE_PUSH=" + c.push,
			"FAKE_RESOLVE=" + c.resolve,
			"FAKE_BASE_ERR=" + c.baseErr,
			"BASE_DIGEST=" + variantBaseDigest,
		}
		for k, v := range d.env {
			f, ok := exprs[v]
			if !ok {
				t.Fatalf("step %q sets %s from %q, which the test does not model", d.name, k, v)
			}
			env = append(env, k+"="+f())
		}
		cmd := exec.Command("bash", "-e", script)
		cmd.Dir = root
		cmd.Env = env
		b, err := cmd.CombinedOutput()
		out.WriteString("== " + d.name + "\n" + string(b))
		o := map[string]string{}
		if raw, rerr := os.ReadFile(ghOut); rerr == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				if k, v, ok := strings.Cut(line, "="); ok {
					o[k] = v
				}
			}
		}
		if id := ids[d.name]; id != "" {
			outputs[id] = o
		}
		if err != nil {
			res.failedStep = d.name
			break
		}
	}
	res.output = out.String()
	if _, err := os.Lstat(filepath.Join(runner, "image-layers")); !os.IsNotExist(err) {
		res.layersLeft = true
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line != "" {
			res.log = append(res.log, line)
		}
	}
	return res
}

// TestWorkerImageVariantsPublishPath runs the variant job's own scripts with
// fake docker, trivy and gh, and proves that only a confirmed absent tag (a
// not-found answer, or a denial the packages API confirms with a 404) is
// built, that every failed scan, push or digest check stops the job before a
// push or before `current` moves, and that an existing tag is never pushed
// again. The base's `current` is read right before the variant's `current`
// moves: when it names another digest or does not exist, the variant is built,
// scanned and pushed and `current` does not move, and when it cannot be read the
// job fails.
func TestWorkerImageVariantsPublishPath(t *testing.T) {
	cases := []variantCase{
		{name: "new tag", tag: "absent", wantPass: true, wantBuild: true, wantPush: true, wantCurrent: variantPushedDigest},
		{name: "new tag, layer folders of mode 0644 and 0555", tag: "absent", folderModes: true, wantPass: true, wantBuild: true, wantPush: true, wantCurrent: variantPushedDigest},
		{name: "existing tag", tag: "present", wantPass: true, wantCurrent: variantExistingDigest},
		{name: "new tag, base not promoted", tag: "absent", baseCurrent: variantOtherDigest, wantPass: true, wantBuild: true, wantPush: true, wantNote: "names " + variantOtherDigest},
		{name: "existing tag, base not promoted", tag: "present", baseCurrent: variantOtherDigest, wantPass: true, wantNote: "names " + variantOtherDigest},
		{name: "new tag, base current not found", tag: "absent", baseErr: "ERROR: current: not found", wantPass: true, wantBuild: true, wantPush: true, wantNote: "does not exist"},
		{name: "existing tag, base current manifest unknown", tag: "present", baseErr: "MANIFEST UNKNOWN", wantPass: true, wantNote: "does not exist"},
		{name: "existing tag, base current name unknown", tag: "present", baseErr: "name unknown", wantPass: true, wantNote: "does not exist"},
		{name: "new tag, base current lookup error", tag: "absent", baseErr: "connection reset", wantBuild: true, wantPush: true, wantFailStep: variantSteps[6]},
		{name: "existing tag, base current lookup error", tag: "present", baseErr: "connection reset", wantFailStep: variantSteps[6]},
		{name: "existing tag, base current denied", tag: "present", baseErr: "denied: denied", wantFailStep: variantSteps[6]},
		{name: "existing tag, base current denied or not found", tag: "present", baseErr: "denied: not found", wantFailStep: variantSteps[6]},
		{name: "existing tag, base current names no digest", tag: "present", baseCurrent: "null", wantFailStep: variantSteps[6]},
		{name: "existing tag, base current names a short digest", tag: "present", baseCurrent: "sha256:0123", wantFailStep: variantSteps[6]},
		{name: "existing tag, base current empty answer", tag: "present", baseCurrent: "empty", wantFailStep: variantSteps[6]},
		{name: "denied, package 404", tag: "denied", gh: "404", wantPass: true, wantBuild: true, wantPush: true, wantGhPath: variantPkgPath, wantCurrent: variantPushedDigest},
		{name: "denied, package exists", tag: "denied", gh: "200", wantFailStep: variantSteps[0], wantGhPath: variantPkgPath},
		{name: "denied, packages API 403", tag: "denied", gh: "403", wantFailStep: variantSteps[0], wantGhPath: variantPkgPath},
		{name: "other lookup error", tag: "other", wantFailStep: variantSteps[0]},
		{name: "image secret scan fails", tag: "absent", trivy: "secret", wantBuild: true, wantFailStep: variantSteps[2]},
		{name: "layer secret scan fails", tag: "absent", trivy: "layer", wantBuild: true, wantFailStep: variantSteps[3]},
		{name: "vulnerability scan fails", tag: "absent", trivy: "vuln", wantBuild: true, wantFailStep: variantSteps[4]},
		{name: "push fails", tag: "absent", push: "fail", wantBuild: true, wantPush: true, wantFailStep: variantSteps[5]},
		{name: "pushed digest does not resolve", tag: "absent", resolve: "bad", wantBuild: true, wantPush: true, wantFailStep: variantSteps[5]},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := runVariantJob(t, c)
			if c.wantPass != (r.failedStep == "") || (!c.wantPass && r.failedStep != c.wantFailStep) {
				t.Fatalf("job failed at step %q, want failure at %q (pass=%v)\n%s", r.failedStep, c.wantFailStep, c.wantPass, r.output)
			}
			if r.layersLeft {
				t.Errorf("$RUNNER_TEMP/image-layers is still there after the job\n%s", r.output)
			}
			if c.folderModes {
				for _, want := range []string{"./1/hello.txt", "./2/etc/claude-code/managed", "./3/etc/quicbaas/hooks/hook", "./config/config.json"} {
					if !slices.Contains(r.log, "layer-file "+want) {
						t.Errorf("trivy was not given %s; the log is:\n%s", want, strings.Join(r.log, "\n"))
					}
				}
			}
			var builds, pushes, creates, ghCalls []string
			for _, line := range r.log {
				switch {
				case strings.HasPrefix(line, "docker build "):
					builds = append(builds, line)
				case strings.HasPrefix(line, "docker push "):
					pushes = append(pushes, line)
				case strings.HasPrefix(line, "docker buildx imagetools create "):
					creates = append(creates, line)
				case strings.HasPrefix(line, "gh "):
					ghCalls = append(ghCalls, line)
				}
			}
			if (len(builds) > 0) != c.wantBuild {
				t.Errorf("builds %q, want build=%v\n%s", builds, c.wantBuild, r.output)
			}
			if c.wantPush {
				if len(pushes) != 1 || pushes[0] != "docker push "+variantRepo+":"+variantTag {
					t.Errorf("pushes %q, want one push of %s:%s", pushes, variantRepo, variantTag)
				}
			} else if len(pushes) != 0 {
				t.Errorf("pushes %q, want none\n%s", pushes, r.output)
			}
			if c.wantCurrent != "" {
				want := "docker buildx imagetools create --prefer-index=false --tag " + variantRepo + ":current " + variantRepo + "@" + c.wantCurrent
				if len(creates) != 1 || creates[0] != want {
					t.Errorf("current moves %q, want one: %s\n%s", creates, want, r.output)
				}
				read := "docker buildx imagetools inspect " + variantBaseRepo + ":current "
				if i := slices.Index(r.log, want); i > 0 && !strings.HasPrefix(r.log[i-1], read) {
					t.Errorf("the call before current moves is %q, want the lookup of the base's current", r.log[i-1])
				}
			} else if len(creates) != 0 {
				t.Errorf("current moved %q, want no move\n%s", creates, r.output)
			}
			if c.wantNote != "" && !strings.Contains(r.output, variantRepo+":current does not move: "+variantBaseRepo+":current "+c.wantNote) {
				t.Errorf("no line says that current does not move because the base's current %s\n%s", c.wantNote, r.output)
			}
			if c.wantGhPath != "" {
				want := "gh api " + c.wantGhPath + " --silent"
				if len(ghCalls) != 1 || ghCalls[0] != want {
					t.Errorf("gh calls %q, want one: %s", ghCalls, want)
				}
			} else if len(ghCalls) != 0 {
				t.Errorf("gh calls %q, want none", ghCalls)
			}
		})
	}
}

const (
	variantBaseRepo    = "ghcr.io/owner/quicbaas-software-factory-worker"
	variantOtherDigest = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
	baseDigestStep     = "Resolve the base digest"
	variantResolveStep = "Resolve the base digest and the variant tag"
)

// variantWorkflowRun is one run of the workflow: the base job's digest step and
// the steps of matrix entries share the fakes and the state folder, whose files
// base-current and current are what the `current` of the base and of the variant
// name. exprs also holds the outputs of the steps that ran.
type variantWorkflowRun struct {
	dir   string
	env   []string
	exprs map[string]string
}

// newVariantWorkflowRun prepares a run for event (workflow_run or
// workflow_dispatch). artifact is the first line of the digest artifact of the
// worker-image run, empty for none; current is the digest the base's `current`
// names, empty when its lookup fails.
func newVariantWorkflowRun(t *testing.T, event, input, artifact, current string) *variantWorkflowRun {
	t.Helper()
	w := &variantWorkflowRun{dir: t.TempDir()}
	for _, d := range []string{"bin", "state", "runner", "tmp"} {
		if err := os.Mkdir(filepath.Join(w.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"docker": fakeVariantDocker, "gh": fakeVariantGh} {
		if err := os.WriteFile(filepath.Join(w.dir, "bin", name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(w.dir, "calls.log"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	w.setCurrent(t, current)
	w.env = []string{
		"PATH=" + filepath.Join(w.dir, "bin") + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + w.dir,
		"TMPDIR=" + filepath.Join(w.dir, "tmp"),
		"GITHUB_STEP_SUMMARY=" + filepath.Join(w.dir, "summary.md"),
		"RUNNER_TEMP=" + filepath.Join(w.dir, "runner"),
		"GITHUB_REPOSITORY_OWNER=Owner",
		"GITHUB_REPOSITORY=Owner/repo",
		"GITHUB_EVENT_NAME=" + event,
		"FAKE_LOG=" + filepath.Join(w.dir, "calls.log"),
		"FAKE_STATE=" + filepath.Join(w.dir, "state"),
		"FAKE_ARTIFACT=" + artifact,
		"FAKE_TAG=other",
		"FAKE_PUSHED_DIGEST=" + variantPushedDigest,
		"FAKE_EXISTING_DIGEST=" + variantExistingDigest,
	}
	w.exprs = map[string]string{
		"${{ secrets.GITHUB_TOKEN }}":               "fake-token",
		"${{ github.event.inputs.base_digest }}":    input,
		"${{ github.event.workflow_run.id }}":       "",
		"${{ github.event.repository.owner.type }}": "User",
	}
	if event == "workflow_run" {
		w.exprs["${{ github.event.workflow_run.id }}"] = "4242"
	}
	return w
}

// setCurrent makes the base's `current` name digest; empty removes the tag.
func (w *variantWorkflowRun) setCurrent(t *testing.T, digest string) {
	t.Helper()
	path := filepath.Join(w.dir, "state", "base-current")
	err := os.Remove(path)
	if digest != "" {
		err = os.WriteFile(path, []byte(digest), 0o644)
	}
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// step runs the named step of a job with the job's and the step's env, and
// returns its id and outputs. A step without an id must write no output.
func (w *variantWorkflowRun) step(t *testing.T, jobName, stepName string) (id string, outputs map[string]string, out string, err error) {
	t.Helper()
	job := ciJobNode([]byte(readFile(t, variantsWorkflowPath)), jobName)
	if job == nil {
		t.Fatalf("%s has no job %q", variantsWorkflowPath, jobName)
	}
	var step *yaml.Node
	for _, n := range mapValue(job, "steps").Content {
		if v := mapValue(n, "name"); v != nil && v.Value == stepName {
			step = n
		}
	}
	if step == nil || mapValue(step, "run") == nil {
		t.Fatalf("the %s job has no step %q with a run body", jobName, stepName)
	}
	ghOut, script := filepath.Join(w.dir, "output"), filepath.Join(w.dir, "step.sh")
	for path, body := range map[string]string{ghOut: "", script: mapValue(step, "run").Value} {
		if werr := os.WriteFile(path, []byte(body), 0o644); werr != nil {
			t.Fatal(werr)
		}
	}
	env := append(slices.Clone(w.env), "GITHUB_OUTPUT="+ghOut)
	for _, n := range []*yaml.Node{mapValue(job, "env"), mapValue(step, "env")} {
		if n == nil {
			continue
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i].Value, n.Content[i+1].Value
			if strings.Contains(v, "${{") {
				got, ok := w.exprs[v]
				if !ok {
					t.Fatalf("step %q sets %s from %q, which the test does not model", stepName, k, v)
				}
				v = got
			}
			env = append(env, k+"="+v)
		}
	}
	root, aerr := filepath.Abs(repoRoot)
	if aerr != nil {
		t.Fatal(aerr)
	}
	cmd := exec.Command("bash", "-e", script)
	cmd.Dir, cmd.Env = root, env
	b, err := cmd.CombinedOutput()
	outputs = map[string]string{}
	for _, line := range strings.Split(readFile(t, ghOut), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			outputs[k] = v
		}
	}
	if n := mapValue(step, "id"); n != nil {
		id = n.Value
	}
	if id == "" && len(outputs) > 0 {
		t.Fatalf("step %q of the %s job writes the outputs %v but has no id", stepName, jobName, outputs)
	}
	for k, v := range outputs {
		w.exprs["${{ steps."+id+".outputs."+k+" }}"] = v
	}
	return id, outputs, string(b), err
}

// calls returns the logged calls of the fakes that start with prefix.
func (w *variantWorkflowRun) calls(t *testing.T, prefix string) []string {
	t.Helper()
	var found []string
	for _, line := range strings.Split(readFile(t, filepath.Join(w.dir, "calls.log")), "\n") {
		if strings.HasPrefix(line, prefix) {
			found = append(found, line)
		}
	}
	return found
}

// base runs the base job's digest step and returns the job's output, which the
// steps of a matrix entry then read through `needs`.
func (w *variantWorkflowRun) base(t *testing.T) (digest, out string, err error) {
	t.Helper()
	id, outputs, out, err := w.step(t, "base", baseDigestStep)
	declared := mapValue(ciJobNode([]byte(readFile(t, variantsWorkflowPath)), "base"), "outputs")
	want := "${{ steps." + id + ".outputs.digest }}"
	if n := mapValue(declared, "digest"); n == nil || n.Value != want {
		t.Fatalf("the base job's output digest is not %s", want)
	}
	w.exprs["${{ needs.base.outputs.digest }}"] = outputs["digest"]
	return outputs["digest"], out, err
}

// variant runs the resolve step of one matrix entry and returns its outputs.
func (w *variantWorkflowRun) variant(t *testing.T, name string) map[string]string {
	t.Helper()
	for k := range w.exprs {
		if strings.HasPrefix(k, "${{ steps.") {
			delete(w.exprs, k) // the outputs of another job
		}
	}
	w.exprs["${{ matrix.variant }}"] = name
	_, outputs, out, err := w.step(t, "variant", variantResolveStep)
	if err != nil {
		t.Fatalf("variant %s: %v\n%s", name, err, out)
	}
	return outputs
}

// publish runs the steps of one matrix entry that reach the registry: resolve,
// the existence check, for a tag that is not published the build and the push,
// and the move of `current`. tag is the registry's answer for the variant tag.
func (w *variantWorkflowRun) publish(t *testing.T, name, tag string) {
	t.Helper()
	w.env = append(w.env, "FAKE_TAG="+tag)
	w.variant(t, name)
	run := func(stepName string) map[string]string {
		_, outputs, out, err := w.step(t, "variant", stepName)
		if err != nil {
			t.Fatalf("variant %s, step %q: %v\n%s", name, stepName, err, out)
		}
		return outputs
	}
	existing := run(variantSteps[0])
	digest := existing["digest"]
	if existing["exists"] != "true" {
		run(variantSteps[1])
		digest = run(variantSteps[5])["digest"]
	}
	w.exprs["${{ steps.push.outputs.digest || steps.existing.outputs.digest }}"] = digest
	run(variantSteps[6])
}

// variantArtifact is the digest artifact of a worker-image run that published
// the base image with variantBaseDigest.
const variantArtifact = "WORKER-IMAGE-DIGEST " + variantBaseRepo + ":1.0-n20270102@" + variantBaseDigest + " published=true"

// TestWorkerImageVariantsRerunKeepsNewerCurrent reruns a variant after the
// base's `current` moved to a newer base, with the base job's first answer: the
// variant's `current` stays at the image of the newer base. It moves when the
// base's `current` names the run's digest.
func TestWorkerImageVariantsRerunKeepsNewerCurrent(t *testing.T) {
	const moveCall = "docker buildx imagetools create "
	for _, c := range []struct{ name, event, input, artifact, tag, wantDigest string }{
		{name: "after a worker-image run, tag published", event: "workflow_run", artifact: variantArtifact, tag: "present", wantDigest: variantExistingDigest},
		{name: "after a worker-image run, tag not published", event: "workflow_run", artifact: variantArtifact, tag: "absent", wantDigest: variantPushedDigest},
		{name: "dispatch with a digest", event: "workflow_dispatch", input: variantBaseDigest, tag: "present", wantDigest: variantExistingDigest},
		{name: "dispatch without a digest", event: "workflow_dispatch", tag: "absent", wantDigest: variantPushedDigest},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newVariantWorkflowRun(t, c.event, c.input, c.artifact, variantBaseDigest)
			if _, out, err := w.base(t); err != nil {
				t.Fatalf("base job: %v\n%s", err, out)
			}
			w.setCurrent(t, variantOtherDigest)
			w.publish(t, "xkey-android", c.tag)
			if moves := w.calls(t, moveCall); len(moves) != 0 {
				t.Fatalf("the rerun moved current although the base's current names a newer base: %q", moves)
			}
			w.setCurrent(t, variantBaseDigest)
			w.publish(t, "xkey-android", c.tag)
			want := moveCall + "--prefer-index=false --tag " + variantBaseRepo + "-xkey-android:current " + variantBaseRepo + "-xkey-android@" + c.wantDigest
			if moves := w.calls(t, moveCall); !slices.Equal(moves, []string{want}) {
				t.Errorf("current moves %q, want one: %s", moves, want)
			}
		})
	}
}

// TestWorkerImageVariantsPublishWithoutBaseCurrent runs the workflow while the
// base has no `current` yet: with the digest of the artifact or of the input the
// variant is pushed under its base- tag, and its `current` does not move.
func TestWorkerImageVariantsPublishWithoutBaseCurrent(t *testing.T) {
	for _, c := range []struct{ name, event, input, artifact string }{
		{name: "after a worker-image run", event: "workflow_run", artifact: variantArtifact},
		{name: "dispatch with a digest", event: "workflow_dispatch", input: variantBaseDigest},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newVariantWorkflowRun(t, c.event, c.input, c.artifact, "")
			if _, out, err := w.base(t); err != nil {
				t.Fatalf("base job: %v\n%s", err, out)
			}
			w.publish(t, "go-xkms", "absent")
			if got, want := w.calls(t, "docker push "), []string{"docker push " + variantRepo + ":" + variantTag}; !slices.Equal(got, want) {
				t.Errorf("pushes %q, want %q", got, want)
			}
			if moves := w.calls(t, "docker buildx imagetools create "); len(moves) != 0 {
				t.Errorf("current moved %q, want no move", moves)
			}
		})
	}
}

// TestWorkerImageVariantsShareOneBase proves every matrix entry of a run is
// built from the digest the base job resolved, also when the base's `current`
// moves between two entries: the build step of each entry, run with the outputs
// of its own resolve step, gives docker build that digest as the BASE argument.
func TestWorkerImageVariantsShareOneBase(t *testing.T) {
	for _, c := range []struct{ name, event, input, artifact string }{
		{name: "after a worker-image run", event: "workflow_run", artifact: variantArtifact},
		{name: "dispatch with a digest", event: "workflow_dispatch", input: variantBaseDigest},
		{name: "dispatch without a digest", event: "workflow_dispatch"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newVariantWorkflowRun(t, c.event, c.input, c.artifact, variantBaseDigest)
			if _, out, err := w.base(t); err != nil {
				t.Fatalf("base job: %v\n%s", err, out)
			}
			for _, name := range []string{"go-xkms", "xkey-android"} {
				got := w.variant(t, name)
				if want := variantBaseRepo + "@" + variantBaseDigest; got["base"] != want {
					t.Errorf("variant %s is built from %q, want %q", name, got["base"], want)
				}
				if got["tag"] != variantTag {
					t.Errorf("variant %s has the tag %q, want %q", name, got["tag"], variantTag)
				}
				before := len(w.calls(t, "docker build "))
				if _, _, out, err := w.step(t, "variant", variantSteps[1]); err != nil {
					t.Fatalf("build of variant %s: %v\n%s", name, err, out)
				}
				builds := w.calls(t, "docker build ")[before:]
				if len(builds) != 1 {
					t.Fatalf("variant %s ran the builds %q, want one", name, builds)
				}
				args := strings.Fields(builds[0])
				var buildArgs []string
				for i, arg := range args {
					if arg == "--build-arg" && i+1 < len(args) {
						buildArgs = append(buildArgs, args[i+1])
					}
				}
				if want := []string{"BASE=" + variantBaseRepo + "@" + variantBaseDigest}; !slices.Equal(buildArgs, want) {
					t.Errorf("variant %s is built with the build arguments %q, want %q: %s", name, buildArgs, want, builds[0])
				}
				if want := "deployments/agents/software-factory-worker/variants/" + name + ".Dockerfile"; !slices.Contains(args, want) {
					t.Errorf("variant %s is not built from %s: %s", name, want, builds[0])
				}
				w.setCurrent(t, variantOtherDigest)
			}
		})
	}
}

// TestWorkerImageVariantsBaseDigest runs the base job's digest step: where the
// digest comes from, that the base's `current` is read only when neither the
// artifact nor the input gives a digest, and every input that must fail the job
// and give no output.
func TestWorkerImageVariantsBaseDigest(t *testing.T) {
	line := func(repo, digest string) string {
		return "WORKER-IMAGE-DIGEST " + repo + ":1.0-n20270102@" + digest + " published=false"
	}
	good := line(variantBaseRepo, variantBaseDigest)
	for _, c := range []struct {
		name, event, input, artifact, current string
		wantDigest                            string // empty: the job fails
	}{
		{name: "run that moved current", event: "workflow_run", artifact: good, current: variantBaseDigest, wantDigest: variantBaseDigest},
		{name: "run that did not move current", event: "workflow_run", artifact: good, current: variantOtherDigest, wantDigest: variantBaseDigest},
		{name: "dispatch with the promoted digest", event: "workflow_dispatch", input: variantBaseDigest, current: variantBaseDigest, wantDigest: variantBaseDigest},
		{name: "dispatch with another digest", event: "workflow_dispatch", input: variantBaseDigest, current: variantOtherDigest, wantDigest: variantBaseDigest},
		{name: "dispatch without a digest", event: "workflow_dispatch", current: variantOtherDigest, wantDigest: variantOtherDigest},
		{name: "artifact of another owner", event: "workflow_run", artifact: line("ghcr.io/other/quicbaas-software-factory-worker", variantBaseDigest), current: variantBaseDigest},
		{name: "artifact of another image", event: "workflow_run", artifact: line(variantBaseRepo+"-go-xkms", variantBaseDigest), current: variantBaseDigest},
		{name: "artifact with a short digest", event: "workflow_run", artifact: line(variantBaseRepo, "sha256:0123"), current: variantBaseDigest},
		{name: "artifact with a digest that is not hex", event: "workflow_run", artifact: line(variantBaseRepo, "sha256:"+strings.Repeat("z", 64)), current: variantBaseDigest},
		{name: "artifact without a digest", event: "workflow_run", artifact: line(variantBaseRepo, ""), current: variantBaseDigest},
		{name: "artifact that is no digest line", event: "workflow_run", artifact: "unexpected", current: variantBaseDigest},
		{name: "run without an artifact", event: "workflow_run", current: variantBaseDigest},
		{name: "dispatch with a malformed digest", event: "workflow_dispatch", input: "latest", current: variantBaseDigest},
		{name: "run, current does not exist", event: "workflow_run", artifact: good, wantDigest: variantBaseDigest},
		{name: "dispatch with a digest, current does not exist", event: "workflow_dispatch", input: variantBaseDigest, wantDigest: variantBaseDigest},
		{name: "run, current names no digest", event: "workflow_run", artifact: good, current: "null", wantDigest: variantBaseDigest},
		{name: "dispatch without a digest, current does not exist", event: "workflow_dispatch"},
		{name: "dispatch without a digest, current names no digest", event: "workflow_dispatch", current: "null"},
		{name: "dispatch without a digest, current gives an empty answer", event: "workflow_dispatch", current: "empty"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newVariantWorkflowRun(t, c.event, c.input, c.artifact, c.current)
			digest, out, err := w.base(t)
			if (err == nil) != (c.wantDigest != "") {
				t.Fatalf("base job error %v, want success=%v\n%s", err, c.wantDigest != "", out)
			}
			if digest != c.wantDigest {
				t.Errorf("digest=%q, want %q\n%s", digest, c.wantDigest, out)
			}
			if c.wantDigest == "" {
				return
			}
			var downloads []string
			inspects := 0
			for _, call := range strings.Split(readFile(t, filepath.Join(w.dir, "calls.log")), "\n") {
				switch {
				case strings.HasPrefix(call, "gh "):
					downloads = append(downloads, call)
				case strings.HasPrefix(call, "docker buildx imagetools inspect "+variantBaseRepo+":current "):
					inspects++
				}
			}
			wantInspects := 0
			if c.event == "workflow_dispatch" && c.input == "" {
				wantInspects = 1
			}
			if inspects != wantInspects {
				t.Errorf("current was read %d times, want %d", inspects, wantInspects)
			}
			if c.event == "workflow_run" {
				if len(downloads) != 1 || !strings.HasPrefix(downloads[0], "gh run download 4242 --repo Owner/repo --name worker-image-digest --dir ") {
					t.Errorf("gh calls %q, want one download of the digest artifact of run 4242", downloads)
				}
			} else if len(downloads) != 0 {
				t.Errorf("gh calls %q, want none for a dispatch", downloads)
			}
		})
	}
}

// TestWorkerImageVariantsJobPermissions pins the token of both jobs: the base
// job only reads, and only the variant job writes packages. No script takes a
// value by interpolation; values reach it through env.
func TestWorkerImageVariantsJobPermissions(t *testing.T) {
	body := []byte(readFile(t, variantsWorkflowPath))
	for name, want := range map[string]map[string]string{
		"base":    {"contents": "read", "packages": "read", "actions": "read"},
		"variant": {"contents": "read", "packages": "write"},
	} {
		job := ciJobNode(body, name)
		if job == nil {
			t.Errorf("%s has no job %q", variantsWorkflowPath, name)
			continue
		}
		got := map[string]string{}
		if n := mapValue(job, "permissions"); n != nil {
			if err := n.Decode(&got); err != nil {
				t.Fatalf("permissions of %s: %v", name, err)
			}
		}
		if !maps.Equal(got, want) {
			t.Errorf("the %s job has the permissions %v, want %v", name, got, want)
		}
		for _, step := range mapValue(job, "steps").Content {
			if run := mapValue(step, "run"); run != nil && strings.Contains(run.Value, "${{") {
				t.Errorf("a script of the %s job takes a value by interpolation:\n%s", name, run.Value)
			}
		}
	}
}

// TestWorkerImageVariantsStepOrder checks the workflow's real step order and
// proves the check bites: a push moved ahead of any gate, current moved ahead
// of the push, or a missing push step is an error.
func TestWorkerImageVariantsStepOrder(t *testing.T) {
	all, _ := variantJobSteps(t)
	if err := checkVariantStepOrder(all); err != nil {
		t.Fatalf("%s: %v", variantsWorkflowPath, err)
	}
	push, move := variantSteps[5], variantSteps[6]
	without := func(name string) []string {
		out := make([]string, 0, len(all))
		for _, n := range all {
			if n != name {
				out = append(out, n)
			}
		}
		return out
	}
	moved := func(name, before string) []string {
		rest := without(name)
		out := make([]string, 0, len(all))
		for _, n := range rest {
			if n == before {
				out = append(out, name)
			}
			out = append(out, n)
		}
		return out
	}
	for _, c := range []struct {
		name  string
		names []string
	}{
		{"push before the existence check", moved(push, variantSteps[0])},
		{"push before the build", moved(push, variantSteps[1])},
		{"push before the image secret scan", moved(push, variantSteps[2])},
		{"push before the layer secret scan", moved(push, variantSteps[3])},
		{"push before the vulnerability scan", moved(push, variantSteps[4])},
		{"move current before push", moved(move, push)},
		{"no push step", without(push)},
	} {
		t.Run(c.name, func(t *testing.T) {
			if strings.Join(c.names, "\x00") == strings.Join(all, "\x00") {
				t.Fatalf("reordered list %q is the workflow's own order", c.names)
			}
			if err := checkVariantStepOrder(c.names); err == nil {
				t.Fatalf("order %q passed the check, want an error", c.names)
			}
		})
	}
}

// TestWorkerImageVariantsFollowEveryBaseRunOnMain proves every successful
// worker-image run on main, scheduled or dispatched, rebuilds one variant per
// variants/*.Dockerfile, and that a run on another branch or a fork, whose
// base this repository did not publish from main, rebuilds none.
func TestWorkerImageVariantsFollowEveryBaseRunOnMain(t *testing.T) {
	body := []byte(readFile(t, variantsWorkflowPath))
	list := func(what string, n *yaml.Node) []string {
		t.Helper()
		if n == nil || n.Kind != yaml.SequenceNode {
			t.Fatalf("%s: %s is not a list", variantsWorkflowPath, what)
		}
		var values []string
		for _, item := range n.Content {
			values = append(values, item.Value)
		}
		return values
	}
	job, baseJob := ciJobNode(body, "variant"), ciJobNode(body, "base")

	const wantIf = "${{ github.event_name == 'workflow_dispatch' || " +
		"(github.event.workflow_run.conclusion == 'success' && " +
		"github.event.workflow_run.head_branch == 'main' && " +
		"github.event.workflow_run.head_repository.full_name == github.repository && " +
		"(github.event.workflow_run.event == 'schedule' || github.event.workflow_run.event == 'workflow_dispatch')) }}"
	for name, j := range map[string]*yaml.Node{"base": baseJob, "variant": job} {
		if n := mapValue(j, "if"); n == nil {
			t.Errorf("the %s job has no `if:`", name)
		} else if n.Value != wantIf {
			t.Errorf("the %s job's if is\n%s\nwant\n%s", name, n.Value, wantIf)
		}
	}
	if n := mapValue(job, "needs"); n == nil || n.Value != "base" {
		t.Error("the variant job does not need the base job")
	}

	matrix := list("the variant matrix", mapValue(mapValue(mapValue(job, "strategy"), "matrix"), "variant"))
	if want := []string{"go-xkms", "go-trusted-platform", "trusted-firmware", "xkey-android"}; !slices.Equal(matrix, want) {
		t.Errorf("the variant matrix is %q, want %q", matrix, want)
	}
	paths, err := filepath.Glob(filepath.Join(repoRoot, "deployments", "agents", "software-factory-worker", "variants", "*.Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, path := range paths {
		files = append(files, strings.TrimSuffix(filepath.Base(path), ".Dockerfile"))
	}
	slices.Sort(files)
	if sorted := slices.Sorted(slices.Values(matrix)); !slices.Equal(sorted, files) {
		t.Errorf("the variant matrix builds %q, but the variant Dockerfiles are %q", sorted, files)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil || len(doc.Content) == 0 {
		t.Fatalf("parse %s: %v", variantsWorkflowPath, err)
	}
	run := mapValue(mapValue(doc.Content[0], "on"), "workflow_run")
	if got := list("on.workflow_run.workflows", mapValue(run, "workflows")); !slices.Equal(got, []string{"worker-image"}) {
		t.Errorf("on.workflow_run.workflows = %q, want [worker-image]", got)
	}
	if got := list("on.workflow_run.types", mapValue(run, "types")); !slices.Equal(got, []string{"completed"}) {
		t.Errorf("on.workflow_run.types = %q, want [completed]", got)
	}
}
