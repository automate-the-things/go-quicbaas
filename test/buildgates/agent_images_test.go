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
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var agentImagesWorkflowPath = filepath.Join(workflowsDir, "agent-images.yml")

// agentImageNames are the agent images the workflow publishes, in matrix order.
var agentImageNames = []string{"claude-code", "codex", "opencode"}

// agentImageSteps are the agent job's steps the tests select, in the order the
// job must run them: the resolve step, then the existence check, the build,
// every scan, the push, the default-branch check and the `current` move. A renamed or removed step fails
// the tests, so no gate can drop out of the path unnoticed.
var agentImageSteps = []string{
	"Resolve the pins and the agent tag",
	"Is this agent tag already published?",
	"Build the agent image",
	"Scan the image for secrets",
	"Scan every layer tarball for secrets",
	"Scan the image for vulnerabilities",
	"Push and check the digest resolves",
	"Check the default branch still wants this tag",
	"Move current to this agent image",
}

// agentImageGatedSteps are the steps that must run only while the tag is not
// published yet: the build, every scan and the push.
var agentImageGatedSteps = agentImageSteps[2:7]

const agentImageJob = "agent"

type agentStepDef struct {
	name, id, ifExpr, run string
	env                   map[string]string
}

// agentImagesDoc parses the workflow and returns its root mapping and the agent job.
func agentImagesDoc(t *testing.T) (root, job *yaml.Node) {
	t.Helper()
	body := []byte(readFile(t, agentImagesWorkflowPath))
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil || len(doc.Content) == 0 {
		t.Fatalf("%s does not parse: %v", agentImagesWorkflowPath, err)
	}
	job = ciJobNode(body, agentImageJob)
	if job == nil {
		t.Fatalf("%s has no %s job", agentImagesWorkflowPath, agentImageJob)
	}
	return doc.Content[0], job
}

// agentJobSteps returns every step name of the agent job, in order, and the
// definitions of the steps agentImageSteps selects.
func agentJobSteps(t *testing.T) (all []string, defs []agentStepDef) {
	t.Helper()
	_, job := agentImagesDoc(t)
	steps := mapValue(job, "steps")
	if steps == nil {
		t.Fatalf("%s's %s job has no steps", agentImagesWorkflowPath, agentImageJob)
	}
	want := map[string]bool{}
	for _, name := range agentImageSteps {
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
			t.Fatalf("%s's %s job has step %q twice", agentImagesWorkflowPath, agentImageJob, name)
		}
		seen[name] = true
		d := agentStepDef{name: name, env: map[string]string{}}
		if e := mapValue(s, "env"); e != nil {
			for i := 0; i+1 < len(e.Content); i += 2 {
				d.env[e.Content[i].Value] = e.Content[i+1].Value
			}
		}
		if i := mapValue(s, "if"); i != nil {
			d.ifExpr = i.Value
		}
		if i := mapValue(s, "id"); i != nil {
			d.id = i.Value
		}
		r := mapValue(s, "run")
		if r == nil || r.Value == "" {
			t.Fatalf("step %q has no run body", name)
		}
		d.run = r.Value
		defs = append(defs, d)
	}
	for _, name := range agentImageSteps {
		if !seen[name] {
			t.Fatalf("%s's %s job has no step %q", agentImagesWorkflowPath, agentImageJob, name)
		}
	}
	return all, defs
}

// checkAgentStepOrder fails unless the selected steps appear exactly once and
// in agentImageSteps order, so every gate precedes the push and the push
// precedes the `current` move.
func checkAgentStepOrder(names []string) error {
	pos := map[string]int{}
	for i, n := range names {
		if _, dup := pos[n]; dup && n != "" {
			return fmt.Errorf("step %q appears twice", n)
		}
		pos[n] = i
	}
	prev := -1
	for i, name := range agentImageSteps {
		p, ok := pos[name]
		if !ok {
			return fmt.Errorf("no step %q", name)
		}
		if p < prev {
			return fmt.Errorf("step %q runs before %q", name, agentImageSteps[i-1])
		}
		prev = p
	}
	return nil
}

func TestAgentImagesStepOrder(t *testing.T) {
	root, job := agentImagesDoc(t)

	on := mapValue(root, "on")
	if on == nil {
		t.Fatalf("%s has no on: block", agentImagesWorkflowPath)
	}
	if mapValue(on, "schedule") != nil {
		t.Errorf("%s has a schedule: trigger; it follows worker-image through workflow_run", agentImagesWorkflowPath)
	}
	wr := mapValue(on, "workflow_run")
	if wf := mapValue(wr, "workflows"); wf == nil || len(wf.Content) != 1 || wf.Content[0].Value != "worker-image" {
		t.Errorf("%s: on.workflow_run.workflows is not [worker-image]", agentImagesWorkflowPath)
	}
	if mapValue(on, "workflow_dispatch") == nil {
		t.Errorf("%s has no workflow_dispatch trigger", agentImagesWorkflowPath)
	}

	if p := mapValue(root, "permissions"); p == nil {
		t.Errorf("%s has no top-level permissions", agentImagesWorkflowPath)
	} else if p.Kind != yaml.MappingNode || mapValue(p, "packages") != nil {
		t.Errorf("%s grants packages at the top level; only the %s job may write packages", agentImagesWorkflowPath, agentImageJob)
	}
	if p := mapValue(mapValue(job, "permissions"), "packages"); p == nil || p.Value != "write" {
		t.Errorf("%s's %s job does not grant packages: write", agentImagesWorkflowPath, agentImageJob)
	}

	matrix := mapValue(mapValue(mapValue(job, "strategy"), "matrix"), "agent")
	var got []string
	if matrix != nil {
		for _, n := range matrix.Content {
			got = append(got, n.Value)
		}
	}
	if strings.Join(got, ",") != strings.Join(agentImageNames, ",") {
		t.Errorf("%s's matrix.agent is %q, want %q", agentImagesWorkflowPath, got, agentImageNames)
	}

	all, defs := agentJobSteps(t)
	if err := checkAgentStepOrder(all); err != nil {
		t.Fatalf("%s: %v", agentImagesWorkflowPath, err)
	}
	gated := map[string]bool{}
	for _, n := range agentImageGatedSteps {
		gated[n] = true
	}
	for _, d := range defs {
		if gated[d.name] && d.ifExpr != variantNotPublishedIf {
			t.Errorf("step %q has `if: %s`, want `if: %s`", d.name, d.ifExpr, variantNotPublishedIf)
		}
		if !gated[d.name] && d.ifExpr != "" {
			t.Errorf("step %q has `if: %s`, want none", d.name, d.ifExpr)
		}
	}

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
		out := make([]string, 0, len(all))
		for _, n := range without(name) {
			if n == before {
				out = append(out, name)
			}
			out = append(out, n)
		}
		return out
	}
	existing, build, secret, layer, vuln, push, wanted, move := agentImageSteps[1], agentImageSteps[2], agentImageSteps[3], agentImageSteps[4], agentImageSteps[5], agentImageSteps[6], agentImageSteps[7], agentImageSteps[8]
	for _, c := range []struct {
		name  string
		names []string
	}{
		{"build before the existence check", moved(build, existing)},
		{"image secret scan before the build", moved(secret, build)},
		{"layer secret scan before the build", moved(layer, build)},
		{"vulnerability scan before the secret scans", moved(vuln, secret)},
		{"push before the existence check", moved(push, existing)},
		{"push before the build", moved(push, build)},
		{"push before the image secret scan", moved(push, secret)},
		{"push before the layer secret scan", moved(push, layer)},
		{"push before the vulnerability scan", moved(push, vuln)},
		{"move current before push", moved(move, push)},
		{"move current before the default-branch check", moved(move, wanted)},
		{"no default-branch check", without(wanted)},
		{"no vulnerability scan", without(vuln)},
		{"no push step", without(push)},
	} {
		t.Run(c.name, func(t *testing.T) {
			if strings.Join(c.names, "\x00") == strings.Join(all, "\x00") {
				t.Fatalf("reordered list %q is the workflow's own order", c.names)
			}
			if err := checkAgentStepOrder(c.names); err == nil {
				t.Fatalf("order %q passed the check, want an error", c.names)
			}
		})
	}
}

// agentTriggerCtx is the expression context of an agent-images run.
func agentTriggerCtx(event, ref, conclusion, runEvent string) map[string]any {
	return map[string]any{"github": map[string]any{
		"event_name": event,
		"ref":        ref,
		"ref_name":   ref[strings.LastIndex(ref, "/")+1:],
		"event": map[string]any{
			"repository":   map[string]any{"default_branch": "main"},
			"workflow_run": map[string]any{"conclusion": conclusion, "event": runEvent},
		},
	}}
}

// TestAgentImagesTrigger checks that a dispatch publishes only from the full
// default-branch ref, never from a same-named tag or another branch, and a
// workflow_run only after a successful scheduled worker-image run.
func TestAgentImagesTrigger(t *testing.T) {
	_, job := agentImagesDoc(t)
	ifNode := mapValue(job, "if")
	if ifNode == nil {
		t.Fatalf("the %s job has no if:", agentImageJob)
	}
	cases := []struct {
		name                         string
		event, ref, conclusion, from string
		want                         bool
	}{
		{"dispatch on refs/heads/main", "workflow_dispatch", "refs/heads/main", "", "", true},
		{"dispatch on refs/tags/main", "workflow_dispatch", "refs/tags/main", "", "", false},
		{"dispatch on refs/heads/other", "workflow_dispatch", "refs/heads/other", "", "", false},
		{"workflow_run success from schedule", "workflow_run", "refs/heads/main", "success", "schedule", true},
		{"workflow_run success from push", "workflow_run", "refs/heads/main", "success", "push", false},
		{"workflow_run failure from schedule", "workflow_run", "refs/heads/main", "failure", "schedule", false},
	}
	runs := func(expr string, event, ref, conclusion, from string) (bool, error) {
		v, err := ghEval(expr, agentTriggerCtx(event, ref, conclusion, from))
		return ghTruthy(v), err
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := runs(ifNode.Value, c.event, c.ref, c.conclusion, c.from)
			if err != nil {
				t.Fatalf("if: %q: %v", ifNode.Value, err)
			}
			if got != c.want {
				t.Errorf("if: %q runs=%v, want %v", ifNode.Value, got, c.want)
			}
		})
	}
	t.Run("mutation: short ref name", func(t *testing.T) {
		const fixed = "github.ref == format('refs/heads/{0}', github.event.repository.default_branch)"
		if strings.Count(ifNode.Value, fixed) != 1 {
			t.Fatalf("if: %q holds %q %d times, want once", ifNode.Value, fixed, strings.Count(ifNode.Value, fixed))
		}
		mutated := strings.Replace(ifNode.Value, fixed, "github.ref_name == github.event.repository.default_branch", 1)
		got, err := runs(mutated, "workflow_dispatch", "refs/tags/main", "", "")
		if err != nil {
			t.Fatalf("if: %q: %v", mutated, err)
		}
		if !got {
			t.Errorf("the short-name condition %q skips a dispatch on refs/tags/main; the test cannot tell it from the fix", mutated)
		}
	})
}

// agentPin reads KEY<sep>value from a pin file the way the workflow's pin() does.
func agentPin(t *testing.T, path, key, sep string) string {
	t.Helper()
	v := ""
	for _, line := range strings.Split(readFile(t, filepath.Join(repoRoot, path)), "\n") {
		if rest, ok := strings.CutPrefix(line, key+sep); ok {
			v = strings.TrimSpace(rest)
		}
	}
	if v == "" {
		t.Fatalf("%s has no %s", path, key)
	}
	return v
}

// agentWant is what a publish of one agent must produce.
type agentWant struct {
	repo, tag, context string
	buildArgs          []string
}

func agentWants(t *testing.T, agent string) agentWant {
	t.Helper()
	const lock, toolchain = "deployments/agents/software-factory-worker/versions.lock", "pkg/version/toolchain.mk"
	cc, cx := agentPin(t, lock, "CLAUDE_CODE_VERSION", "="), agentPin(t, lock, "CODEX_VERSION", "=")
	oc := agentPin(t, toolchain, "OPENCODE_VERSION", " := ")
	pin := map[string]string{"claude-code": "cc" + cc, "codex": "cx" + cx, "opencode": "oc" + oc}[agent]
	ctx := "deployments/agents/" + agent
	cmd := exec.Command("git", "rev-parse", "HEAD:"+ctx)
	cmd.Dir = repoRoot
	tree, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD:%s: %v", ctx, err)
	}
	return agentWant{
		repo:    "ghcr.io/owner/quicbaas-agent-" + agent,
		tag:     pin + "-t" + strings.TrimSpace(string(tree))[:12],
		context: ctx,
		buildArgs: []string{
			"--build-arg CLAUDE_CODE_VERSION=" + cc,
			"--build-arg CODEX_VERSION=" + cx,
			"--build-arg GOPLS_VERSION=" + agentPin(t, toolchain, "GOPLS_VERSION", " := "),
			"--build-arg SERENA_VERSION=" + agentPin(t, toolchain, "SERENA_VERSION", " := "),
			"--build-arg OPENCODE_VERSION=" + oc,
			"--build-arg OPENCODE_SHA256_X86_64=" + agentPin(t, toolchain, "OPENCODE_SHA256_X86_64", " := "),
		},
	}
}

type agentCase struct {
	name, agent                           string
	tag, gh, trivy, push, resolve         string
	def                                   string
	wantPass, wantBuild, wantPush, wantGh bool
	wantFailStep, wantCurrent             string
}

type agentResult struct {
	failedStep, output, summary string
	log                         []string
}

var agentOutputExpr = regexp.MustCompile(`\$\{\{ steps\.([a-z_-]+)\.outputs\.([a-z0-9_]+) \}\}`)

// runAgentJob runs the selected steps of the agent job against a fake docker,
// trivy and gh, honouring the not-published `if:` the way the runner does.
// fakeAgentTrivy is a trivy that scans only an image the job built (a
// `docker build -t REF` in the call log) and reports its finding the way
// trivy does: FAKE_TRIVY=secret is a secret, vuln a HIGH and vuln-low a LOW
// vulnerability. A finding is reported only by its scanner and, for a
// vulnerability, only when --severity lists its severity; a reported finding
// exits with the --exit-code the scan sets (0 when it sets none). A trivy fs
// scan reports a secret for each file beneath the scan root it is given that
// holds agentLeakMarker, at its path relative to that root.
const fakeAgentTrivy = `#!/usr/bin/env bash
set -eu
echo "trivy $*" >> "$FAKE_LOG"
code=0 severity="" scanners="" target="" prev=""
for a in "$@"; do
  case "$prev" in
    --exit-code) code="$a" ;;
    --severity) severity="$a" ;;
    --scanners) scanners="$a" ;;
  esac
  prev="$a" target="$a"
done
case "$1" in
  image)
    if ! grep -q -F -- " -t $target " "$FAKE_LOG"; then echo "fake trivy: no image $target was built" >&2; exit 2; fi
    found=""
    case "$scanners:${FAKE_TRIVY:-}" in
      secret:secret) found="secret found" ;;
      vuln:vuln) found="HIGH" ;;
      vuln:vuln-low) found="LOW" ;;
      secret:*|vuln:*) ;;
      *) echo "fake trivy: unexpected $*" >&2; exit 2 ;;
    esac
    if [ "$scanners" = vuln ] && [ -n "$found" ] && [ -n "$severity" ]; then
      case ",$severity," in *",$found,"*) ;; *) found="" ;; esac
    fi
    if [ -n "$found" ]; then echo "$found" >&2; exit "$code"; fi
    exit 0 ;;
  fs)
    out=""
    while [ $# -gt 0 ]; do if [ "$1" = --output ]; then out="$2"; fi; shift; done
    [ -d "$target" ] || { echo "fake trivy: no scan root $target" >&2; exit 2; }
    grep -r -l -F -- fake-layer-secret-marker "$target" | sed "s|^$target/||" | sort \
      | jq -R -s '{SchemaVersion: 2, Results: [split("\n")[] | select(. != "") | {Target: ., Secrets: [{RuleID: "aws-access-key-id"}]}]}' > "$out"
    exit 0 ;;
esac
echo "fake trivy: unexpected $*" >&2; exit 2
`

// agentLeakMarker is the content fakeAgentTrivy's fs scan reports as a secret.
const agentLeakMarker = "fake-layer-secret-marker"

// agentLeakPath is where agentImageTar puts the marker: in the image's second
// layer, as the workflow extracts it beneath its scan root.
const agentLeakPath = "2/etc/agent-token"

// agentImageTar is a docker save archive with two layers. The second carries
// etc/agent-token, holding agentLeakMarker when leak is set.
func agentImageTar(t *testing.T, leak bool) []byte {
	t.Helper()
	pack := func(names []string, bodies map[string][]byte) []byte {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		for _, name := range names {
			if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(bodies[name])), Typeflag: tar.TypeReg}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(bodies[name]); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	token := []byte("no secret here\n")
	if leak {
		token = []byte(agentLeakMarker + "\n")
	}
	return pack([]string{"manifest.json", "c.json", "l1.tar", "l2.tar"}, map[string][]byte{
		"manifest.json": []byte(`[{"Config":"c.json","Layers":["l1.tar","l2.tar"]}]`),
		"c.json":        []byte(`{}`),
		"l1.tar":        pack([]string{"hello.txt"}, map[string][]byte{"hello.txt": []byte("hello\n")}),
		"l2.tar":        pack([]string{"etc/agent-token"}, map[string][]byte{"etc/agent-token": token}),
	})
}

// agentMovedDigest is the digest the tag names when another writer moved it
// between the push and the lookup.
const agentMovedDigest = "sha256:3333333333333333333333333333333333333333333333333333333333333333"

// fakeAgentDocker stands in for docker in the agent job. It is
// fakeVariantDocker plus the answers only the agent tests model: before a
// push, FAKE_TAG=ref-not-found answers with buildx's 404 line for the
// reference and FAKE_TAG=helper with a credential helper that is missing;
// push reports the pushed digest the way docker push does (no digest line
// under FAKE_PUSH=nodigest), and FAKE_RESOLVE=moved makes the lookup after
// the push name another valid digest, as if another writer moved the tag.
const fakeAgentDocker = `#!/usr/bin/env bash
set -eu
echo "docker $*" >> "$FAKE_LOG"
st="$FAKE_STATE"
case "$1" in
  build) exit 0 ;;
  push)
    if [ "${FAKE_PUSH:-}" = fail ]; then echo "push failed" >&2; exit 1; fi
    touch "$st/pushed"
    if [ "${FAKE_PUSH:-}" = nodigest ]; then echo "${2##*:}: pushed"; exit 0; fi
    echo "${2##*:}: digest: $FAKE_PUSHED_DIGEST size: 1234"
    exit 0 ;;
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
  *:current)
    [ -f "$st/current" ] || { echo "manifest unknown" >&2; exit 1; }
    printf '{"digest":"%s"}\n' "$(cat "$st/current")" ;;
  *)
    if [ -f "$st/pushed" ]; then
      case "${FAKE_RESOLVE:-}" in
        bad) echo '{"digest":"null"}' ;;
        moved) printf '{"digest":"%s"}\n' "$FAKE_MOVED_DIGEST" ;;
        *) printf '{"digest":"%s"}\n' "$FAKE_PUSHED_DIGEST" ;;
      esac
    else
      case "$FAKE_TAG" in
        present) printf '{"digest":"%s"}\n' "$FAKE_EXISTING_DIGEST" ;;
        absent) echo "ERROR: manifest unknown" >&2; exit 1 ;;
        ref-not-found) echo "ERROR: $ref: not found" >&2; exit 1 ;;
        helper) echo 'ERROR: error getting credentials - err: exec: "docker-credential-desktop": executable file not found in $PATH' >&2; exit 1 ;;
        denied) echo "denied: denied" >&2; exit 1 ;;
        *) echo "connection reset" >&2; exit 1 ;;
      esac
    fi ;;
esac
`

// agentMovedTree is the agent context's tree on the default branch after a
// later commit changed it (FAKE_DEFAULT=tree-moved).
const agentMovedTree = "4444444444444444444444444444444444444444"

// fakeAgentGh stands in for gh in the agent job. A packages API call goes to
// fakeVariantGh (installed beside it as gh-packages); a contents call on the
// default branch answers the deployments/agents listing with
// FAKE_DEFAULT_TREE as the agent's tree and a raw pin file with the clone's
// own file. FAKE_DEFAULT=tree-moved changes that tree and pin-moved the pin.
const fakeAgentGh = `#!/usr/bin/env bash
set -eu
for a in "$@"; do
  case "$a" in /users/*|/orgs/*) exec "$(dirname "$0")/gh-packages" "$@" ;; esac
done
echo "gh $*" >> "$FAKE_LOG"
[ "$1" = api ] || { echo "fake gh: unexpected $*" >&2; exit 2; }
raw="" path=""
shift
while [ $# -gt 0 ]; do
  case "$1" in
    -H) [ "$2" = "Accept: application/vnd.github.raw" ] || { echo "fake gh: unexpected header $2" >&2; exit 2; }; raw=1; shift 2 ;;
    repos/*) path="$1"; shift ;;
    *) echo "fake gh: unexpected argument $1" >&2; exit 2 ;;
  esac
done
prefix="repos/${GITHUB_REPOSITORY}/contents/"
case "$path" in "$prefix"*"?ref=main") ;; *) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;; esac
file="${path#"$prefix"}"; file="${file%"?ref=main"}"
if [ -z "$raw" ]; then
  [ "$file" = deployments/agents ] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }
  tree="$FAKE_DEFAULT_TREE"
  [ "${FAKE_DEFAULT:-}" != tree-moved ] || tree=` + agentMovedTree + `
  printf '[{"name":"README.md","type":"file","sha":"%s"},{"name":"%s","type":"dir","sha":"%s"},{"name":"other","type":"dir","sha":"%s"}]\n' \
    "5555555555555555555555555555555555555555" "$AGENT" "$tree" "6666666666666666666666666666666666666666"
  exit 0
fi
[ -f "$file" ] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }
if [ "${FAKE_DEFAULT:-}" = pin-moved ]; then
  sed -E 's/^((CLAUDE_CODE|CODEX)_VERSION=|OPENCODE_VERSION := v)[0-9]+/\199/' "$file"
else
  cat "$file"
fi
`

func runAgentJob(t *testing.T, c agentCase) agentResult {
	t.Helper()
	for _, tool := range []string{"bash", "jq", "tar", "grep", "sed", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("the agent-images workflow's scripts need %s: %v", tool, err)
		}
	}
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	_, job := agentImagesDoc(t)
	jobEnv := map[string]string{}
	if e := mapValue(job, "env"); e != nil {
		for i := 0; i+1 < len(e.Content); i += 2 {
			jobEnv[e.Content[i].Value] = e.Content[i+1].Value
		}
	}
	all, defs := agentJobSteps(t)
	if err := checkAgentStepOrder(all); err != nil {
		t.Fatalf("%s: %v", agentImagesWorkflowPath, err)
	}
	dir := t.TempDir()
	bin, state, tmp, runner := filepath.Join(dir, "bin"), filepath.Join(dir, "state"), filepath.Join(dir, "tmp"), filepath.Join(dir, "runner")
	for _, d := range []string{bin, state, tmp, runner} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string, body []byte, mode os.FileMode) {
		if err := os.WriteFile(path, body, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "docker"), []byte(fakeAgentDocker), 0o755)
	write(filepath.Join(bin, "trivy"), []byte(fakeAgentTrivy), 0o755)
	write(filepath.Join(bin, "gh"), []byte(fakeAgentGh), 0o755)
	write(filepath.Join(bin, "gh-packages"), []byte(fakeVariantGh), 0o755)
	treeOut, err := exec.Command("git", "-C", root, "rev-parse", "HEAD:deployments/agents/"+c.agent).Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD:deployments/agents/%s: %v", c.agent, err)
	}
	defaultTree := strings.TrimSpace(string(treeOut))
	imageTar, logPath, summary := filepath.Join(dir, "image.tar"), filepath.Join(dir, "calls.log"), filepath.Join(dir, "summary.md")
	write(imageTar, agentImageTar(t, c.trivy == "layer"), 0o644)
	write(logPath, nil, 0o644)
	write(summary, nil, 0o644)

	outputs := map[string]map[string]string{}
	exprs := map[string]func() string{
		"${{ matrix.agent }}":                           func() string { return c.agent },
		"${{ secrets.GITHUB_TOKEN }}":                   func() string { return "fake-token" },
		"${{ github.event.repository.owner.type }}":     func() string { return "User" },
		"${{ github.event.repository.default_branch }}": func() string { return "main" },
		"${{ steps.push.outputs.digest || steps.existing.outputs.digest }}": func() string {
			if d := outputs["push"]["digest"]; d != "" {
				return d
			}
			return outputs["existing"]["digest"]
		},
	}
	eval := func(step, k, v string) string {
		if f, ok := exprs[v]; ok {
			return f()
		}
		if !strings.Contains(v, "${{") {
			return v
		}
		rest := agentOutputExpr.ReplaceAllStringFunc(v, func(m string) string {
			sub := agentOutputExpr.FindStringSubmatch(m)
			return outputs[sub[1]][sub[2]]
		})
		if strings.Contains(rest, "${{") {
			t.Fatalf("step %q sets %s from %q, which the test does not model", step, k, v)
		}
		return rest
	}

	res := agentResult{}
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
			"GITHUB_REPOSITORY_OWNER=Owner",
			"GITHUB_REPOSITORY=Owner/repo",
			"FAKE_DEFAULT_TREE=" + defaultTree,
			"FAKE_DEFAULT=" + c.def,
			"FAKE_LOG=" + logPath,
			"FAKE_STATE=" + state,
			"FAKE_IMAGE_TAR=" + imageTar,
			"FAKE_PUSHED_DIGEST=" + variantPushedDigest,
			"FAKE_EXISTING_DIGEST=" + variantExistingDigest,
			"FAKE_MOVED_DIGEST=" + agentMovedDigest,
			"FAKE_TAG=" + c.tag,
			"FAKE_GH=" + c.gh,
			"FAKE_TRIVY=" + c.trivy,
			"FAKE_PUSH=" + c.push,
			"FAKE_RESOLVE=" + c.resolve,
		}
		for k, v := range jobEnv {
			env = append(env, k+"="+eval(d.name, k, v))
		}
		for k, v := range d.env {
			env = append(env, k+"="+eval(d.name, k, v))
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
		if d.id != "" {
			outputs[d.id] = o
		}
		if err != nil {
			res.failedStep = d.name
			break
		}
	}
	res.output = out.String()
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line != "" {
			res.log = append(res.log, line)
		}
	}
	s, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	res.summary = string(s)
	return res
}

func TestAgentImagesPublishPath(t *testing.T) {
	existing, secret, layer, vuln, push, wanted := agentImageSteps[1], agentImageSteps[3], agentImageSteps[4], agentImageSteps[5], agentImageSteps[6], agentImageSteps[7]
	var cases []agentCase
	for _, a := range agentImageNames {
		cases = append(cases,
			agentCase{name: a + "/new tag", agent: a, tag: "absent", wantPass: true, wantBuild: true, wantPush: true, wantCurrent: variantPushedDigest},
			agentCase{name: a + "/existing tag", agent: a, tag: "present", wantPass: true, wantCurrent: variantExistingDigest},
			agentCase{name: a + "/vulnerability scan fails", agent: a, tag: "absent", trivy: "vuln", wantBuild: true, wantFailStep: vuln},
			agentCase{name: a + "/low vulnerability below the gate", agent: a, tag: "absent", trivy: "vuln-low", wantPass: true, wantBuild: true, wantPush: true, wantCurrent: variantPushedDigest},
		)
	}
	cases = append(cases,
		agentCase{name: "denied, package 404", agent: "codex", tag: "denied", gh: "404", wantPass: true, wantBuild: true, wantPush: true, wantGh: true, wantCurrent: variantPushedDigest},
		agentCase{name: "denied, package exists", agent: "codex", tag: "denied", gh: "200", wantGh: true, wantFailStep: existing},
		agentCase{name: "denied, packages API 403", agent: "codex", tag: "denied", gh: "403", wantGh: true, wantFailStep: existing},
		agentCase{name: "other lookup error", agent: "codex", tag: "other", wantFailStep: existing},
		agentCase{name: "registry not found for the ref", agent: "codex", tag: "ref-not-found", wantPass: true, wantBuild: true, wantPush: true, wantCurrent: variantPushedDigest},
		agentCase{name: "credential helper not found", agent: "codex", tag: "helper", wantFailStep: existing},
		agentCase{name: "image secret scan fails", agent: "opencode", tag: "absent", trivy: "secret", wantBuild: true, wantFailStep: secret},
		agentCase{name: "layer secret scan fails", agent: "opencode", tag: "absent", trivy: "layer", wantBuild: true, wantFailStep: layer},
		agentCase{name: "push fails", agent: "claude-code", tag: "absent", push: "fail", wantBuild: true, wantPush: true, wantFailStep: push},
		agentCase{name: "pushed digest does not resolve", agent: "claude-code", tag: "absent", resolve: "bad", wantBuild: true, wantPush: true, wantFailStep: push},
		agentCase{name: "rerun of an older tag", agent: "codex", tag: "present", def: "tree-moved", wantFailStep: wanted},
		agentCase{name: "pin moved on the default branch", agent: "opencode", tag: "absent", def: "pin-moved", wantBuild: true, wantPush: true, wantFailStep: wanted},
		agentCase{name: "claude-code pin moved on the default branch", agent: "claude-code", tag: "present", def: "pin-moved", wantFailStep: wanted},
		agentCase{name: "push reports no digest", agent: "claude-code", tag: "absent", push: "nodigest", wantBuild: true, wantPush: true, wantFailStep: push},
		agentCase{name: "tag moved after the push", agent: "claude-code", tag: "absent", resolve: "moved", wantBuild: true, wantPush: true, wantFailStep: push},
	)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := agentWants(t, c.agent)
			r := runAgentJob(t, c)
			if c.wantPass != (r.failedStep == "") || (!c.wantPass && r.failedStep != c.wantFailStep) {
				t.Fatalf("job failed at step %q, want failure at %q (pass=%v)\n%s", r.failedStep, c.wantFailStep, c.wantPass, r.output)
			}
			var builds, pushes, creates, ghCalls, scans []string
			for _, line := range r.log {
				switch {
				case strings.HasPrefix(line, "trivy image "):
					scans = append(scans, line)
				case strings.HasPrefix(line, "docker build "):
					builds = append(builds, line)
				case strings.HasPrefix(line, "docker push "):
					pushes = append(pushes, line)
				case strings.HasPrefix(line, "docker buildx imagetools create "):
					creates = append(creates, line)
				case strings.HasPrefix(line, "gh ") && strings.Contains(line, "/packages/"):
					ghCalls = append(ghCalls, line)
				}
			}
			if c.wantBuild {
				if len(builds) != 1 {
					t.Fatalf("builds %q, want one\n%s", builds, r.output)
				}
				b := builds[0]
				if !strings.Contains(b, " -t "+w.repo+":"+w.tag+" ") || !strings.HasSuffix(b, " "+w.context) {
					t.Errorf("build %q does not tag %s:%s from %s", b, w.repo, w.tag, w.context)
				}
				for _, arg := range w.buildArgs {
					if !strings.Contains(b, " "+arg+" ") {
						t.Errorf("build %q does not pass %s", b, arg)
					}
				}
			} else if len(builds) != 0 {
				t.Errorf("builds %q, want none\n%s", builds, r.output)
			}
			ref := w.repo + ":" + w.tag
			var wantScans []string
			if c.wantBuild {
				wantScans = append(wantScans, "trivy image --scanners secret --image-config-scanners secret --exit-code 1 --no-progress "+ref)
			}
			if c.wantBuild && c.wantFailStep != secret && c.wantFailStep != layer {
				wantScans = append(wantScans, "trivy image --scanners vuln --severity CRITICAL,HIGH --ignore-unfixed --exit-code 1 --no-progress "+ref)
			}
			if strings.Join(scans, "\n") != strings.Join(wantScans, "\n") {
				t.Errorf("image scans\n%s\nwant, of the built image %s,\n%s", strings.Join(scans, "\n"), ref, strings.Join(wantScans, "\n"))
			}
			if c.wantPush {
				if len(pushes) != 1 || pushes[0] != "docker push "+w.repo+":"+w.tag {
					t.Errorf("pushes %q, want one push of %s:%s", pushes, w.repo, w.tag)
				}
			} else if len(pushes) != 0 {
				t.Errorf("pushes %q, want none\n%s", pushes, r.output)
			}
			if c.wantCurrent != "" {
				want := "docker buildx imagetools create --prefer-index=false --tag " + w.repo + ":current " + w.repo + "@" + c.wantCurrent
				if len(creates) != 1 || creates[0] != want {
					t.Errorf("current moves %q, want one: %s\n%s", creates, want, r.output)
				}
				line := "AGENT-IMAGE-DIGEST " + w.repo + ":" + w.tag + "@" + c.wantCurrent + " current"
				if !strings.Contains(r.summary, line) {
					t.Errorf("step summary %q does not carry %q", r.summary, line)
				}
			} else {
				if len(creates) != 0 {
					t.Errorf("current moved %q, want no move\n%s", creates, r.output)
				}
				if strings.Contains(r.summary, "AGENT-IMAGE-DIGEST") {
					t.Errorf("step summary %q carries a digest line, want none", r.summary)
				}
			}
			if c.wantGh {
				want := "gh api /users/Owner/packages/container/quicbaas-agent-" + c.agent + " --silent"
				if len(ghCalls) != 1 || ghCalls[0] != want {
					t.Errorf("gh calls %q, want one: %s", ghCalls, want)
				}
			} else if len(ghCalls) != 0 {
				t.Errorf("gh calls %q, want none", ghCalls)
			}
		})
	}
}

// TestFakeAgentTrivyHonoursScan holds the fake trivy the publish-path test
// runs to what trivy does with a scan's arguments: it refuses a target that
// was not built, reports a vulnerability only at a --severity it lists, and
// exits with the scan's --exit-code on a finding.
func TestFakeAgentTrivyHonoursScan(t *testing.T) {
	dir := t.TempDir()
	trivy, logPath := filepath.Join(dir, "trivy"), filepath.Join(dir, "calls.log")
	if err := os.WriteFile(trivy, []byte(fakeAgentTrivy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("docker build -t repo:built .\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, finding string
		args          []string
		want          int
	}{
		{"finding, exit code 1", "vuln", []string{"--scanners", "vuln", "--severity", "CRITICAL,HIGH", "--exit-code", "1", "repo:built"}, 1},
		{"finding, exit code 3", "vuln", []string{"--scanners", "vuln", "--exit-code", "3", "repo:built"}, 3},
		{"finding, exit code 0", "vuln", []string{"--scanners", "vuln", "--exit-code", "0", "repo:built"}, 0},
		{"finding, no exit code", "secret", []string{"--scanners", "secret", "repo:built"}, 0},
		{"secret finding, exit code 1", "secret", []string{"--scanners", "secret", "--exit-code", "1", "repo:built"}, 1},
		{"finding below the severity", "vuln-low", []string{"--scanners", "vuln", "--severity", "CRITICAL,HIGH", "--exit-code", "1", "repo:built"}, 0},
		{"finding at the severity", "vuln-low", []string{"--scanners", "vuln", "--severity", "LOW", "--exit-code", "1", "repo:built"}, 1},
		{"other scanner's finding", "secret", []string{"--scanners", "vuln", "--exit-code", "1", "repo:built"}, 0},
		{"image not built", "", []string{"--scanners", "vuln", "--exit-code", "1", "repo:other"}, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command("bash", append([]string{trivy, "image"}, c.args...)...)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "FAKE_LOG=" + logPath, "FAKE_TRIVY=" + c.finding}
			out, err := cmd.CombinedOutput()
			got := 0
			if ee, ok := err.(*exec.ExitError); ok {
				got = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("trivy image %q exited %d, want %d\n%s", c.args, got, c.want, out)
			}
		})
	}
}

// TestFakeAgentTrivyScansTheRoot checks the fake's trivy fs scan reports a
// secret only for a marked file beneath the scan root it is given, at its path
// relative to that root.
func TestFakeAgentTrivyScansTheRoot(t *testing.T) {
	dir := t.TempDir()
	trivy := filepath.Join(dir, "trivy")
	if err := os.WriteFile(trivy, []byte(fakeAgentTrivy), 0o755); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fakeAgentTrivy, agentLeakMarker) {
		t.Fatalf("fakeAgentTrivy does not look for %q", agentLeakMarker)
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"marker in a later layer", map[string]string{"layers/1/hello.txt": "hello\n", "layers/2/etc/agent-token": agentLeakMarker + "\n"}, []string{agentLeakPath}},
		{"later layer without the marker", map[string]string{"layers/1/hello.txt": "hello\n", "layers/2/etc/agent-token": "no secret\n"}, nil},
		{"only the first layer", map[string]string{"layers/1/hello.txt": "hello\n"}, nil},
		{"marker outside the scan root", map[string]string{"layers/1/hello.txt": "hello\n", "image/2/etc/agent-token": agentLeakMarker + "\n"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			work := t.TempDir()
			for name, body := range c.files {
				p := filepath.Join(work, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			report := filepath.Join(work, "secrets.json")
			cmd := exec.Command("bash", trivy, "fs", "--scanners", "secret", "--exit-code", "0", "--format", "json", "--output", report, "--no-progress", filepath.Join(work, "layers"))
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "FAKE_LOG=" + filepath.Join(work, "calls.log")}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("trivy fs: %v\n%s", err, out)
			}
			var got struct {
				Results []struct{ Target string }
			}
			if err := json.Unmarshal([]byte(readFile(t, report)), &got); err != nil {
				t.Fatal(err)
			}
			var targets []string
			for _, r := range got.Results {
				targets = append(targets, r.Target)
			}
			if strings.Join(targets, ",") != strings.Join(c.want, ",") {
				t.Errorf("trivy fs reported %q, want %q", targets, c.want)
			}
		})
	}
}

// TestAgentLayerScanFindsLaterLayer runs the job on an image whose second
// layer holds the marker and on one whose layers do not: the layer scan fails
// on the first, naming the file in the second layer, and passes the second.
func TestAgentLayerScanFindsLaterLayer(t *testing.T) {
	layer := agentImageSteps[4]
	leak := runAgentJob(t, agentCase{name: "leak", agent: "opencode", tag: "absent", trivy: "layer"})
	if leak.failedStep != layer {
		t.Fatalf("with the marker in layer 2 the job failed at %q, want %q\n%s", leak.failedStep, layer, leak.output)
	}
	if !strings.Contains(leak.output, "/etc/agent-token ("+agentLeakPath+")") {
		t.Errorf("the layer scan did not name %s:\n%s", agentLeakPath, leak.output)
	}
	clean := runAgentJob(t, agentCase{name: "clean", agent: "opencode", tag: "absent"})
	if clean.failedStep == layer {
		t.Errorf("without the marker the layer scan failed:\n%s", clean.output)
	}
}
