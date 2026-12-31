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
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// The ai-native diff guard (pkg/sdlc/diff_guard.go) runs gitleaks on every
// pushed diff inside the worker's container and parks the task when the
// scanner is missing, so the image must carry it: pinned, built from source
// with the dependency floors, labelled and probed like gh.

// gitleaksVulnerableModules are the modules gitleaks' own release links at
// versions with fixed CVEs (the trivy gate refused its v8.30.1 binary for
// them); each must have a floor the image's gitleaks build raises it to.
var gitleaksVulnerableModules = []string{
	"github.com/klauspost/compress",
	"golang.org/x/crypto",
	"golang.org/x/text",
}

func TestToolchainPins_CarryGitleaks(t *testing.T) {
	pins, err := ToolchainPins()
	if err != nil {
		t.Fatalf("ToolchainPins: %v", err)
	}
	if !strings.HasPrefix(pins.Gitleaks, "v") {
		t.Errorf("GITLEAKS_VERSION = %q, want a release tag starting with v", pins.Gitleaks)
	}
	floors := strings.Fields(pins.ToolDependencyFloors)
	for _, module := range gitleaksVulnerableModules {
		if !slices.ContainsFunc(floors, func(floor string) bool { return strings.HasPrefix(floor, module+"@v") }) {
			t.Errorf("GO_TOOL_DEPENDENCY_FLOORS = %q has no floor for %s, which gitleaks links", pins.ToolDependencyFloors, module)
		}
	}
}

func TestPins_ValidateNamesMissingGitleaks(t *testing.T) {
	pins := testPins()
	pins.Gitleaks = ""
	var missing *PinsMissingError
	if err := pins.Validate(); !errors.As(err, &missing) {
		t.Fatalf("Validate() = %v, want a PinsMissingError", err)
	}
	if !slices.Contains(missing.Missing, "GITLEAKS_VERSION") {
		t.Errorf("Validate() missing = %v, want GITLEAKS_VERSION named", missing.Missing)
	}
}

func TestImageLabels_NameGitleaksVersion(t *testing.T) {
	var found bool
	for _, pin := range testPins().named() {
		if pin.buildArg == "GITLEAKS_VERSION" {
			found = true
			if pin.label != LabelGitleaksVersion || pin.value != testPins().Gitleaks {
				t.Errorf("GITLEAKS_VERSION maps to label %q value %q, want %q value %q",
					pin.label, pin.value, LabelGitleaksVersion, testPins().Gitleaks)
			}
		}
	}
	if !found {
		t.Fatal("named() has no GITLEAKS_VERSION build argument")
	}
	if got := testBuild().Labels()[LabelGitleaksVersion]; got != testPins().Gitleaks {
		t.Errorf("Labels()[%s] = %q, want %q", LabelGitleaksVersion, got, testPins().Gitleaks)
	}
}

func TestProbes_ExpectGitleaks(t *testing.T) {
	env := ProbeEnv(testBuild())
	if got, want := env[EnvExpectedGitleaks], strings.TrimPrefix(testPins().Gitleaks, "v"); got != want {
		t.Errorf("ProbeEnv()[%s] = %q, want %q (gitleaks reports its version without the v)", EnvExpectedGitleaks, got, want)
	}
	if !strings.Contains(toolchainProbe, "gitleaks version") || !strings.Contains(toolchainProbe, "$"+EnvExpectedGitleaks) {
		t.Errorf("the toolchain probe does not check `gitleaks version` against $%s", EnvExpectedGitleaks)
	}
}

// gitleaksInstall is the runtime stage's line that installs the gitleaks
// the toolchain stage built.
const gitleaksInstall = "COPY --from=toolchain --chown=root:root --chmod=0755 /toolchain/gitleaks/gitleaks /usr/local/bin/gitleaks"

func TestDockerfile_BuildsGitleaksFromSourceWithFloors(t *testing.T) {
	raw, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	dockerfile := string(raw)
	for _, want := range []string{
		"ARG GITLEAKS_VERSION",
		`[ -z "${GITLEAKS_VERSION:-}" ]`,
		`build_with_floors gitleaks "github.com/zricethezav/gitleaks/v8" "${GITLEAKS_VERSION}" "-X github.com/zricethezav/gitleaks/v8/version.Version=${GITLEAKS_VERSION#v}" "";`,
		`mv "${GOBIN}/gitleaks" /toolchain/gitleaks/gitleaks;`,
		gitleaksInstall,
		`test "$(gitleaks version | sed -e 's/^v//')" = "${GITLEAKS_VERSION#v}"`,
		LabelGitleaksVersion + `="${GITLEAKS_VERSION}"`,
	} {
		if !strings.Contains(dockerfile, want) {
			t.Errorf("the Dockerfile's gitleaks build is missing %q", want)
		}
	}
	if strings.Contains(dockerfile, "github.com/gitleaks/gitleaks/releases/download") {
		t.Error("the Dockerfile installs a gitleaks release binary, whose modules carry fixed CVEs; build it from source with the floors")
	}
	build := strings.Index(dockerfile, "build_with_floors gitleaks ")
	copied := strings.Index(dockerfile, gitleaksInstall)
	runtime := strings.Index(dockerfile, "\nFROM debian:")
	if build < 0 || runtime < 0 || copied < 0 || build > runtime || copied < runtime {
		t.Error("gitleaks must be built in the toolchain stage and copied into the runtime stage")
	}
}

func TestDockerfile_WritesTheGuardsGitleaksConfig(t *testing.T) {
	raw, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	dockerfile := string(raw)
	dir := GitleaksGuardDir
	install := strings.Index(dockerfile, gitleaksInstall)
	if install < 0 {
		t.Fatal("the Dockerfile does not install gitleaks")
	}
	after := dockerfile[install:]
	toml := strings.Index(after, "COPY <<'GITLEAKS_GUARD_TOML' "+dir+"/gitleaks.toml\n")
	if toml < 0 {
		t.Fatalf("the Dockerfile does not write %s/gitleaks.toml after the gitleaks install", dir)
	}
	body := after[toml:]
	end := strings.Index(body, "\nGITLEAKS_GUARD_TOML\n")
	if end < 0 || !strings.Contains(body[:end], "[extend]\nuseDefault = true") {
		t.Errorf("%s/gitleaks.toml does not extend gitleaks' built-in rules with useDefault = true", dir)
	}
	if end >= 0 && (strings.Contains(body[:end], "[allowlist") || strings.Contains(body[:end], "[[allowlists")) {
		t.Errorf("%s/gitleaks.toml allowlists something", dir)
	}
	for _, want := range []string{
		": > " + dir + "/.gitleaksignore",
		"gitleaks dir --no-banner --exit-code 1 --config " + dir + "/gitleaks.toml --gitleaks-ignore-path " + dir + " " + dir,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the Dockerfile's guard config block is missing %q", want)
		}
	}
}
