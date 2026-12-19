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
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// agentImageDockerfiles are the agent images published to the registry and
// tagged by their pins (row agent-fleet, criterion 3). A tag names one build
// only while each Dockerfile installs exactly the pinned versions.
var agentImageDockerfiles = []string{
	filepath.Join(repoRoot, "deployments", "agents", "claude-code", "Dockerfile"),
	filepath.Join(repoRoot, "deployments", "agents", "codex", "Dockerfile"),
	filepath.Join(repoRoot, "deployments", "agents", "opencode", "Dockerfile"),
}

// agentImagePinArgs maps each version ARG an agent Dockerfile may declare to
// the file that pins it: versions.lock (KEY=VALUE) or toolchain.mk (KEY := VALUE).
var agentImagePinArgs = map[string]string{
	"CLAUDE_CODE_VERSION": "versions.lock",
	"CODEX_VERSION":       "versions.lock",
	"GOPLS_VERSION":       "toolchain.mk",
	"SERENA_VERSION":      "toolchain.mk",
	"OPENCODE_VERSION":    "toolchain.mk",
	"UV_VERSION":          "toolchain.mk",
	// The SHA-256 of each pinned opencode release tarball the image checks.
	"OPENCODE_SHA256_X86_64":  "toolchain.mk",
	"OPENCODE_SHA256_AARCH64": "toolchain.mk",
}

var (
	agentArgLine   = regexp.MustCompile(`^ARG\s+([A-Z0-9_]+_(?:VERSION|SHA256_[A-Z0-9_]+))(?:=(\S*))?\s*$`)
	agentPipSerena = regexp.MustCompile(`pip3? install[^\n]*\bserena\b`)
	agentUseOfArg  = regexp.MustCompile(`\$\{?([A-Z0-9_]+_(?:VERSION|SHA256_[A-Z0-9_]+))\b`)
	// agentPipedInstaller is a download piped straight into a shell: what
	// runs is whatever the server sent, never checked.
	agentPipedInstaller = regexp.MustCompile(`\b(?:curl|wget)\b[^|;&]*\|\s*(?:sudo\s+)?(?:bash|sh|ash)\b`)
	// agentFileDownload is a curl or wget that writes a file (-o / -O).
	agentFileDownload = regexp.MustCompile(`\bcurl\b[^;&|]*\s(?:-[A-Za-z]*o|--output)(?:\s|=)|\bwget\b[^;&|]*\s(?:-[A-Za-z]*O|--output-document)(?:\s|=)`)
)

// pinValues reads KEY<sep>VALUE lines from a pin file.
func pinValues(t *testing.T, path, sep string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, line := range strings.Split(readFile(t, path), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, sep); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// joinContinuations folds backslash-continued Dockerfile lines into one.
func joinContinuations(body string) []string {
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimRight(line, " \t")
		if strings.HasSuffix(trimmed, "\\") {
			cur.WriteString(strings.TrimSuffix(trimmed, "\\"))
			cur.WriteString(" ")
			continue
		}
		cur.WriteString(line)
		out = append(out, cur.String())
		cur.Reset()
	}
	return out
}

// agentImagePinProblems lists every way a Dockerfile body installs an
// unpinned version or declares a version ARG whose default is not the pin.
func agentImagePinProblems(body string, pins map[string]string) []string {
	var problems []string
	declared := map[string]bool{}
	for _, raw := range joinContinuations(body) {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		if strings.Contains(line, "@latest") {
			problems = append(problems, "installs @latest: "+line)
		}
		if agentPipSerena.MatchString(line) && !strings.Contains(line, "serena@${SERENA_VERSION}") {
			problems = append(problems, "installs serena without SERENA_VERSION: "+line)
		}
		if agentPipedInstaller.MatchString(line) {
			problems = append(problems, "pipes a download into a shell: "+line)
		}
		if agentFileDownload.MatchString(line) && !strings.Contains(line, "sha256sum -c") {
			problems = append(problems, "downloads a file without checking it with sha256sum -c: "+line)
		}
		if m := agentArgLine.FindStringSubmatch(line); m != nil {
			name, def := m[1], m[2]
			want, known := pins[name]
			switch {
			case known && !strings.Contains(line, "=") && declared[name]:
				// A stage re-declaring a global ARG inherits its pinned default.
			case !known:
				problems = append(problems, "ARG "+name+" has no pin in versions.lock or toolchain.mk")
			case def != want:
				problems = append(problems, "ARG "+name+"="+def+", want the pin "+want)
			default:
				declared[name] = true
			}
			continue
		}
		for _, m := range agentUseOfArg.FindAllStringSubmatch(line, -1) {
			if _, known := pins[m[1]]; known && !declared[m[1]] {
				problems = append(problems, "uses "+m[1]+" before an ARG declares it with the pin: "+line)
			}
		}
	}
	return problems
}

func agentImagePins(t *testing.T) map[string]string {
	t.Helper()
	lock := pinValues(t, filepath.Join(repoRoot, "deployments", "agents", "software-factory-worker", "versions.lock"), "=")
	mk := pinValues(t, filepath.Join(repoRoot, "pkg", "version", "toolchain.mk"), ":=")
	pins := map[string]string{}
	for name, src := range agentImagePinArgs {
		v := lock[name]
		if src == "toolchain.mk" {
			v = mk[name]
		}
		if v == "" {
			t.Fatalf("%s pins no %s", src, name)
		}
		pins[name] = v
	}
	return pins
}

// TestAgentImageDockerfilesPinned holds the claude-code, codex and opencode
// Dockerfiles to the pins: no @latest, no unversioned serena or opencode
// install, and every version ARG defaulting to its pin so a build with no
// build arguments (docker-compose.yml) installs the pinned versions.
func TestAgentImageDockerfilesPinned(t *testing.T) {
	pins := agentImagePins(t)
	for _, path := range agentImageDockerfiles {
		for _, p := range agentImagePinProblems(readFile(t, path), pins) {
			t.Errorf("%s: %s", path, p)
		}
	}
}

// TestAgentImagePinGateRefusesUnpinned shows the gate refuses each unpinned form.
func TestAgentImagePinGateRefusesUnpinned(t *testing.T) {
	pins := map[string]string{
		"GOPLS_VERSION":          "v0.24.0",
		"SERENA_VERSION":         "v2.1.0",
		"OPENCODE_VERSION":       "v2.4.4",
		"OPENCODE_SHA256_X86_64": "c70a43cb2fbbf9724aaba2c7fa47124f5af434f382083fab01508e08ed51c93c",
	}
	cases := map[string]string{
		"latest":         "RUN go install golang.org/x/tools/gopls@latest\n",
		"pip serena":     "RUN pip3 install --break-system-packages serena\n",
		"opencode bare":  "RUN curl -fsSL https://opencode.ai/install | bash \\\n    && opencode -v\n",
		"wrong default":  "ARG GOPLS_VERSION=v0.1.0\nRUN go install golang.org/x/tools/gopls@${GOPLS_VERSION}\n",
		"no default":     "ARG SERENA_VERSION\n",
		"undeclared use": "RUN go install golang.org/x/tools/gopls@${GOPLS_VERSION}\n",
		"curl to bash":   "RUN curl -fsSL https://example.com/install.sh | bash -s -- --version 1.0\n",
		"wget to sh":     "RUN wget -qO- https://example.com/install.sh | sh\n",
		"unchecked curl": "RUN curl -fsSL -o /tmp/t.tar.gz https://example.com/t.tar.gz \\\n    && tar -xzf /tmp/t.tar.gz\n",
		"wrong digest":   "ARG OPENCODE_SHA256_X86_64=0000000000000000000000000000000000000000000000000000000000000000\n",
	}
	for name, body := range cases {
		if len(agentImagePinProblems(body, pins)) == 0 {
			t.Errorf("%s: the gate accepted %q", name, body)
		}
	}
	oks := map[string]string{
		"pinned go install": "ARG GOPLS_VERSION=v0.24.0\nFROM golang AS b\nARG GOPLS_VERSION\nRUN go install golang.org/x/tools/gopls@${GOPLS_VERSION}\n",
		"verified download": "ARG OPENCODE_VERSION=v2.4.4\n" +
			"ARG OPENCODE_SHA256_X86_64=c70a43cb2fbbf9724aaba2c7fa47124f5af434f382083fab01508e08ed51c93c\n" +
			"FROM alpine AS installer\nARG OPENCODE_VERSION\nARG OPENCODE_SHA256_X86_64\n" +
			"RUN set -eu; \\\n" +
			"    [ -n \"${OPENCODE_SHA256_X86_64:-}\" ]; \\\n" +
			"    curl -fsSL -o /tmp/o.tar.gz \"https://example.com/${OPENCODE_VERSION}/o.tar.gz\"; \\\n" +
			"    echo \"${OPENCODE_SHA256_X86_64}  /tmp/o.tar.gz\" | sha256sum -c -; \\\n" +
			"    tar -xzf /tmp/o.tar.gz -C /tmp; \\\n" +
			"    install -m 0755 /tmp/opencode /usr/local/bin/opencode\n",
	}
	for name, body := range oks {
		if p := agentImagePinProblems(body, pins); len(p) != 0 {
			t.Errorf("%s: the gate refused a pinned body: %v", name, p)
		}
	}
}

// agentOpencodeDigests are the opencode digest ARGs: one per architecture the
// image builds on.
var agentOpencodeDigests = []string{"OPENCODE_SHA256_X86_64", "OPENCODE_SHA256_AARCH64"}

// agentOpencodeDigestProblems lists what the opencode Dockerfile lacks to
// check its download: a RUN that runs sha256sum -c against each
// architecture's digest ARG, and a check that fails when that ARG is empty.
func agentOpencodeDigestProblems(body string) []string {
	checks, emptyGuard := map[string]bool{}, map[string]bool{}
	for _, raw := range joinContinuations(body) {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		for _, d := range agentOpencodeDigests {
			if strings.Contains(line, "sha256sum -c") && strings.Contains(line, d) {
				checks[d] = true
			}
			if strings.Contains(line, `-z "${`+d) {
				emptyGuard[d] = true
			}
		}
	}
	var problems []string
	for _, d := range agentOpencodeDigests {
		if !checks[d] {
			problems = append(problems, "no RUN checks the download with sha256sum -c against "+d)
		}
		if !emptyGuard[d] {
			problems = append(problems, `no RUN fails when `+d+` is empty (-z "${`+d+`...}")`)
		}
	}
	return problems
}

// TestAgentImageOpencodeChecksDigest holds the opencode image to installing
// only a release tarball whose SHA-256 is the pin, never an unchecked one.
func TestAgentImageOpencodeChecksDigest(t *testing.T) {
	path := filepath.Join(repoRoot, "deployments", "agents", "opencode", "Dockerfile")
	for _, p := range agentOpencodeDigestProblems(readFile(t, path)) {
		t.Errorf("%s: %s", path, p)
	}
	unchecked := "RUN curl -fsSL -o /tmp/o.tar.gz https://example.com/o.tar.gz && tar -xzf /tmp/o.tar.gz\n"
	if len(agentOpencodeDigestProblems(unchecked)) != 2*len(agentOpencodeDigests) {
		t.Errorf("the digest check accepted an unchecked download: %q", unchecked)
	}
}
