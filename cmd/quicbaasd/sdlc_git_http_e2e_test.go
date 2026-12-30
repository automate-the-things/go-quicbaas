//go:build integration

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

package main

import (
	"encoding/pem"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// factoryRepoHosts are the hosts a test git server listens on. The node's
// repo-host allowlist admits them, exactly as an operator admits its forge.
var factoryRepoHosts = []string{"127.0.0.1", "::1"}

// factoryRepoURLs maps a bare repository's path to the https URL its test
// git server serves it at.
var (
	factoryRepoURLsMu sync.Mutex
	factoryRepoURLs   = map[string]string{}
)

// serveFactoryRepo serves the bare repository at bare, which must live at
// <root>/<e2eOwner>/<e2eRepo>.git, over git smart HTTP on a TLS test server,
// and returns its https URL. A project must name its forge's <owner>/<repo>,
// so a file:// remote is not one the binding accepts. The server's
// certificate is trusted for every git this process starts (the scripted
// worker container runs on the host), and the server stops at the test's end.
func serveFactoryRepo(t *testing.T, bare string) string {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	require.NoError(t, err, "git is not on PATH")
	root := filepath.Dir(filepath.Dir(bare))
	require.Equal(t, filepath.Join(root, e2eOwner, e2eRepo+".git"), bare)
	// A push over HTTP needs receive-pack enabled when no user is
	// authenticated; the test server does not authenticate.
	out, err := exec.Command(gitBin, "-C", bare, "config", "http.receivepack", "true").CombinedOutput()
	require.NoError(t, err, "enabling receive-pack: %s", out)
	// git http-backend is a separate program; fail here, not after the
	// workers time out on a clone that exits 128.
	execPath, err := exec.Command(gitBin, "--exec-path").Output()
	require.NoError(t, err, "git --exec-path")
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	_, err = os.Stat(backend)
	require.NoError(t, err, "git-http-backend is missing at %s: on Alpine install the git-daemon package", backend)

	ts := httptest.NewTLSServer(&cgi.Handler{
		Path:       gitBin,
		Args:       []string{"http-backend"},
		Env:        []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"},
		InheritEnv: []string{"PATH", "HOME"},
	})
	t.Cleanup(ts.Close)

	caFile := filepath.Join(t.TempDir(), "git-server-ca.pem")
	require.NoError(t, os.WriteFile(caFile,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}), 0o600))
	t.Setenv("GIT_SSL_CAINFO", caFile)

	repoURL := ts.URL + "/" + e2eOwner + "/" + e2eRepo + ".git"
	factoryRepoURLsMu.Lock()
	factoryRepoURLs[bare] = repoURL
	factoryRepoURLsMu.Unlock()
	t.Cleanup(func() {
		factoryRepoURLsMu.Lock()
		delete(factoryRepoURLs, bare)
		factoryRepoURLsMu.Unlock()
	})
	return repoURL
}

// factoryRepoURL is the https URL serveFactoryRepo serves bare at.
func factoryRepoURL(t *testing.T, bare string) string {
	t.Helper()
	factoryRepoURLsMu.Lock()
	defer factoryRepoURLsMu.Unlock()
	repoURL, ok := factoryRepoURLs[bare]
	require.True(t, ok, "no git server serves %s", bare)
	return repoURL
}
