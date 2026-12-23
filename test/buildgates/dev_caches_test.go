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
	"regexp"
	"strings"
	"testing"
)

// The apt and npm WAN caches reach an image build as BuildKit secrets, never
// as build args: a build arg's value is recorded in the image history, which
// scripts/ci-image-history.sh forbids for runner and LAN addresses (#3162).
const (
	aptProxyMount     = "--mount=type=secret,id=devcache_apt_proxy"
	aptProxySecret    = "/run/secrets/devcache_apt_proxy"
	aptProxyConf      = "Acquire::http::Proxy"
	aptProxyRemove    = "rm -f /etc/apt/apt.conf.d/99devcache-proxy"
	npmRegistryMount  = "--mount=type=secret,id=devcache_npm_registry"
	npmRegistrySecret = "/run/secrets/devcache_npm_registry"
)

// devCacheExempt lists the Dockerfiles that do not take the dev caches, and why.
var devCacheExempt = map[string]string{
	// Published by .github/workflows/worker-image-variants.yml from GitHub-hosted runners,
	// which cannot reach the LAN caches; a published image is never built
	// through them.
	"deployments/agents/software-factory-worker/variants/go-xkms.Dockerfile":          "published variant",
	"deployments/agents/software-factory-worker/variants/trusted-firmware.Dockerfile": "published variant",
}

var (
	aptGetCall = regexp.MustCompile(`\bapt-get\b`)
	npmInstall = regexp.MustCompile(`\bnpm\s+(ci|install)\b`)
	heredocTag = regexp.MustCompile(`<<-?['"]?([A-Za-z_][A-Za-z0-9_]*)['"]?`)
)

func isDockerfile(file string) bool {
	base := path.Base(file)
	return base == "Dockerfile" || strings.HasPrefix(base, "Dockerfile.") || strings.HasSuffix(base, ".Dockerfile")
}

// runInstructions returns each RUN instruction of a Dockerfile with its
// continuation lines and heredoc body joined, comment lines dropped.
func runInstructions(dockerfile string) []string {
	lines := strings.Split(dockerfile, "\n")
	var runs []string
	for i := 0; i < len(lines); i++ {
		first := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(strings.ToUpper(first), "RUN ") {
			continue
		}
		parts := []string{first}
		cont := strings.HasSuffix(first, "\\")
		var tag string
		if m := heredocTag.FindStringSubmatch(first); m != nil {
			tag = m[1]
		}
		for (cont || tag != "") && i+1 < len(lines) {
			i++
			l := strings.TrimSpace(lines[i])
			if tag != "" {
				if l == tag {
					tag = ""
					cont = false
					continue
				}
				parts = append(parts, l)
				continue
			}
			if strings.HasPrefix(l, "#") {
				continue
			}
			parts = append(parts, l)
			cont = strings.HasSuffix(l, "\\")
			if m := heredocTag.FindStringSubmatch(l); m != nil {
				tag = m[1]
			}
		}
		runs = append(runs, strings.Join(parts, "\n"))
	}
	return runs
}

// devCacheProblems reports each RUN of the Dockerfile that runs apt-get
// without the apt cache, or npm ci/install without the npm registry cache.
func devCacheProblems(file, dockerfile string) []string {
	var problems []string
	for _, run := range runInstructions(dockerfile) {
		head := strings.SplitN(run, "\n", 2)[0]
		if locs := aptGetCall.FindAllStringIndex(run, -1); locs != nil {
			first, last := locs[0][0], locs[len(locs)-1][0]
			switch {
			case !strings.Contains(run, aptProxyMount):
				problems = append(problems, fmt.Sprintf("%s: %q runs apt-get without %s", file, head, aptProxyMount))
			case !before(run, aptProxySecret, first) || !before(run, aptProxyConf, first):
				problems = append(problems, fmt.Sprintf("%s: %q runs apt-get before writing %s from %s", file, head, aptProxyConf, aptProxySecret))
			case !strings.Contains(run[last:], aptProxyRemove):
				problems = append(problems, fmt.Sprintf("%s: %q leaves the apt proxy in the image (no %q after the last apt-get)", file, head, aptProxyRemove))
			}
		}
		if loc := npmInstall.FindStringIndex(run); loc != nil {
			switch {
			case !strings.Contains(run, npmRegistryMount):
				problems = append(problems, fmt.Sprintf("%s: %q runs npm without %s", file, head, npmRegistryMount))
			case !before(run, npmRegistrySecret, loc[0]):
				problems = append(problems, fmt.Sprintf("%s: %q runs npm before reading %s", file, head, npmRegistrySecret))
			}
		}
	}
	return problems
}

func before(s, sub string, at int) bool {
	i := strings.Index(s, sub)
	return i >= 0 && i < at
}

// Every tracked Dockerfile that runs apt-get or npm ci/install takes the
// fleet's apt and npm caches (#3162).
func TestEveryImageBuildUsesTheDevCaches(t *testing.T) {
	out, err := exec.Command("git", "-C", repoRoot, "ls-files").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	apt, npm := 0, 0
	for _, file := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if !isDockerfile(file) {
			continue
		}
		if _, ok := devCacheExempt[file]; ok {
			continue
		}
		body := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(file)))
		if aptGetCall.MatchString(body) {
			apt++
		}
		if npmInstall.MatchString(body) {
			npm++
		}
		for _, p := range devCacheProblems(file, body) {
			t.Error(p)
		}
	}
	if apt == 0 || npm == 0 {
		t.Fatalf("checked %d apt and %d npm Dockerfiles; want some of each", apt, npm)
	}
}

func TestDevCacheProblems_Mutations(t *testing.T) {
	aptOn := `if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \`
	npmOn := `if [ -s /run/secrets/devcache_npm_registry ]; then npm_config_registry="$(cat /run/secrets/devcache_npm_registry)"; export npm_config_registry; fi; \`
	good := "FROM debian\n" +
		"RUN --mount=type=secret,id=devcache_apt_proxy \\\n" +
		"    set -eu; \\\n" +
		"    " + aptOn + "\n" +
		"    # a comment line inside the RUN\n" +
		"    apt-get update; apt-get install -y git; \\\n" +
		"    rm -rf /var/lib/apt/lists/*; \\\n" +
		"    rm -f /etc/apt/apt.conf.d/99devcache-proxy\n" +
		"RUN --mount=type=secret,id=devcache_npm_registry \\\n" +
		"    set -e; \\\n" +
		"    " + npmOn + "\n" +
		"    npm install -g x\n" +
		"COPY <<'EOF' /x\napt-get install y\nEOF\n" +
		"RUN echo no caches needed\n"
	if p := devCacheProblems("good", good); p != nil {
		t.Fatalf("good Dockerfile: %v", p)
	}
	cases := map[string]string{
		"apt without mount":    strings.Replace(good, "RUN --mount=type=secret,id=devcache_apt_proxy \\", "RUN \\", 1),
		"apt without proxy":    strings.Replace(good, aptOn, "\\", 1),
		"apt proxy left":       strings.Replace(good, "rm -f /etc/apt/apt.conf.d/99devcache-proxy", "true", 1),
		"npm without mount":    strings.Replace(good, "RUN --mount=type=secret,id=devcache_npm_registry \\", "RUN \\", 1),
		"npm without registry": strings.Replace(good, npmOn, "\\", 1),
		"npm ci without cache": good + "RUN npm ci\n",
		"bare apt-get":         good + "RUN apt-get update && apt-get install -y curl\n",
		"heredoc apt-get":      good + "RUN <<EOF\napt-get update\nEOF\n",
	}
	// The proxy is written, but only after the first apt-get.
	cases["apt proxy too late"] = strings.Replace(strings.Replace(good, aptOn, "\\", 1), "apt-get update; ", "apt-get update; "+strings.TrimSuffix(aptOn, " \\")+" ", 1)
	for name, df := range cases {
		if p := devCacheProblems(name, df); len(p) == 0 {
			t.Errorf("%s: no problem reported", name)
		}
	}
}
