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
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The names written into documents and records are under one domain,
// automatethethings.com (go-quicbaas#4336). This gate keeps the retired ones
// from coming back in the tracked Go, YAML and Markdown files.

// retiredNames are the starts of the names no longer written.
var retiredNames = []string{"quicbaas.io/", "org.letstrust.registry"}

// retiredNameFiles are the files that may hold a retired name, each with the
// reason. An entry that is no longer needed fails the gate.
var retiredNameFiles = map[string]string{
	"test/buildgates/retired_names_test.go": "this gate names what it looks for",

	"pkg/ociregistry/registry.go":              "recognises the annotations an earlier registry wrote: refuses its encrypted images, strips its signatures",
	"pkg/ociregistry/manifest_signing_test.go": "pushes the earlier registry's signature annotations to prove they are stripped",

	"pkg/server/abac_stored_policy_test.go": "a stored policy record an older build wrote, which must keep being evaluated",

	"pkg/iam/policy_api_version_test.go":                                "submits a retired apiVersion to prove the refusal",
	"pkg/api/grpc/server_iam_policy_api_version_test.go":                "submits a retired apiVersion over gRPC to prove the refusal",
	"pkg/api/mcp/tools_iam_policy_api_version_test.go":                  "submits a retired apiVersion over MCP to prove the refusal",
	"pkg/api/rest/iam_policy_api_version_test.go":                       "submits a retired apiVersion over REST to prove the refusal",
	"sdk/go/transport/embedded/handlers_iam_policy_api_version_test.go": "submits a retired apiVersion over the embedded transport to prove the refusal",
	"cmd/quicbaas/iam_policy_api_version_test.go":                       "gives the policy commands a retired apiVersion to prove the refusal",
}

// isReleaseNote reports whether file tells users what a release changed. A
// release note names what was replaced, so it is not read.
func isReleaseNote(file string) bool {
	return file == "CHANGELOG.md" || strings.HasPrefix(file, "changelog.d/")
}

// retiredNameHits returns, for each of files that holds a retired name, the
// first line that does, as "file:line: name".
func retiredNameHits(files []string, read func(string) ([]byte, error)) (map[string]string, error) {
	hits := map[string]string{}
	for _, file := range files {
		content, err := read(file)
		if errors.Is(err, fs.ErrNotExist) {
			// Tracked, but deleted in the work tree.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", file, err)
		}
		for _, name := range retiredNames {
			if at := bytes.Index(content, []byte(name)); at >= 0 {
				hits[file] = fmt.Sprintf("%s:%d: %s", file, bytes.Count(content[:at], []byte("\n"))+1, name)
				break
			}
		}
	}
	return hits, nil
}

// trackedTextFiles lists the tracked Go, YAML and Markdown files, nested
// modules and hidden directories included, without the release notes.
func trackedTextFiles(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command("git", "-C", repoRoot, "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	var files []string
	for _, file := range strings.Split(string(out), "\x00") {
		switch path.Ext(file) {
		case ".go", ".yaml", ".yml", ".md":
			if !isReleaseNote(file) {
				files = append(files, file)
			}
		}
	}
	// A listing cut short would pass with nothing read.
	if len(files) < 1000 {
		t.Fatalf("git ls-files listed %d Go, YAML and Markdown files, want at least 1000", len(files))
	}
	return files
}

func readTracked(file string) ([]byte, error) {
	return os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(file)))
}

func TestRetiredNames_OnlyInListedFiles(t *testing.T) {
	hits, err := retiredNameHits(trackedTextFiles(t), readTracked)
	if err != nil {
		t.Fatal(err)
	}
	var unlisted []string
	for file, hit := range hits {
		if _, listed := retiredNameFiles[file]; !listed {
			unlisted = append(unlisted, hit)
		}
	}
	sort.Strings(unlisted)
	for _, hit := range unlisted {
		t.Errorf("%s is a retired name: use the one under automatethethings.com", hit)
	}
	for file, reason := range retiredNameFiles {
		if reason == "" {
			t.Errorf("%s is listed without a reason", file)
		}
		if _, held := hits[file]; !held {
			t.Errorf("%s is listed (%s) but holds no retired name: remove the entry", file, reason)
		}
	}
}

// TestRetiredNames_FoundWhenPutBack puts each retired name back in a page and
// finds the gate reports it with its line, and that the names of today pass.
func TestRetiredNames_FoundWhenPutBack(t *testing.T) {
	pages := map[string]string{
		"policy.md":     "# Policy\n\napiVersion: iam.quicbaas.io/v1\n",
		"abac.yaml":     "apiVersion: abac.quicbaas.io/v1\n",
		"annotation.go": "package a\n\nconst signed = \"org.letstrust.registry.signed\"\n",
		"now.md": "apiVersion: iam.quicbaas.automatethethings.com/v1\n" +
			"com.automatethethings.quicbaas.registry.signed\n",
	}
	want := map[string]string{
		"policy.md":     "policy.md:3: quicbaas.io/",
		"abac.yaml":     "abac.yaml:1: quicbaas.io/",
		"annotation.go": "annotation.go:3: org.letstrust.registry",
	}
	files := []string{"deleted.md"}
	for file := range pages {
		files = append(files, file)
	}
	hits, err := retiredNameHits(files, func(file string) ([]byte, error) {
		content, ok := pages[file]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return []byte(content), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != len(want) {
		t.Errorf("hits = %v, want %v", hits, want)
	}
	for file, hit := range want {
		if hits[file] != hit {
			t.Errorf("hit in %s = %q, want %q", file, hits[file], hit)
		}
	}
}
