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
	"strings"
	"testing"
)

// trackedFiles lists the tracked files that match a git pathspec.
func trackedFiles(t *testing.T, pathspec string) []string {
	t.Helper()
	out, err := exec.Command("git", "-C", repoRoot, "ls-files", "--", pathspec).Output()
	if err != nil {
		t.Fatalf("git ls-files %s: %v", pathspec, err)
	}
	return strings.Fields(string(out))
}

// An orchestration example's run.sh writes the project its agents generate to
// output/, so nothing under output/ is source (#4069).
func TestOrchestrationExamples_TrackNoRunOutput(t *testing.T) {
	if len(trackedFiles(t, ":(glob)examples/orchestration/*/run.sh")) == 0 {
		t.Fatal("git ls-files listed no orchestration example")
	}
	if files := trackedFiles(t, ":(glob)examples/orchestration/*/output/**"); len(files) > 0 {
		t.Errorf("%d files of an example run's output are tracked, the first is %s", len(files), files[0])
	}
}

// api/openapi holds the document generated from the REST route table and no
// hand-written one, which nothing would check against the routes (#4069).
func TestOpenAPIDirectory_HoldsOnlyTheGeneratedDocument(t *testing.T) {
	const generated = "api/openapi/quicbaas-v1.yaml"
	files := trackedFiles(t, ":(glob)api/openapi/**/*.yaml")
	if len(files) != 1 || files[0] != generated {
		t.Errorf("api/openapi tracks the documents %v, want only %s", files, generated)
	}
}

// The module root is not a Go package: a test lives in the package it tests
// or under test/ (#4069).
func TestModuleRoot_HoldsNoGoFile(t *testing.T) {
	if files := trackedFiles(t, ":(glob)*.go"); len(files) > 0 {
		t.Errorf("the module root tracks Go files %v", files)
	}
}
