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
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// imageLicense is the SPDX value every image label carries. It follows
// LICENSE (the GNU AGPL version 3) and the README, which name version 3.0 and
// do not say "or any later version".
const imageLicense = "AGPL-3.0-only"

// licensedDockerfiles are the Dockerfiles that must carry exactly one
// licence label.
var licensedDockerfiles = []string{
	"Dockerfile",
	"Dockerfile.cli",
	"Dockerfile.fips",
	"deployments/agents/claude-code/Dockerfile",
	"deployments/agents/codex/Dockerfile",
	"deployments/agents/opencode/Dockerfile",
	"deployments/agents/software-factory-worker/Dockerfile",
	"deployments/fleet-node/Dockerfile",
	"test/integration/containers/claude-code/Dockerfile",
	"test/integration/containers/codex/Dockerfile",
	"test/integration/containers/opencode/Dockerfile",
}

var licenseLabelValue = regexp.MustCompile(`(?:^|\s)org\.opencontainers\.image\.licenses=("[^"]*"|\S+)`)

// imageLicenseLabels returns every value given to
// org.opencontainers.image.licenses in a Dockerfile's text, on a LABEL line or
// a continuation line, ignoring comment lines.
func imageLicenseLabels(dockerfile string) []string {
	var values []string
	for _, line := range strings.Split(dockerfile, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		for _, m := range licenseLabelValue.FindAllStringSubmatch(trimmed, -1) {
			v := strings.TrimSuffix(m[1], "\\")
			values = append(values, strings.Trim(v, `"`))
		}
	}
	return values
}

func isDockerfileName(name string) bool {
	return name == "Dockerfile" || strings.HasPrefix(name, "Dockerfile.") || strings.HasSuffix(name, ".Dockerfile")
}

func TestImageLicenseLabels(t *testing.T) {
	counts := map[string]int{}
	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "examples":
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !isDockerfileName(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		values := imageLicenseLabels(readFile(t, path))
		counts[rel] = len(values)
		for _, v := range values {
			if v != imageLicense {
				t.Errorf("%s labels its image licence %q, want %q (LICENSE)", rel, v, imageLicense)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", repoRoot, err)
	}
	for _, f := range licensedDockerfiles {
		if n := counts[f]; n != 1 {
			t.Errorf("%s has %d org.opencontainers.image.licenses labels, want 1", f, n)
		}
	}
}

func TestImageLicenseLabelReader(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"quoted", "LABEL org.opencontainers.image.licenses=\"AGPL-3.0-only\"\n", []string{"AGPL-3.0-only"}},
		{"unquoted", "LABEL org.opencontainers.image.licenses=MIT\n", []string{"MIT"}},
		{"continuation", "LABEL a=b \\\n      org.opencontainers.image.licenses=\"Apache-2.0\" \\\n      c=d\n", []string{"Apache-2.0"}},
		{"two on one line", "LABEL org.opencontainers.image.licenses=\"A\" org.opencontainers.image.licenses=B\n", []string{"A", "B"}},
		{"commented out", "# LABEL org.opencontainers.image.licenses=\"MIT\"\nFROM scratch\n", nil},
		{"none", "FROM scratch\nLABEL a=b\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := imageLicenseLabels(tc.text); !slices.Equal(got, tc.want) {
				t.Errorf("imageLicenseLabels = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestLicenseFileIsAGPLv3: a change of licence fails here; imageLicense and
// the image labels must follow it.
func TestLicenseFileIsAGPLv3(t *testing.T) {
	license := readFile(t, filepath.Join(repoRoot, "LICENSE"))
	for _, want := range []string{"GNU AFFERO GENERAL PUBLIC LICENSE", "Version 3, 19 November 2007"} {
		if !strings.Contains(license, want) {
			t.Errorf("LICENSE does not contain %q; update imageLicense and every image label to the new licence", want)
		}
	}
}
