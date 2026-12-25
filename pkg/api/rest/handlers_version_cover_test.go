//go:build rest

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/version"
)

// TestHandleVersion_ReturnsBuildInfo verifies that the open version endpoint
// responds 200 with a JSON body that always carries the daemon version string,
// without requiring authentication.
func TestHandleVersion_ReturnsBuildInfo(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/version", nil)
	rec := httptest.NewRecorder()

	server.HandleVersion(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("HandleVersion status = %d, want %d", rec.Code, http.StatusOK)
	}

	var resp VersionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode version response: %v", err)
	}

	if resp.Version == "" {
		t.Error("VersionResponse.Version is empty; expected the build version string")
	}
}


// TestHandleVersion_ReportsTheCommitStamps pins the release stamps of SPEC row
// reproducible-builds on the wire: scripts/release-build.sh stamps
// pkg/version with the full commit hash and the commit time in UTC, and GET
// /api/v1/version reports both exactly as stamped, not reformatted or
// shortened.
func TestHandleVersion_ReportsTheCommitStamps(t *testing.T) {
	const (
		commit    = "a8e9c3c2967b3674a4245c40b6db5aa079a05246"
		buildTime = "2026-12-22T13:56:24Z"
	)
	oldCommit, oldTime := version.GitCommit, version.BuildTime
	version.GitCommit, version.BuildTime = commit, buildTime
	t.Cleanup(func() { version.GitCommit, version.BuildTime = oldCommit, oldTime })

	server, _, cleanup := setupMockServer(t)
	defer cleanup()
	rec := httptest.NewRecorder()
	server.HandleVersion(rec, httptest.NewRequest(http.MethodGet, "/api/v1/version", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("HandleVersion status = %d, want %d", rec.Code, http.StatusOK)
	}
	var resp VersionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode version response: %v", err)
	}
	if resp.GitCommit != commit {
		t.Errorf("git_commit = %q, want the full commit hash %q", resp.GitCommit, commit)
	}
	if resp.BuildTime != buildTime {
		t.Errorf("build_time = %q, want the commit time %q", resp.BuildTime, buildTime)
	}
}
