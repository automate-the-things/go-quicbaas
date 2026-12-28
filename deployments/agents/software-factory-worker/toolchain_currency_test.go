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
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/semver"

	"github.com/jeremyhahn/go-quicbaas/pkg/version"
)

const (
	nodeIndexURL     = "https://nodejs.org/dist/index.json"
	trivyLatestURL   = "https://github.com/aquasecurity/trivy/releases/latest"
	claudeDistTags   = "https://registry.npmjs.org/-/package/@anthropic-ai/claude-code/dist-tags"
	codexDistTags    = "https://registry.npmjs.org/-/package/@openai/codex/dist-tags"
	nodeUnreadable   = "UNREADABLE NODE_VERSION: no latest release from node"
	trivyUnreadable  = "UNREADABLE TRIVY_VERSION: no latest release from github aquasecurity/trivy"
	nodePreReleases  = `{"version":"v27.0.0-alpha.2","lts":false},{"version":"v27.0.0-rc.1","lts":false}`
	nodeStableTail   = `{"version":"v26.13.1","lts":false},{"version":"v26.13.0","lts":false}`
	trivyReleaseTag  = "https://github.com/aquasecurity/trivy/releases/tag/"
	currencyScript   = "check-toolchain-currency.sh"
	fakeCurlTemplate = `#!/usr/bin/env bash
for last; do :; done
printf '%s\n' "$last" >>"$CURL_FAKE_DIR/requests"
key="${last//[^A-Za-z0-9._-]/_}"
[ -f "$CURL_FAKE_DIR/$key" ] || exit 22
cat "$CURL_FAKE_DIR/$key"
`
)

// routeKeyUnsafe matches every byte the fake curl replaces in a URL to name
// the file holding that URL's response.
var routeKeyUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func routeKey(url string) string { return routeKeyUnsafe.ReplaceAllString(url, "_") }

// runCurrencyCheck runs check-toolchain-currency.sh on toolchain with a fake
// curl on PATH that answers each URL in routes with its body (for a GitHub
// releases/latest URL, the redirect URL) and fails every other request, so
// the check runs offline. It returns the exit code, the combined output and
// the URLs requested.
func runCurrencyCheck(t *testing.T, toolchain string, routes map[string]string) (code int, out string, requests []string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not on PATH")
	}
	fake := t.TempDir()
	all := map[string]string{
		claudeDistTags: `{"latest":"2.1.330","next":"2.2.0-beta.1"}`,
		codexDistTags:  `{"latest":"0.171.0"}`,
	}
	for url, body := range routes {
		all[url] = body
	}
	for url, body := range all {
		if err := os.WriteFile(filepath.Join(fake, routeKey(url)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(fakeCurlTemplate), 0o755); err != nil {
		t.Fatal(err)
	}
	mk := filepath.Join(t.TempDir(), "toolchain.mk")
	if err := os.WriteFile(mk, []byte(toolchain), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", currencyScript, mk)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CURL_FAKE_DIR="+fake,
		"CLAUDE_CODE_VERSION=2.1.330",
		"CODEX_VERSION=0.171.0",
	)
	b, err := cmd.CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("running %s: %v\n%s", currencyScript, err, b)
		}
		code = exitErr.ExitCode()
	}
	if r, err := os.ReadFile(filepath.Join(fake, "requests")); err == nil {
		requests = strings.Fields(string(r))
	}
	return code, string(b), requests
}

func wantCurrency(t *testing.T, code int, out string, wantCode int, contains []string, absent []string) {
	t.Helper()
	if code != wantCode {
		t.Errorf("exit code %d, want %d\n%s", code, wantCode, out)
	}
	for _, s := range contains {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q\n%s", s, out)
		}
	}
	for _, s := range absent {
		if strings.Contains(out, s) {
			t.Errorf("output contains %q\n%s", s, out)
		}
	}
}

// TestToolchainCurrency_NodeSkipsPreReleases checks that the Node pin is
// compared with the newest stable release, not the pre-releases index.json
// lists first.
func TestToolchainCurrency_NodeSkipsPreReleases(t *testing.T) {
	routes := map[string]string{nodeIndexURL: "[" + nodePreReleases + "," + nodeStableTail + "]"}
	t.Run("current", func(t *testing.T) {
		code, out, _ := runCurrencyCheck(t, "NODE_VERSION := v26.13.1\n", routes)
		wantCurrency(t, code, out, 0,
			[]string{"current    NODE_VERSION v26.13.1", "All 3 worker toolchain pins are current."},
			[]string{"v27.0.0"})
	})
	t.Run("behind", func(t *testing.T) {
		code, out, _ := runCurrencyCheck(t, "NODE_VERSION := v26.13.0\n", routes)
		wantCurrency(t, code, out, 1,
			[]string{"BEHIND     NODE_VERSION: pinned v26.13.0, latest v26.13.1"},
			[]string{"v27.0.0"})
	})
}

// TestToolchainCurrency_NodeIndexWithoutStableReleaseFailsClosed checks that
// an index with no stable release, or no index at all, is reported unreadable
// and fails the check.
func TestToolchainCurrency_NodeIndexWithoutStableReleaseFailsClosed(t *testing.T) {
	for _, c := range []struct {
		name   string
		routes map[string]string
	}{
		{"only pre-releases", map[string]string{nodeIndexURL: "[" + nodePreReleases + "]"}},
		{"no index", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, out, _ := runCurrencyCheck(t, "NODE_VERSION := v26.13.1\n", c.routes)
			wantCurrency(t, code, out, 1, []string{nodeUnreadable}, []string{"current    NODE_VERSION"})
		})
	}
}

// TestToolchainCurrency_TrivyPinIsChecked checks that the Trivy pin is
// compared with the latest GitHub release.
func TestToolchainCurrency_TrivyPinIsChecked(t *testing.T) {
	const pin = "TRIVY_VERSION := v0.76.2\n"
	t.Run("behind", func(t *testing.T) {
		code, out, requests := runCurrencyCheck(t, pin, map[string]string{trivyLatestURL: trivyReleaseTag + "v0.77.0"})
		wantCurrency(t, code, out, 1, []string{"BEHIND     TRIVY_VERSION: pinned v0.76.2, latest v0.77.0"}, nil)
		if !slices.Contains(requests, trivyLatestURL) {
			t.Errorf("requests %v lack %s", requests, trivyLatestURL)
		}
	})
	t.Run("current", func(t *testing.T) {
		code, out, _ := runCurrencyCheck(t, pin, map[string]string{trivyLatestURL: trivyReleaseTag + "v0.76.2"})
		wantCurrency(t, code, out, 0, []string{"current    TRIVY_VERSION v0.76.2"}, nil)
	})
	for _, c := range []struct {
		name   string
		routes map[string]string
	}{
		{"a redirect with no tag", map[string]string{trivyLatestURL: "https://github.com/aquasecurity/trivy/releases"}},
		{"no response", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, out, _ := runCurrencyCheck(t, pin, c.routes)
			wantCurrency(t, code, out, 1, []string{trivyUnreadable}, []string{"current    TRIVY_VERSION"})
		})
	}
}

// TestToolchainCurrency_EveryRepositoryPinHasASource runs the check on the
// repository's toolchain.mk offline: every pin must be checked against a
// source (unreadable here), none left unchecked.
func TestToolchainCurrency_EveryRepositoryPinHasASource(t *testing.T) {
	toolchain, err := os.ReadFile("../../../pkg/version/toolchain.mk")
	if err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCurrencyCheck(t, string(toolchain), nil)
	wantCurrency(t, code, out, 1, []string{trivyUnreadable, nodeUnreadable}, nil)
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "UNCHECKED") {
			t.Errorf("a pin has no source: %s", line)
		}
	}
}

// check-toolchain-currency.sh reads Node's newest release from the dist
// index, which lists the newest entry first and may start with prereleases.
// These tests drive `--latest node:` over fixture indexes, offline, through
// NODE_DIST_INDEX.
const toolchainCurrencyScript = "check-toolchain-currency.sh"

// writeNodeIndex writes a dist index shaped like nodejs.org/dist/index.json
// listing versions newest first, and returns its file:// URL.
func writeNodeIndex(t *testing.T, versions ...string) string {
	t.Helper()
	entries := make([]string, 0, len(versions))
	for _, v := range versions {
		entries = append(entries, `{"version":"`+v+`","date":"2026-11-01","files":["linux-x64"],"npm":"11.6.2","lts":false,"security":false}`)
	}
	path := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(path, []byte("[\n"+strings.Join(entries, ",\n")+"\n]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return "file://" + path
}

// latestNode runs `--latest node:` against index and returns its exit code
// and output.
func latestNode(t *testing.T, index string) (int, string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", toolchainCurrencyScript, "--latest", "node:")
	cmd.Env = append(os.Environ(), "NODE_DIST_INDEX="+index)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("running %s: %v\n%s", toolchainCurrencyScript, err, out)
	}
	return exitErr.ExitCode(), string(out)
}

// fixtureNPMLatest is the release the fixture registry reports for both agent
// CLIs, and the pin the full check is given for them.
const fixtureNPMLatest = "1.0.0"

// writeFixtureFile writes body at root/rel, creating its directories.
func writeFixtureFile(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// checkGosecPin runs the full check, offline, over a toolchain.mk holding
// only GOSEC_VERSION (and GOSEC_HELD_RELEASE when held is set), against a
// fixture module proxy reporting latest for gosec and a fixture npm registry
// for the two agent CLIs the script always checks.
func checkGosecPin(t *testing.T, pin, held, latest string) (int, string) {
	t.Helper()
	dir := t.TempDir()
	proxy := filepath.Join(dir, "proxy")
	registry := filepath.Join(dir, "registry")
	writeFixtureFile(t, proxy, "github.com/securego/gosec/v2/@latest", `{"Version":"`+latest+`"}`)
	for _, pkg := range []string{"@anthropic-ai/claude-code", "@openai/codex"} {
		writeFixtureFile(t, registry, "-/package/"+pkg+"/dist-tags", `{"latest":"`+fixtureNPMLatest+`"}`)
	}
	mk := "GOSEC_VERSION := " + pin + "\n"
	if held != "" {
		mk += "GOSEC_HELD_RELEASE := " + held + "\n"
	}
	toolchain := filepath.Join(dir, "toolchain.mk")
	if err := os.WriteFile(toolchain, []byte(mk), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", toolchainCurrencyScript, toolchain)
	cmd.Env = append(os.Environ(),
		"CLAUDE_CODE_VERSION="+fixtureNPMLatest,
		"CODEX_VERSION="+fixtureNPMLatest,
		"TOOLCHAIN_GOPROXY=file://"+proxy,
		"TOOLCHAIN_NPM_REGISTRY=file://"+registry,
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("running %s: %v\n%s", toolchainCurrencyScript, err, out)
	}
	return exitErr.ExitCode(), string(out)
}

// heldLine reports whether out has a held line naming name and release.
func heldLine(out, name, release string) bool {
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "held ") && strings.Contains(line, name) && strings.Contains(line, release) {
			return true
		}
	}
	return false
}

func TestToolchainCurrency_HeldPinPassesWhileTheHeldReleaseIsLatest(t *testing.T) {
	code, out := checkGosecPin(t, "v2.29.0", "v2.30.0", "v2.30.0")
	if code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out)
	}
	if !heldLine(out, "GOSEC_VERSION", "v2.30.0") {
		t.Errorf("no held line naming GOSEC_VERSION and v2.30.0\n%s", out)
	}
	if strings.Contains(out, "BEHIND") {
		t.Errorf("a held pin is reported BEHIND\n%s", out)
	}
}

func TestToolchainCurrency_HeldPinIsBehindPastTheHeldRelease(t *testing.T) {
	code, out := checkGosecPin(t, "v2.29.0", "v2.30.0", "v2.31.0")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "BEHIND     GOSEC_VERSION") {
		t.Errorf("no BEHIND line for GOSEC_VERSION\n%s", out)
	}
}

func TestToolchainCurrency_PinWithNoHoldIsBehind(t *testing.T) {
	code, out := checkGosecPin(t, "v2.29.0", "", "v2.30.0")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "BEHIND     GOSEC_VERSION") {
		t.Errorf("no BEHIND line for GOSEC_VERSION\n%s", out)
	}
}

func TestToolchainCurrency_HoldAtOrBelowThePinIsObsolete(t *testing.T) {
	code, out := checkGosecPin(t, "v2.30.0", "v2.30.0", "v2.30.0")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "OBSOLETE   GOSEC_HELD_RELEASE") {
		t.Errorf("no OBSOLETE line for GOSEC_HELD_RELEASE\n%s", out)
	}
}

// Every hold in the real toolchain.mk names a pin it holds back, and that pin
// sorts before the held release.
func TestToolchainCurrency_HoldsInToolchainMKHoldTheirPinBack(t *testing.T) {
	pins, err := version.Toolchain()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"GOSEC_HELD_RELEASE", "GOLANGCI_HELD_RELEASE", "SHELLCHECK_HELD_RELEASE"} {
		if _, ok := pins[want]; !ok {
			t.Errorf("toolchain.mk has no %s", want)
		}
	}
	for key, held := range pins {
		prefix, ok := strings.CutSuffix(key, "_HELD_RELEASE")
		if !ok {
			continue
		}
		pin, ok := pins[prefix+"_VERSION"]
		if !ok {
			t.Errorf("%s holds no pin: toolchain.mk has no %s_VERSION", key, prefix)
			continue
		}
		if !semver.IsValid(pin) || !semver.IsValid(held) {
			t.Errorf("%s_VERSION %q or %s %q is not a semantic version", prefix, pin, key, held)
			continue
		}
		if semver.Compare(pin, held) >= 0 {
			t.Errorf("%s_VERSION %s does not sort before %s %s", prefix, pin, key, held)
		}
	}
}

func TestToolchainCurrency_NodeSkipsPrereleases(t *testing.T) {
	index := writeNodeIndex(t, "v27.0.0-alpha.2", "v27.0.0-alpha.1", "v26.3.0", "v26.2.1", "v24.11.0")
	code, out := latestNode(t, index)
	if code != 0 {
		t.Fatalf("an index with stable releases exited %d, want 0:\n%s", code, out)
	}
	if got := strings.TrimSpace(out); got != "v26.3.0" {
		t.Fatalf("latest Node is %q, want the first stable release v26.3.0", got)
	}
}

func TestToolchainCurrency_NodeTakesTheFirstStableRelease(t *testing.T) {
	code, out := latestNode(t, writeNodeIndex(t, "v26.3.0", "v26.2.1"))
	if code != 0 || strings.TrimSpace(out) != "v26.3.0" {
		t.Fatalf("an index led by a stable release exited %d with %q, want 0 with v26.3.0", code, out)
	}
}

func TestToolchainCurrency_NodeWithNoStableReleaseFails(t *testing.T) {
	for name, index := range map[string]string{
		"only prereleases": writeNodeIndex(t, "v27.0.0-rc.1", "v27.0.0-alpha.1"),
		"empty":            writeNodeIndex(t),
		"missing":          "file://" + filepath.Join(t.TempDir(), "absent.json"),
	} {
		code, out := latestNode(t, index)
		if code == 0 {
			t.Errorf("an index with %s exited 0, want a failure:\n%s", name, out)
			continue
		}
		if strings.Contains(out, "v27") {
			t.Errorf("an index with %s printed a prerelease:\n%s", name, out)
		}
	}
}
