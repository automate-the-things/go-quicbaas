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
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A job that bind-mounts the runner host's Docker socket into a container
// hands that container the host daemon, so code the job runs can re-tag a
// cached base or scanner image a later release build then uses. release.yml
// runs on the forge's dedicated `release` runner and pins the images it runs
// by digest; no workflow mounts the socket (#1171).

var (
	releaseWorkflowPath = filepath.Join(workflowsDir, "release.yml")

	// A bind spec naming the socket: `-v /var/run/docker.sock:...`,
	// `--volume=/run/docker.sock:...`, a compose/services short volume entry,
	// a `--mount type=bind,src=/var/run/docker.sock,...` (or `source=`,
	// `--mount=...`) binding, or a compose long-syntax `source: ...docker.sock`.
	dockerSocketMountRe = regexp.MustCompile(`docker\.sock:|\b(?:src|source)\s*[=:]\s*\S*docker\.sock\b`)

	// The runs-on form ci.yml's publish-images job uses: the forge's
	// release runner, and ubuntu-latest on github.com, which has none.
	releaseRunsOn = "${{ github.server_url == 'https://github.com' && 'ubuntu-latest' || 'release' }}"

	runsOnRe = regexp.MustCompile(`(?m)^    runs-on:\s*(.+?)\s*$`)

	// An image reference release.yml runs: the scanner and the binaries'
	// build image. Each must carry a digest.
	releaseImageRefRe = regexp.MustCompile(`\b(aquasec/trivy|golang)(:[A-Za-z0-9._-]+)?(@sha256:[0-9a-f]{64})?\b`)
)

// nonCommentLines returns body without its YAML/shell comment lines, so a
// comment explaining the old form does not trip the checks.
func nonCommentLines(body string) []string {
	var out []string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// dockerSocketMounts returns each line of the workflow at path that
// bind-mounts the host Docker socket, as "file:line: text".
func dockerSocketMounts(t *testing.T, path string) []string {
	t.Helper()
	var out []string
	for i, line := range strings.Split(readFile(t, path), "\n") {
		if dockerSocketMountRe.MatchString(line) {
			out = append(out, fmt.Sprintf("%s:%d: %s", filepath.Base(path), i+1, strings.TrimSpace(line)))
		}
	}
	return out
}

// TestNoWorkflowMountsTheHostDockerSocket proves no workflow other than
// release.yml bind-mounts the host Docker socket; release.yml is checked by
// TestReleaseWorkflowMountsNoDockerSocket.
func TestNoWorkflowMountsTheHostDockerSocket(t *testing.T) {
	checked := 0
	for _, path := range workflowFiles(t) {
		if filepath.Base(path) == filepath.Base(releaseWorkflowPath) {
			continue
		}
		checked++
		for _, m := range dockerSocketMounts(t, path) {
			t.Errorf("bind-mounts the host Docker socket (#1171): %s", m)
		}
	}
	if checked == 0 {
		t.Fatal("no workflow besides release.yml was checked; discovery has broken")
	}
}

// TestReleaseWorkflowMountsNoDockerSocket proves release.yml does not
// bind-mount the host Docker socket.
func TestReleaseWorkflowMountsNoDockerSocket(t *testing.T) {
	for _, m := range dockerSocketMounts(t, releaseWorkflowPath) {
		t.Errorf("bind-mounts the host Docker socket (#1171): %s", m)
	}
}

// TestReleaseJobsRunOnTheReleaseRunner proves every release.yml job runs on
// the release runner.
func TestReleaseJobsRunOnTheReleaseRunner(t *testing.T) {
	order, bodies := ciJobs(t, readFile(t, releaseWorkflowPath))
	for _, job := range order {
		m := runsOnRe.FindStringSubmatch(bodies[job])
		if m == nil {
			t.Errorf("release.yml job %s has no runs-on", job)
			continue
		}
		if m[1] != releaseRunsOn {
			t.Errorf("release.yml job %s runs-on %q, want %q (#1171)", job, m[1], releaseRunsOn)
		}
	}
}

// TestReleaseImagesArePinnedByDigest proves every image release.yml runs
// carries a @sha256 digest.
func TestReleaseImagesArePinnedByDigest(t *testing.T) {
	body := readFile(t, releaseWorkflowPath)
	operands, err := releaseImageOperands(body)
	if err != nil {
		t.Fatalf("release.yml: %v", err)
	}
	if len(operands) < 4 {
		t.Fatalf("found %d docker create/run image operands in release.yml, want the build and 3 scans; discovery has broken", len(operands))
	}
	for _, msg := range unpinnedReleaseOperands(operands, releaseEnvImages(body)) {
		t.Errorf("release.yml %s (#1171)", msg)
	}
}

// digestPinnedRe matches an image reference that ends in a full sha256 digest.
var digestPinnedRe = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

// envOperandRe matches an operand that is only a variable: $NAME or ${NAME}.
var envOperandRe = regexp.MustCompile(`^\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?$`)

// unpinnedReleaseOperands returns one message for each docker create/run image
// operand that is not pinned by digest, either literally or through a
// top-level env variable whose value is.
func unpinnedReleaseOperands(operands []string, env map[string]string) []string {
	var bad []string
	for _, op := range operands {
		ref := strings.Trim(op, `"'`)
		if m := envOperandRe.FindStringSubmatch(ref); m != nil {
			val, ok := env[m[1]]
			if !ok {
				bad = append(bad, fmt.Sprintf("runs %s, which is not a top-level env image", op))
			} else if !digestPinnedRe.MatchString(val) {
				bad = append(bad, fmt.Sprintf("runs %s = %s without a @sha256 digest", op, val))
			}
			continue
		}
		if !digestPinnedRe.MatchString(ref) {
			bad = append(bad, fmt.Sprintf("runs %s without a @sha256 digest", op))
		}
	}
	return bad
}

// releaseValueOptions are the docker create/run options that take their value
// as the next token when written without "=".
var releaseValueOptions = map[string]bool{
	"-w": true, "-e": true, "-v": true, "-u": true,
	"--platform": true, "--name": true, "--entrypoint": true, "--user": true,
	"--network": true, "--mount": true, "--workdir": true, "--env": true,
}

// releaseImageOperands returns the image operand of every docker create and
// docker run command in a workflow body: the first token after the options.
// Backslash-continued lines are joined first, and tokens are split on blanks
// outside quotes, $( ) and ${{ }}, so an option value such as
// -e X="$(date -u +%Y)" is one token.
func releaseImageOperands(body string) ([]string, error) {
	var commands []string
	var cur strings.Builder
	for _, line := range nonCommentLines(body) {
		trimmed := strings.TrimRight(line, " \t")
		if strings.HasSuffix(trimmed, `\`) {
			cur.WriteString(strings.TrimSuffix(trimmed, `\`))
			cur.WriteString(" ")
			continue
		}
		cur.WriteString(trimmed)
		commands = append(commands, cur.String())
		cur.Reset()
	}
	if cur.Len() > 0 {
		commands = append(commands, cur.String())
	}
	var operands []string
	for _, cmd := range commands {
		for _, verb := range []string{"docker create", "docker run"} {
			rest := cmd
			for {
				i := strings.Index(rest, verb)
				if i < 0 {
					break
				}
				rest = rest[i+len(verb):]
				op, err := firstOperand(shellTokens(rest))
				if err != nil {
					return nil, fmt.Errorf("%s: %w", strings.TrimSpace(cmd), err)
				}
				operands = append(operands, op)
			}
		}
	}
	return operands, nil
}

// firstOperand skips docker options and returns the first operand.
func firstOperand(tokens []string) (string, error) {
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if strings.HasPrefix(tok, "-") {
			if !strings.Contains(tok, "=") && releaseValueOptions[tok] {
				i++
			}
			continue
		}
		return tok, nil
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
		case c == ')' || c == '}':
			if depth > 0 {
				depth--
			}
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

// releaseEnvImageRe matches an env value that looks like an image reference.
var releaseEnvImageRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*(:[A-Za-z0-9._-]+)?(@sha256:[0-9a-f]+)?$`)

// releaseEnvImages returns the workflow's top-level env keys whose values look
// like image references.
func releaseEnvImages(body string) map[string]string {
	images := map[string]string{}
	inEnv := false
	for _, line := range nonCommentLines(body) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			inEnv = strings.TrimSpace(line) == "env:"
			continue
		}
		if !inEnv || strings.HasPrefix(line, "   ") {
			continue
		}
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if releaseEnvImageRe.MatchString(val) && (strings.Contains(val, ":") || strings.Contains(val, "@")) {
			images[key] = val
		}
	}
	return images
}

func TestReleaseImageOperandsCatchABareTag(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	body := strings.Join([]string{
		"env:",
		"  TRIVY_IMAGE: aquasec/trivy:0.76.0" + digest,
		"jobs:",
		"  scan:",
		"    steps:",
		"      - run: |",
		"          CID=$(docker create \\",
		`            -e X="$(date -u +%Y)" \`,
		"            --platform=${{ matrix.platform }} \\",
		`            "$TRIVY_IMAGE" image)`,
		"          CID=$(docker create aquasec/trivy:0.76.0 image \\",
		"            --input /tmp/scan.tar)",
		"          docker run --rm -v /tmp:/tmp golang:1.27" + digest + " true",
	}, "\n")
	operands, err := releaseImageOperands(body)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`"$TRIVY_IMAGE"`, "aquasec/trivy:0.76.0", "golang:1.27" + digest}
	if !slices.Equal(operands, want) {
		t.Fatalf("operands = %q; want %q", operands, want)
	}
	env := releaseEnvImages(body)
	if env["TRIVY_IMAGE"] != "aquasec/trivy:0.76.0"+digest {
		t.Fatalf("env images = %v; want TRIVY_IMAGE pinned", env)
	}
	bad := unpinnedReleaseOperands(operands, env)
	if len(bad) != 1 || !strings.Contains(bad[0], "aquasec/trivy:0.76.0 ") {
		t.Errorf("unpinned = %q; want only the bare aquasec/trivy:0.76.0 operand", bad)
	}
}

// TestTheReleaseImageCheckCatchesATag proves the image and socket checks
// catch the forms they guard against and pass the forms they allow.
func TestTheReleaseImageCheckCatchesATag(t *testing.T) {
	for _, tc := range []struct {
		line   string
		pinned bool
	}{
		{"aquasec/trivy:latest image \\", false},
		{"golang:1.27-bookworm \\", false},
		{"TRIVY_IMAGE: aquasec/trivy:0.76.0@sha256:" + strings.Repeat("a", 64), true},
	} {
		m := releaseImageRefRe.FindStringSubmatch(tc.line)
		if m == nil {
			t.Fatalf("%q: no image reference found", tc.line)
		}
		if got := m[3] != ""; got != tc.pinned {
			t.Errorf("%q: pinned=%v, want %v", tc.line, got, tc.pinned)
		}
	}
	for _, line := range []string{
		"-v /var/run/docker.sock:/var/run/docker.sock \\",
		"--volume=/run/docker.sock:/var/run/docker.sock",
		"      - /var/run/docker.sock:/var/run/docker.sock",
		"--mount type=bind,src=/var/run/docker.sock,dst=/var/run/docker.sock \\",
		"--mount=type=bind,source=/run/docker.sock,target=/var/run/docker.sock",
		"--mount type=bind,source=/run/docker.sock,target=/var/run/docker.sock",
		"        source: /var/run/docker.sock",
	} {
		if !dockerSocketMountRe.MatchString(line) {
			t.Errorf("the socket check misses %q", line)
		}
	}
	for _, line := range []string{
		"for s in /var/run/docker.sock /run/docker.sock; do",
		"--mount type=volume,src=cache,dst=/root/.cache",
	} {
		if dockerSocketMountRe.MatchString(line) {
			t.Errorf("the socket check flags %q, which mounts nothing", line)
		}
	}
}
