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
	"strings"
	"testing"
)

// TestRuntimeImageCarriesDockerCLIAndGit: the Dockerfile's runtime stage
// installs the docker CLI and git, which the daemon needs to run worker and
// train containers, and the image build runs both.
func TestRuntimeImageCarriesDockerCLIAndGit(t *testing.T) {
	dockerfile := readRepoFile(t, "Dockerfile")
	from := strings.LastIndex(dockerfile, "\nFROM ")
	if from == -1 {
		t.Fatal("Dockerfile has no FROM line for its runtime stage")
	}
	stage := dockerfile[from:]
	install := strings.Index(stage, "docker-cli git")
	dockerSmoke := strings.Index(stage, "docker --version")
	gitSmoke := strings.Index(stage, "git --version")
	if install < 0 {
		t.Fatalf("the runtime stage does not install docker-cli git")
	}
	if dockerSmoke < install {
		t.Errorf("the runtime stage does not run docker --version after installing the docker CLI")
	}
	if gitSmoke < install {
		t.Errorf("the runtime stage does not run git --version after installing git")
	}
}

// TestReleasedImagesStartANodeFromOneConfigFile (docs/SPEC.md, node-package,
// #3522): the released daemon images start `quicbaasd node` on
// /etc/quicbaas/config.yaml, outside the data volume, with no entrypoint
// script that could hold a second phase.
func TestReleasedImagesStartANodeFromOneConfigFile(t *testing.T) {
	for _, name := range []string{"Dockerfile", "Dockerfile.fips"} {
		dockerfile := readRepoFile(t, name)
		from := strings.LastIndex(dockerfile, "\nFROM ")
		if from == -1 {
			t.Fatalf("%s has no FROM line for its runtime stage", name)
		}
		var commands, entrypoints []string
		for line := range strings.SplitSeq(dockerfile[from:], "\n") {
			switch {
			case strings.HasPrefix(line, "CMD "):
				commands = append(commands, line)
			case strings.HasPrefix(line, "ENTRYPOINT "):
				entrypoints = append(entrypoints, line)
			}
		}
		if want := `CMD ["node", "--config", "/etc/quicbaas/config.yaml"]`; len(commands) != 1 || commands[0] != want {
			t.Errorf("%s: default command is %q; want %s", name, commands, want)
		}
		if want := `ENTRYPOINT ["quicbaasd"]`; len(entrypoints) != 1 || entrypoints[0] != want {
			t.Errorf("%s: entrypoint is %q; want %s", name, entrypoints, want)
		}
		created := false
		for _, run := range dockerfileRuns(dockerfile[from:]) {
			if strings.Contains(run, "mkdir -p ") && strings.Contains(run, " /etc/quicbaas ") {
				created = true
			}
		}
		if !created {
			t.Errorf("%s does not create /etc/quicbaas", name)
		}
	}
}

// TestIntegrationRunnerCarriesBuildx: the node-package image tests build the
// released image's runtime stage with a named build context, which only
// buildx takes, so the test-runner image installs it.
func TestIntegrationRunnerCarriesBuildx(t *testing.T) {
	for line := range strings.SplitSeq(readRepoFile(t, "test", "integration", "Dockerfile"), "\n") {
		if strings.TrimSpace(line) == "docker-cli-buildx \\" {
			return
		}
	}
	t.Error("test/integration/Dockerfile does not install docker-cli-buildx")
}

// TestIntegrationRunnerCarriesTheReleasedDockerfile: the node-package image
// tests build the repository's Dockerfile from inside the test-runner image,
// whose source tree is the build context .dockerignore leaves.
func TestIntegrationRunnerCarriesTheReleasedDockerfile(t *testing.T) {
	const name = "Dockerfile"
	excluded, by := false, ""
	for line := range strings.SplitSeq(readRepoFile(t, ".dockerignore"), "\n") {
		pattern := strings.TrimSpace(line)
		if pattern == "" || strings.HasPrefix(pattern, "#") {
			continue
		}
		pattern, keep := strings.CutPrefix(pattern, "!")
		match, err := filepath.Match(strings.TrimPrefix(pattern, "**/"), name)
		if err != nil {
			t.Fatalf(".dockerignore pattern %q: %v", line, err)
		}
		// The last pattern that matches decides.
		if match {
			excluded, by = !keep, line
		}
	}
	if excluded {
		t.Errorf(".dockerignore keeps %s out of the test-runner image (%q)", name, by)
	}
}
