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
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// No workflow gives a container the host's Docker socket, and every image
// release.yml runs is pinned by digest (#1697).

const releaseScanStep = "Trivy image gate (fail on CRITICAL/HIGH)"

// releaseScanTags is the tag each image job of release.yml builds and scans.
var releaseScanTags = map[string]string{
	"build-docker":      "release-scan",
	"build-docker-cli":  "release-scan",
	"build-docker-fips": "release-scan-fips",
}

// dockerSocketMountRe matches a line that passes the Docker socket, or the
// directory that holds it, to a container or a service.
var dockerSocketMountRe = regexp.MustCompile(strings.Join([]string{
	// The socket as the source of a -v, --volume or volumes: entry.
	`docker\.sock["']?:`,
	// The socket as the target of one, whatever the source.
	`[^\s=]:/(?:var/)?run/docker\.sock\b`,
	// --mount src= or source=, a long volumes: entry, or DOCKER_HOST.
	`\b(?:src|source|DOCKER_HOST)["']?\s*[=:]\s*\S*docker\.sock\b`,
	// /run or /var/run itself, in the short and the long form.
	`(?:^|[\s"'=])(?:/var)?/run/?:/`,
	`\b(?:src|source)["']?\s*[=:]\s*["']?(?:/var)?/run/?(?:["',\s]|$)`,
}, "|"))

// dockerSocketMounts returns "name:line: text" for each line of body that
// mounts the Docker socket. Comment lines do not count.
func dockerSocketMounts(name, body string) []string {
	var out []string
	for i, line := range strings.Split(body, "\n") {
		text := strings.TrimSpace(line)
		if !strings.HasPrefix(text, "#") && dockerSocketMountRe.MatchString(line) {
			out = append(out, fmt.Sprintf("%s:%d: %s", name, i+1, text))
		}
	}
	return out
}

func TestNoWorkflowMountsTheHostDockerSocket(t *testing.T) {
	sawRelease := false
	for _, path := range workflowFiles(t) {
		name := filepath.Base(path)
		sawRelease = sawRelease || name == filepath.Base(releaseWorkflowPath)
		for _, m := range dockerSocketMounts(name, readFile(t, path)) {
			t.Errorf("mounts the host Docker socket: %s", m)
		}
	}
	if !sawRelease {
		t.Error("release.yml was not checked")
	}
}

func TestTheSocketCheckCatchesEveryMountForm(t *testing.T) {
	for _, line := range []string{
		`-v /var/run/docker.sock:/var/run/docker.sock \`,
		`-v "$SOCK:/var/run/docker.sock" \`,
		`--volume=/run/docker.sock:/var/run/docker.sock`,
		`--mount type=bind,src=/var/run/docker.sock,dst=/var/run/docker.sock \`,
		`--mount=type=bind,source=/run/docker.sock,target=/var/run/docker.sock`,
		`      - /var/run/docker.sock:/var/run/docker.sock:ro`,
		`        source: /var/run/docker.sock`,
		`  DOCKER_HOST: unix:///var/run/docker.sock`,
		`-e DOCKER_HOST=unix:///run/docker.sock \`,
		`-v /var/run:/var/run \`,
		`--mount type=bind,source=/var/run,target=/host \`,
	} {
		if len(dockerSocketMounts("planted.yml", line)) != 1 {
			t.Errorf("the check misses %q", line)
		}
	}
	for _, line := range []string{
		`for s in /var/run/docker.sock /run/docker.sock; do`,
		`[ -z "${DOCKER_HOST+set}" ]`,
		`--mount type=volume,src=cache,dst=/root/.cache`,
		`docker cp "$ARCHIVE" "$CID":/tmp/release-scan.tar`,
		`# -v /var/run/docker.sock:/var/run/docker.sock`,
	} {
		if got := dockerSocketMounts("planted.yml", line); len(got) != 0 {
			t.Errorf("the check flags %q, which mounts nothing", line)
		}
	}
}

// releaseRuns is the part of release.yml that names the images it runs.
type releaseRuns struct {
	Env  map[string]string     `yaml:"env"`
	Jobs map[string]releaseJob `yaml:"jobs"`
}

func parseReleaseRuns(t *testing.T, raw []byte) releaseRuns {
	t.Helper()
	var wf releaseRuns
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	return wf
}

var (
	digestPinnedRe = regexp.MustCompile(`:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$`)
	envOperandRe   = regexp.MustCompile(`^\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?$`)
)

// releaseImageProblems reports each image that a docker create or docker run
// of the workflow names without a digest, literally or through its top-level
// env.
func releaseImageProblems(wf releaseRuns) []string {
	var problems []string
	found := 0
	for _, job := range slices.Sorted(maps.Keys(wf.Jobs)) {
		for _, step := range wf.Jobs[job].Steps {
			operands, err := imageOperands(step.Run)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s, step %q: %v", job, step.Name, err))
			}
			found += len(operands)
			for _, op := range operands {
				ref := strings.Trim(op, `"'`)
				if m := envOperandRe.FindStringSubmatch(ref); m != nil {
					ref = wf.Env[m[1]]
				}
				if !digestPinnedRe.MatchString(ref) {
					problems = append(problems, fmt.Sprintf("%s, step %q: %s is %q, not name:tag@sha256:<digest>", job, step.Name, op, ref))
				}
			}
		}
	}
	if found < 4 {
		problems = append(problems, fmt.Sprintf("%d docker create/run commands found, want the build and three scans", found))
	}
	return problems
}

// valueOptions are the docker create/run options whose value is the next
// token when it is not joined with "=".
var valueOptions = map[string]bool{
	"-w": true, "-e": true, "-v": true, "-u": true,
	"--platform": true, "--name": true, "--entrypoint": true, "--user": true,
	"--network": true, "--mount": true, "--volume": true, "--workdir": true, "--env": true,
}

var dockerRunRe = regexp.MustCompile(`\bdocker\s+(?:container\s+)?(?:create|run)\s`)

// imageOperands returns the image operand of every docker create and docker
// run in a shell script: the first token after the options.
func imageOperands(script string) ([]string, error) {
	var kept []string
	for _, line := range strings.Split(script, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			kept = append(kept, strings.TrimRight(line, " \t"))
		}
	}
	joined := strings.ReplaceAll(strings.Join(kept, "\n"), "\\\n", " ")
	var operands []string
	for _, cmd := range strings.Split(joined, "\n") {
		for _, at := range dockerRunRe.FindAllStringIndex(cmd, -1) {
			op, err := firstOperand(shellTokens(cmd[at[1]:]))
			if err != nil {
				return operands, fmt.Errorf("%s: %w", strings.TrimSpace(cmd), err)
			}
			operands = append(operands, op)
		}
	}
	return operands, nil
}

func firstOperand(tokens []string) (string, error) {
	for i := 0; i < len(tokens); i++ {
		if !strings.HasPrefix(tokens[i], "-") {
			return tokens[i], nil
		}
		if valueOptions[tokens[i]] {
			i++
		}
	}
	return "", errors.New("no image operand")
}

// shellTokens splits s on blanks that are outside quotes, $( ) and ${{ }}.
func shellTokens(s string) []string {
	var out []string
	var tok strings.Builder
	var quote byte
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(' || c == '{':
			depth++
		case (c == ')' || c == '}') && depth > 0:
			depth--
		case (c == ' ' || c == '\t') && depth == 0:
			if tok.Len() > 0 {
				out = append(out, tok.String())
				tok.Reset()
			}
			continue
		}
		tok.WriteByte(c)
	}
	if tok.Len() > 0 {
		out = append(out, tok.String())
	}
	return out
}

func TestReleaseImagesArePinnedByDigest(t *testing.T) {
	for _, p := range releaseImageProblems(parseReleaseRuns(t, readRelease(t))) {
		t.Error(p)
	}
}

func TestTheReleaseImageCheckCatchesATag(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	pinned := `CID=$(docker create \
  --platform=${{ matrix.platform }} -w /src \
  -e DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  "$SCAN_IMAGE" image)`
	for _, tc := range []struct {
		name, env, run string
		want           int
	}{
		{"env digest", "scan:1" + digest, pinned, 0},
		{"env tag", "scan:1", pinned, 4},
		{"env short digest", "scan:1@sha256:abc", pinned, 4},
		{"env unset", "", pinned, 4},
		{"literal digest", "", "docker run --rm -v /tmp:/tmp scan:1" + digest + " true", 0},
		{"literal tag", "", "docker run --rm scan:latest image", 4},
		{"tag built from env", "scan:1" + digest, "docker create scan:${{ env.VERSION }} true", 4},
		{"no image", "", "docker run --rm ", 5},
	} {
		wf := releaseRuns{Env: map[string]string{"SCAN_IMAGE": tc.env}, Jobs: map[string]releaseJob{}}
		for i := range 4 {
			wf.Jobs[fmt.Sprint("job", i)] = releaseJob{Steps: []releaseStep{{Name: "scan", Run: tc.run}}}
		}
		if got := releaseImageProblems(wf); len(got) != tc.want {
			t.Errorf("%s: %d problems %q, want %d", tc.name, len(got), got, tc.want)
		}
	}
}

// TestReleaseImagesFollowTheToolchain catches a version change in
// toolchain.mk that leaves the pinned image behind.
func TestReleaseImagesFollowTheToolchain(t *testing.T) {
	env := parseReleaseRuns(t, readRelease(t)).Env
	trivy := ""
	mk := readFile(t, filepath.Join(repoRoot, "pkg", "version", "toolchain.mk"))
	for _, line := range strings.Split(mk, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "TRIVY_VERSION := v"); ok {
			trivy = strings.TrimSpace(v)
		}
	}
	if trivy == "" {
		t.Fatal("toolchain.mk has no TRIVY_VERSION")
	}
	for name, want := range map[string]string{
		"TRIVY_IMAGE":        "aquasec/trivy:" + trivy + "@sha256:",
		"GO_TOOLCHAIN_IMAGE": "golang:" + toolchainGoVersion(t) + "-alpine@sha256:",
	} {
		if !strings.HasPrefix(env[name], want) {
			t.Errorf("release.yml %s is %q, want %s<digest>", name, env[name], want)
		}
	}
}

// fakeScanDocker stands in for docker: it logs its arguments, and "start" exits
// with FAKE_RC, as docker start -a does with the container's status.
const fakeScanDocker = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_LOG"
case "$1" in
save) : > "$3" ;;
create) echo cid ;;
cp) [ -f "$2" ] || exit 3 ;;
start) exit "$FAKE_RC" ;;
esac
`

// TestReleaseScansASavedImage runs each scan step against a fake docker. The
// scanner reads the saved archive, its status is the step's status, and the
// scan comes before the image is pushed.
func TestReleaseScansASavedImage(t *testing.T) {
	wf := parseReleaseRuns(t, readRelease(t))
	for job, tag := range releaseScanTags {
		steps := wf.Jobs[job].Steps
		scan := slices.IndexFunc(steps, func(s releaseStep) bool { return s.Name == releaseScanStep })
		push := slices.IndexFunc(steps, func(s releaseStep) bool { return s.With["push"] == "true" })
		if scan < 0 || push < 0 || scan > push {
			t.Errorf("%s: scan step %d, push step %d, want the scan first", job, scan, push)
			continue
		}
		if steps[scan].If != "" {
			t.Errorf("%s: the scan step has a condition: %s", job, steps[scan].If)
		}
		for _, rc := range []int{0, 1} {
			t.Run(fmt.Sprintf("%s/exit%d", job, rc), func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(fakeScanDocker), 0o755); err != nil {
					t.Fatal(err)
				}
				log := filepath.Join(dir, "log")
				cmd := exec.Command("bash", "-e", "-c", steps[scan].Run)
				cmd.Env = append(os.Environ(),
					"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
					"RUNNER_TEMP="+dir, "REGISTRY=reg", "IMAGE=ns/img", "TRIVY_IMAGE=scanner",
					"FAKE_LOG="+log, fmt.Sprintf("FAKE_RC=%d", rc))
				out, err := cmd.CombinedOutput()
				if cmd.ProcessState == nil {
					t.Fatal(err)
				}
				if got := cmd.ProcessState.ExitCode(); got != rc {
					t.Errorf("the step exits %d, want the scanner's %d\n%s", got, rc, out)
				}
				archive := filepath.Join(dir, "release-scan.tar")
				want := strings.Join([]string{
					"save -o " + archive + " reg/ns/img:" + tag,
					"create scanner image --input /tmp/release-scan.tar --format table --severity CRITICAL,HIGH --exit-code 1 --no-progress",
					"cp " + archive + " cid:/tmp/release-scan.tar",
					"start -a cid",
					"rm -f cid",
				}, "\n") + "\n"
				if got := readFile(t, log); got != want {
					t.Errorf("docker calls:\n%s\nwant:\n%s", got, want)
				}
				if _, err := os.Stat(archive); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the archive is left behind: %v", err)
				}
			})
		}
	}
}
