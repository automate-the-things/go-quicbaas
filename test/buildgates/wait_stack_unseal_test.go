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
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// sealedNode answers the barrier and health routes as a node in its sealed
// window does: until the wanted call arrives, status prints body and health
// answers 503 with the code SEALED. After it the node is unsealed and booted in
// full: status asks for a credential and health answers 200. A node with a
// status is sealed for good, and its status route answers that HTTP status.
type sealedNode struct {
	body   string
	want   string
	status int

	mu    sync.Mutex
	open  bool
	posts []string
}

func (n *sealedNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/barrier/status":
		if n.open {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if n.status != 0 {
			w.WriteHeader(n.status)
		}
		_, _ = w.Write([]byte(n.body))
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/health/live":
		if !n.open {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"barrier sealed","code":"SEALED"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"alive"}`))
	case r.Method == http.MethodPost:
		n.posts = append(n.posts, r.URL.Path)
		if r.URL.Path != n.want {
			w.WriteHeader(http.StatusConflict)
			return
		}
		n.open = true
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// runUnsealGate runs the unseal gate of wait_stack.sh against the node at url
// and returns its output.
func runUnsealGate(timeout, url string) ([]byte, error) {
	cmd := exec.Command("bash", filepath.Join(repoRoot, "test/integration/wait_stack.sh"),
		"unseal", "the node", timeout, url)
	cmd.Env = append(os.Environ(), "WAIT_STACK_SEAL_PASSPHRASE=pass-0123456789",
		"WAIT_STACK_CA=", "QUICBAAS_INTEGRATION_CA_FILE=", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
	return cmd.CombinedOutput()
}

// TestWaitStackUnsealDoesNotTrustTheStatusAlone runs the unseal gate against a
// node whose status route looks like that of a booted one while its health
// route answers SEALED. That node is sealed, so the gate must not pass, and it
// names both answers.
func TestWaitStackUnsealDoesNotTrustTheStatusAlone(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"asks for a credential", http.StatusUnauthorized, `{"error":"unauthorized"}`, "not-ready(status 401, live 503 SEALED)"},
		{"forbidden", http.StatusForbidden, `{"error":"forbidden"}`, "not-ready(status 403, live 503 SEALED)"},
		{"says unsealed", http.StatusOK, `{"sealed":false,"initialized":true}`, "not-ready(status sealed=false, live 503 SEALED)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(&sealedNode{status: tc.status, body: tc.body})
			defer srv.Close()

			out, err := runUnsealGate("2", srv.URL)
			if err == nil {
				t.Errorf("the gate counted a sealed node as ready\noutput:\n%s", out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("the output does not name %q:\n%s", tc.want, out)
			}
		})
	}
}

// TestWaitStackUnsealReadsTheInitializedFlag runs the unseal gate of
// wait_stack.sh against a local server. A sealed node says that it is
// initialised with a flag and gives no time, so the gate unseals on the flag.
// A barrier that never was cannot be initialised over the API: the gate then
// calls no route, fails and names the node. A node of an older version
// gives the time and no flag, and is unsealed as well. The cluster seal in the
// answer of quicbaasd is not sealed, which says nothing about the node.
func TestWaitStackUnsealReadsTheInitializedFlag(t *testing.T) {
	const (
		unseal           = "/api/v1/barrier/unseal"
		neverInitialised = ""
	)
	cases := []struct {
		name string
		body string
		want string
	}{
		{"initialized, with the cluster seal", `{"sealed":true,"initialized":true,"strategy":"","hardware_backed":false,"cluster_seal":{"active":false,"sealed":false,"epoch":0}}`, unseal},
		{"not initialized, with the cluster seal", `{"sealed":true,"initialized":false,"strategy":"","hardware_backed":false,"cluster_seal":{"active":false,"sealed":false,"epoch":0}}`, neverInitialised},
		{"initialized without a time", `{"sealed":true,"initialized":true,"strategy":"","hardware_backed":false}`, unseal},
		{"initialized, older node", `{"sealed":true,"strategy":"passphrase","initialized_at":"2026-04-30T00:00:00Z"}`, unseal},
		{"not initialized", `{"sealed":true,"initialized":false,"strategy":"","hardware_backed":false}`, neverInitialised},
		{"not initialized, zero time", `{"sealed":true,"initialized":false,"initialized_at":"0001-01-01T00:00:00Z"}`, neverInitialised},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			node := &sealedNode{body: tc.body, want: tc.want}
			srv := httptest.NewServer(node)
			defer srv.Close()

			out, err := runUnsealGate("20", srv.URL)

			node.mu.Lock()
			defer node.mu.Unlock()
			if tc.want == neverInitialised {
				if len(node.posts) != 0 {
					t.Errorf("the gate called %v, want no call", node.posts)
				}
				if err == nil {
					t.Error("the gate passed a node that was never initialised")
				}
				if want := srv.URL + ": its data directory was never initialised"; !strings.Contains(string(out), want) {
					t.Errorf("the output does not name %q:\n%s", want, out)
				}
				return
			}
			if want := []string{tc.want}; !slices.Equal(node.posts, want) {
				t.Errorf("the gate called %v, want %v", node.posts, want)
			}
			if err != nil {
				t.Errorf("the gate failed: %v\noutput:\n%s", err, out)
			}
		})
	}
}
