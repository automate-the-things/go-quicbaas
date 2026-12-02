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
