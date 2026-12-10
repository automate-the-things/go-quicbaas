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
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The ai-native diff guard (pkg/sdlc/diff_guard.go) runs gitleaks on every
// pushed diff inside the worker's container and parks the task when the
// scanner is missing, so the image must carry it: pinned, checksum-verified,
// labelled and probed like gh.

var sha256HexPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestToolchainPins_CarryGitleaks(t *testing.T) {
	pins, err := ToolchainPins()
	if err != nil {
		t.Fatalf("ToolchainPins: %v", err)
	}
	if !strings.HasPrefix(pins.Gitleaks, "v") {
		t.Errorf("GITLEAKS_VERSION = %q, want a release tag starting with v", pins.Gitleaks)
	}
	for name, sum := range map[string]string{
		"GITLEAKS_SHA256_X86_64":  pins.GitleaksSHA256X86_64,
		"GITLEAKS_SHA256_AARCH64": pins.GitleaksSHA256Aarch64,
	} {
		if !sha256HexPattern.MatchString(sum) {
			t.Errorf("%s = %q, want 64 lowercase hex digits", name, sum)
		}
	}
}

func TestPins_ValidateNamesMissingGitleaks(t *testing.T) {
	pins := testPins()
	pins.Gitleaks, pins.GitleaksSHA256X86_64, pins.GitleaksSHA256Aarch64 = "", "", ""
	var missing *PinsMissingError
	if err := pins.Validate(); !errors.As(err, &missing) {
		t.Fatalf("Validate() = %v, want a PinsMissingError", err)
	}
	for _, want := range []string{"GITLEAKS_VERSION", "GITLEAKS_SHA256_X86_64", "GITLEAKS_SHA256_AARCH64"} {
		if !slices.Contains(missing.Missing, want) {
			t.Errorf("Validate() missing = %v, want %s named", missing.Missing, want)
		}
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

func TestDockerfile_VerifiesGitleaksChecksum(t *testing.T) {
	raw, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	dockerfile := string(raw)
	for _, want := range []string{
		"ARG GITLEAKS_VERSION",
		"ARG GITLEAKS_SHA256_X86_64",
		"ARG GITLEAKS_SHA256_AARCH64",
		`sum="$GITLEAKS_SHA256_X86_64"`,
		`sum="$GITLEAKS_SHA256_AARCH64"`,
		"https://github.com/gitleaks/gitleaks/releases/download/${GITLEAKS_VERSION}/$tarball",
		`echo "$sum  /tmp/$tarball" | sha256sum -c -; \` + "\n" + `    tar -xzf "/tmp/$tarball" -C "/tmp/gitleaks" gitleaks`,
		"install -m 0755 /tmp/gitleaks/gitleaks /usr/local/bin/gitleaks",
		"gitleaks version",
		LabelGitleaksVersion + `="${GITLEAKS_VERSION}"`,
	} {
		if !strings.Contains(dockerfile, want) {
			t.Errorf("the Dockerfile's gitleaks install is missing %q", want)
		}
	}
}

func TestDockerfile_WritesTheGuardsGitleaksConfig(t *testing.T) {
	raw, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	dockerfile := string(raw)
	dir := GitleaksGuardDir
	install := strings.Index(dockerfile, "install -m 0755 /tmp/gitleaks/gitleaks /usr/local/bin/gitleaks")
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
