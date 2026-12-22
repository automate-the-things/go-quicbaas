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
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// cloudTags are the eight cloud service tags the umbrellas WITH_AWS, WITH_GCP
// and WITH_AZURE compose.
var cloudTags = []string{
	"awskms", "awss3", "glacier",
	"gcpkms", "gcpstorage",
	"azurekv", "azureblob", "azurearchive",
}

// makeBuildTags returns the Makefile's BUILD_TAGS for the given variable
// assignments only. It clears the caller's cloud settings (every WITH_*
// variable), GO_BUILD_TAGS and the make flags (MAKEFLAGS, MFLAGS, MAKELEVEL)
// from make's environment, since the Makefile reads them with ?= and an
// inherited value would leak extra tags in.
func makeBuildTags(t *testing.T, args ...string) []string {
	t.Helper()
	cmdArgs := append([]string{"-s", "--no-print-directory", "print-BUILD_TAGS"}, args...)
	cmdArgs = append(cmdArgs, "GO_BUILD_TAGS=")
	cmd := exec.Command("make", cmdArgs...) // #nosec G204 -- fixed make binary, test-owned arguments
	cmd.Dir = repoRoot
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "GO_BUILD_TAGS":
			return true
		}
		return strings.HasPrefix(name, "WITH_")
	})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make %s: %v\n%s", strings.Join(cmdArgs, " "), err, out)
	}
	return strings.Fields(string(out))
}

// TestCloudUmbrellas pins the umbrella form: unset leaves the service toggles in
// charge, 1 turns on every service of the provider, 0 forces every one off.
func TestCloudUmbrellas(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"no cloud variable", nil, nil},
		{"WITH_AWS=1", []string{"WITH_AWS=1"}, []string{"awskms", "awss3", "glacier"}},
		{"WITH_GCP=1", []string{"WITH_GCP=1"}, []string{"gcpkms", "gcpstorage"}},
		{"WITH_AZURE=1", []string{"WITH_AZURE=1"}, []string{"azurekv", "azureblob", "azurearchive"}},
		{"WITH_AWS=0 overrides the toggles", []string{"WITH_AWS=0", "WITH_AWS_KMS=1", "WITH_AWS_S3=1"}, nil},
		{"unset umbrella leaves the toggle in charge", []string{"WITH_AWS_KMS=1"}, []string{"awskms"}},
		{"WITH_AWSS3 alias", []string{"WITH_AWSS3=1"}, []string{"awss3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tags := makeBuildTags(t, tc.args...)
			for _, tag := range cloudTags {
				got := slices.Contains(tags, tag)
				want := slices.Contains(tc.want, tag)
				if got != want {
					t.Errorf("%v: tag %q present=%v, want %v (BUILD_TAGS: %v)", tc.args, tag, got, want, tags)
				}
			}
		})
	}
}

// TestCloudUmbrellas_IgnoresInheritedSettings pins that the helper does not
// pass the caller's cloud variables or make flags on to make: with them set,
// a run with no cloud variable still has no cloud tag.
func TestCloudUmbrellas_IgnoresInheritedSettings(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	t.Setenv("WITH_AWS", "1")
	t.Setenv("WITH_GCS", "1")
	t.Setenv("WITH_AZURE_KV", "1")
	t.Setenv("MAKEFLAGS", "-- WITH_GCP=1")
	tags := makeBuildTags(t)
	for _, tag := range cloudTags {
		if slices.Contains(tags, tag) {
			t.Errorf("tag %q leaked from the caller's environment (BUILD_TAGS: %v)", tag, tags)
		}
	}
}

// TestCheckCloudFree_PinsMinIOOff checks that every tag pass of the
// check-cloud-free recipe pins WITH_MINIO=0, so a caller's WITH_MINIO=1 (on the
// command line, in MAKEFLAGS or in the environment) cannot add the minio tag,
// whose AWS SDK dependency would fail the non-AWS passes.
func TestCheckCloudFree_PinsMinIOOff(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	b, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	inRecipe := false
	for line := range strings.SplitSeq(string(b), "\n") {
		if !inRecipe {
			inRecipe = strings.HasPrefix(line, "check-cloud-free:")
			continue
		}
		if !strings.HasPrefix(line, "\t") {
			break
		}
		_, rest, ok := strings.Cut(line, "print-BUILD_TAGS")
		if !ok {
			continue
		}
		rest, _, _ = strings.Cut(rest, `)"`)
		var assigns []string
		for _, f := range strings.Fields(rest) {
			if strings.HasPrefix(f, "WITH_") || strings.HasPrefix(f, "GO_BUILD_TAGS=") {
				assigns = append(assigns, f)
			}
		}
		calls = append(calls, assigns)
	}
	if len(calls) != 4 {
		t.Fatalf("check-cloud-free has %d print-BUILD_TAGS calls, want 4", len(calls))
	}

	t.Setenv("WITH_MINIO", "1")
	t.Setenv("MAKEFLAGS", "-- WITH_MINIO=1")
	for i, assigns := range calls {
		if !slices.Contains(assigns, "WITH_MINIO=0") {
			t.Errorf("check-cloud-free pass %d (%v) does not pin WITH_MINIO=0", i+1, assigns)
			continue
		}
		if tags := makeBuildTags(t, assigns...); slices.Contains(tags, "minio") {
			t.Errorf("check-cloud-free pass %d (%v) lists the minio tag: %v", i+1, assigns, tags)
		}

		// The caller's WITH_MINIO=1 stays in the environment here: the call's
		// own WITH_MINIO=0 must win over it.
		cmdArgs := append([]string{"-s", "--no-print-directory", "print-BUILD_TAGS"}, assigns...)
		cmd := exec.Command("make", cmdArgs...) // #nosec G204 -- fixed make binary, arguments from the repository Makefile
		cmd.Dir = repoRoot
		cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
			name, _, _ := strings.Cut(kv, "=")
			switch name {
			case "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "GO_BUILD_TAGS":
				return true
			}
			return false
		})
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make %s: %v\n%s", strings.Join(cmdArgs, " "), err, out)
		}
		if tags := strings.Fields(string(out)); slices.Contains(tags, "minio") {
			t.Errorf("check-cloud-free pass %d (%v) with WITH_MINIO=1 in the environment lists the minio tag: %v", i+1, assigns, tags)
		}
	}
}

// TestCheckCloudFree_RunsInLintCore pins check-cloud-free into lint-core, the
// target the CI Lint job runs on every event: wired only into lint-pre, the
// gate never ran in CI.
func TestCheckCloudFree_RunsInLintCore(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	out := makeDryRun(t, filepath.Join(repoRoot, "Makefile"), "lint-core", "GO_BUILD_TAGS=")
	if !strings.Contains(out, "scripts/cloudfreedeps") {
		t.Errorf("make -n lint-core does not run check-cloud-free (no scripts/cloudfreedeps in the recipe)\n%s", out)
	}
}
