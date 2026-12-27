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

package softwarefactoryworker

import (
	"slices"
	"strings"
	"testing"
)

// baseStageFrom opens the image's final stage, whose first `apt-get install`
// is the list of packages the image carries.
const baseStageFrom = "FROM debian:trixie-slim"

// baseAptPackages returns the package names the final stage's first
// `apt-get install` names, one per continuation line, or nil when the
// Dockerfile has no such stage or install.
func baseAptPackages(dockerfile string) []string {
	_, stage, found := strings.Cut(dockerfile, baseStageFrom)
	if !found {
		return nil
	}
	_, list, found := strings.Cut(stage, "apt-get install -y --no-install-recommends \\\n")
	if !found {
		return nil
	}
	var packages []string
	for line := range strings.Lines(list) {
		line = strings.TrimSpace(line)
		if name, last := strings.CutSuffix(line, "; \\"); last {
			return append(packages, name)
		}
		packages = append(packages, strings.TrimSpace(strings.TrimSuffix(line, "\\")))
	}
	return nil
}

// TestDockerfile_BaseImageCarriesJq proves jq is in the image's package list:
// release scripts run in a worker need it, starting with go-enclave's
// release.sh (go-quicbaas#1431).
func TestDockerfile_BaseImageCarriesJq(t *testing.T) {
	packages := baseAptPackages(string(Dockerfile))
	if len(packages) == 0 {
		t.Fatal("the Dockerfile's base apt-get install list was not found")
	}
	if !slices.Contains(packages, "jq") {
		t.Errorf("the image's apt list %v does not carry jq", packages)
	}
	if !strings.Contains(string(Dockerfile), "\nRUN jq --version\n") {
		t.Error("the Dockerfile does not assert jq --version after the sudo proof")
	}
}

func TestDockerfile_BaseImageCarriesGcovr(t *testing.T) {
	packages := baseAptPackages(string(Dockerfile))
	if len(packages) == 0 {
		t.Fatal("the Dockerfile's base apt-get install list was not found")
	}
	if !slices.Contains(packages, "gcovr") {
		t.Errorf("the image's apt list %v does not carry gcovr", packages)
	}
	if !strings.Contains(string(Dockerfile), "\nRUN gcovr --version\n") {
		t.Error("the Dockerfile does not assert gcovr --version after the sudo proof")
	}
}

// TestDockerfile_BaseImageCarriesNetbootTools proves file, cpio and wget are in
// the image's package list and asserted after the sudo proof:
// go-trusted-platform's netboot and iso tests run them (go-quicbaas#3117).
func TestDockerfile_BaseImageCarriesNetbootTools(t *testing.T) {
	packages := baseAptPackages(string(Dockerfile))
	if len(packages) == 0 {
		t.Fatal("the Dockerfile's base apt-get install list was not found")
	}
	for _, tool := range []string{"file", "cpio", "wget"} {
		if !slices.Contains(packages, tool) {
			t.Errorf("the image's apt list %v does not carry %s", packages, tool)
		}
		if !strings.Contains(string(Dockerfile), "\nRUN "+tool+" --version\n") {
			t.Errorf("the Dockerfile does not assert %s --version after the sudo proof", tool)
		}
	}
}

// TestDockerfile_BaseImageCarriesTheJDK proves the runtime stage installs the
// headless JDK at the pinned major (OPENJDK_MAJOR), from Debian's archive
// beside the other apt packages, rather than a hard-coded major the pin and
// its label could drift from.
func TestDockerfile_BaseImageCarriesTheJDK(t *testing.T) {
	packages := baseAptPackages(string(Dockerfile))
	if !slices.Contains(packages, `"openjdk-${OPENJDK_MAJOR}-jdk-headless"`) {
		t.Errorf("the image's apt list %v does not install the pinned headless JDK", packages)
	}
	if slices.Contains(packages, "openjdk-21-jdk-headless") {
		t.Error("the JDK major must come from OPENJDK_MAJOR, not be written into the apt list")
	}
}

// TestDockerfile_BaseImageCarriesPyYAML proves python3-yaml is in the image's
// package list and that the same RUN fails the build when `import yaml`
// fails: the template's build-gate tests import yaml (go-quicbaas#3657).
func TestDockerfile_BaseImageCarriesPyYAML(t *testing.T) {
	packages := baseAptPackages(string(Dockerfile))
	if len(packages) == 0 {
		t.Fatal("the Dockerfile's base apt-get install list was not found")
	}
	if !slices.Contains(packages, "python3-yaml") {
		t.Errorf("the image's apt list %v does not carry python3-yaml", packages)
	}
	_, stage, _ := strings.Cut(string(Dockerfile), baseStageFrom)
	_, install, found := strings.Cut(stage, "apt-get install -y --no-install-recommends \\\n")
	if !found {
		t.Fatal("the Dockerfile's base apt-get install was not found")
	}
	run, _, _ := strings.Cut(install, "\n\n")
	if !strings.HasSuffix(run, "; \\\n    python3 -c 'import yaml'") {
		t.Error("the base apt-get install RUN does not end with python3 -c 'import yaml'")
	}
}

// TestDockerfile_NodeWebStorageIsOffAfterTheNodeInstall pins #2391: Node 26's
// global localStorage shadows jsdom's, so the image must set
// NODE_OPTIONS=--no-experimental-webstorage, after Node is installed.
func TestDockerfile_NodeWebStorageIsOffAfterTheNodeInstall(t *testing.T) {
	text := string(Dockerfile)
	env := strings.Index(text, "\nENV NODE_OPTIONS=--no-experimental-webstorage\n")
	if env < 0 {
		t.Fatal("the Dockerfile does not set ENV NODE_OPTIONS=--no-experimental-webstorage")
	}
	install := strings.Index(text, `test "$(node --version)" = "${NODE_VERSION}"`)
	if install < 0 {
		t.Fatal("the Dockerfile's Node install step was not found")
	}
	if env < install {
		t.Error("ENV NODE_OPTIONS=--no-experimental-webstorage must come after the Node install")
	}
}

// TestProbes_ToolchainChecksJava proves the toolchain probe fails an image
// whose java is not the pinned major.
func TestProbes_ToolchainChecksJava(t *testing.T) {
	var script string
	for _, p := range Probes() {
		if p.Name == "toolchain, signing and every agent" {
			script = p.Script
		}
	}
	if script == "" {
		t.Fatal("the toolchain probe was not found")
	}
	for _, want := range []string{
		`java -version 2>&1 | head -1 | grep -qF "\"$EXPECTED_OPENJDK_MAJOR."`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the toolchain probe does not run %q", want)
		}
	}
}

// TestInstallProof_PackageIsNotInTheImage proves both install proofs install a
// package the image does not carry: an install of a package already present
// installs nothing and proves nothing (go-quicbaas#1431).
func TestInstallProof_PackageIsNotInTheImage(t *testing.T) {
	dockerfile := string(Dockerfile)
	packages := baseAptPackages(dockerfile)
	if len(packages) == 0 {
		t.Fatal("the Dockerfile's base apt-get install list was not found")
	}
	if slices.Contains(packages, installProofPackage) {
		t.Errorf("the image's apt list carries the install-proof package %q", installProofPackage)
	}
	if !strings.Contains(fullControlProbe, "--no-install-recommends "+installProofPackage+";") {
		t.Errorf("fullControlProbe does not install %q", installProofPackage)
	}
	for _, step := range []string{
		"apt-get install -y -q --no-install-recommends " + installProofPackage + "; \\",
		"apt-get purge -y -q --autoremove " + installProofPackage + "; \\",
	} {
		if !strings.Contains(dockerfile, step) {
			t.Errorf("the Dockerfile's sudo proof does not run %q", step)
		}
	}
}

// TestBaseAptPackages_ParsesAndRefuses proves the parser reads a well-formed
// list and returns nil for a Dockerfile without one, so the guards above
// cannot pass on an empty list.
func TestBaseAptPackages_ParsesAndRefuses(t *testing.T) {
	good := baseStageFrom + "\nRUN set -eux; \\\n    apt-get install -y --no-install-recommends \\\n        git \\\n        jq; \\\n    rm -rf /var/lib/apt/lists/*\n"
	if got := baseAptPackages(good); !slices.Equal(got, []string{"git", "jq"}) {
		t.Errorf("baseAptPackages(well-formed) = %v, want [git jq]", got)
	}
	for name, dockerfile := range map[string]string{
		"no final stage":    "FROM golang:trixie\nRUN apt-get install -y --no-install-recommends \\\n    jq; \\\n",
		"no install":        baseStageFrom + "\nRUN true\n",
		"unterminated list": baseStageFrom + "\nRUN apt-get install -y --no-install-recommends \\\n    jq \\\n",
	} {
		if got := baseAptPackages(dockerfile); got != nil {
			t.Errorf("%s: baseAptPackages = %v, want nil", name, got)
		}
	}
}
