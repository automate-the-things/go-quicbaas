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
	"os/exec"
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
// assignments, with GO_BUILD_TAGS cleared so the caller's environment does not
// leak extra tags in.
func makeBuildTags(t *testing.T, args ...string) []string {
	t.Helper()
	cmdArgs := append([]string{"-s", "--no-print-directory", "print-BUILD_TAGS"}, args...)
	cmdArgs = append(cmdArgs, "GO_BUILD_TAGS=")
	cmd := exec.Command("make", cmdArgs...) // #nosec G204 -- fixed make binary, test-owned arguments
	cmd.Dir = repoRoot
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
