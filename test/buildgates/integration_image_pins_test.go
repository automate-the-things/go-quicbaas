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
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// integrationPinDockerfiles are the integration runner and node Dockerfiles
// whose every base image must be pinned by digest.
var integrationPinDockerfiles = []string{
	"test/integration/Dockerfile",
	"test/integration/Dockerfile.dev",
	"test/integration/Dockerfile.node",
}

// integrationPinComposeFiles lists the tracked docker-compose*.yml files under
// test/integration.
func integrationPinComposeFiles(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command("git", "-C", repoRoot, "ls-files", "test/integration").Output()
	if err != nil {
		t.Fatalf("git ls-files test/integration: %v", err)
	}
	var files []string
	for _, file := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if ok, _ := path.Match("docker-compose*.yml", path.Base(file)); ok {
			files = append(files, file)
		}
	}
	if len(files) < 10 {
		t.Fatalf("git ls-files listed %d integration compose files, want at least 10: %v", len(files), files)
	}
	return files
}

// imageTag returns the tag of an image reference: the text after the last
// ':' past the last '/', before any '@' digest; "" when there is none.
func imageTag(ref string) string {
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		ref = ref[i+1:]
	}
	if i := strings.LastIndex(ref, ":"); i >= 0 {
		return ref[i+1:]
	}
	return ""
}

// imagePinProblem describes why ref is not pinned, or returns "".
func imagePinProblem(ref string) string {
	if !strings.Contains(ref, "@sha256:") {
		return "is not pinned by @sha256 digest"
	}
	if imageTag(ref) == "latest" {
		return "uses the floating tag latest"
	}
	return ""
}

// dockerfilePinProblems reports every FROM whose image is not pinned by
// digest or uses the latest tag, and every @latest install.
func dockerfilePinProblems(name, body string) []string {
	var problems []string
	stages := map[string]bool{}
	for i, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, "@latest") {
			problems = append(problems, fmt.Sprintf("%s:%d: %q installs @latest; pin a version", name, i+1, line))
		}
		fields := strings.Fields(line)
		if !strings.EqualFold(fields[0], "FROM") {
			continue
		}
		var rest []string
		for _, f := range fields[1:] {
			if strings.HasPrefix(f, "--") && len(rest) == 0 {
				continue
			}
			rest = append(rest, f)
		}
		if len(rest) == 0 {
			continue
		}
		image := rest[0]
		// The stage is recorded after its image is checked, so a stage
		// cannot exempt its own FROM.
		if image != "scratch" && !stages[strings.ToLower(image)] {
			if p := imagePinProblem(image); p != "" {
				problems = append(problems, fmt.Sprintf("%s:%d: FROM %s %s", name, i+1, image, p))
			}
		}
		if len(rest) >= 3 && strings.EqualFold(rest[1], "AS") {
			stages[strings.ToLower(rest[2])] = true
		}
	}
	return problems
}

// composeImagePinProblems reports every image: value that is not pinned by
// digest or uses the latest tag; caller-set ${...} images are exempt.
func composeImagePinProblems(name, body string) []string {
	var problems []string
	for i, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "image:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, "image:"))
		value = strings.Trim(value, `"'`)
		if value == "" || strings.HasPrefix(value, "${") {
			continue
		}
		if p := imagePinProblem(value); p != "" {
			problems = append(problems, fmt.Sprintf("%s:%d: image %s %s", name, i+1, value, p))
		}
	}
	return problems
}

func TestIntegrationImagesArePinned(t *testing.T) {
	for _, file := range integrationPinDockerfiles {
		for _, p := range dockerfilePinProblems(file, readFile(t, filepath.Join(repoRoot, filepath.FromSlash(file)))) {
			t.Error(p)
		}
	}
	for _, file := range integrationPinComposeFiles(t) {
		for _, p := range composeImagePinProblems(file, readFile(t, filepath.Join(repoRoot, filepath.FromSlash(file)))) {
			t.Error(p)
		}
	}
}

func TestIntegrationImagePinProblems_Mutations(t *testing.T) {
	cases := []struct {
		name     string
		compose  bool
		body     string
		reported bool
	}{
		{"unpinned golang builder", false, "FROM golang:1.27.4-alpine AS b", true},
		{"alpine latest", false, "FROM alpine:latest", true},
		{"latest tag with digest", false, "FROM alpine:latest@sha256:ab", true},
		{"go install @latest", false, "RUN go install x/y@latest", true},
		{"compose ollama latest", true, "image: ollama/ollama:latest", true},
		{"compose registry no digest", true, "image: registry:2", true},
		{"compose quoted no digest", true, `image: "redis:7"`, true},
		{"pinned golang builder", false, "FROM golang:1.27.4-alpine@sha256:ab AS b", false},
		{"earlier stage", false, "FROM x@sha256:ab AS b\nFROM b", false},
		{"platform flag pinned", false, "FROM --platform=$BUILDPLATFORM alpine:3.25.0@sha256:ab", false},
		{"comment", false, "# FROM alpine:latest", false},
		{"go install pinned", false, "RUN go install x/y@v1.2.3", false},
		{"compose caller-set image", true, "image: ${QUICBAAS_IMAGE:-quicbaas:latest}", false},
		{"compose latest-dev digest", true, "image: cgr.dev/chainguard/minio:latest-dev@sha256:ab", false},
		{"compose registry port digest", true, "image: localhost:5000/x@sha256:ab", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var problems []string
			if tc.compose {
				problems = composeImagePinProblems("docker-compose.yml", tc.body)
			} else {
				problems = dockerfilePinProblems("Dockerfile", tc.body)
			}
			if got := len(problems) > 0; got != tc.reported {
				t.Errorf("%q: reported=%v, want %v (problems %v)", tc.body, got, tc.reported, problems)
			}
		})
	}
}
