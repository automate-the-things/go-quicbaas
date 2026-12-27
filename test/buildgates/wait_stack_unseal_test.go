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
	"sync"
	"testing"
)

// sealedNode answers the barrier routes as a node in its sealed window does:
// status prints body until the wanted call arrives, and asks for a credential
// after it, because the node is then unsealed and booted in full.
type sealedNode struct {
	body string
	want string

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
		_, _ = w.Write([]byte(n.body))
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

// TestWaitStackUnsealReadsTheInitializedFlag runs the unseal gate of
// wait_stack.sh against a local server. A sealed node says that it is
// initialised with a flag and gives no time, so the gate unseals on the flag;
// it initialises only a barrier that never was. A node of an older version
// gives the time and no flag, and is unsealed as well.
func TestWaitStackUnsealReadsTheInitializedFlag(t *testing.T) {
	const (
		unseal     = "/api/v1/barrier/unseal"
		initialize = "/api/v1/barrier/initialize"
	)
	cases := []struct {
		name string
		body string
		want string
	}{
		{"initialized without a time", `{"sealed":true,"initialized":true,"strategy":"","hardware_backed":false}`, unseal},
		{"initialized, older node", `{"sealed":true,"strategy":"passphrase","initialized_at":"2026-04-30T00:00:00Z"}`, unseal},
		{"not initialized", `{"sealed":true,"initialized":false,"strategy":"","hardware_backed":false}`, initialize},
		{"not initialized, zero time", `{"sealed":true,"initialized":false,"initialized_at":"0001-01-01T00:00:00Z"}`, initialize},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			node := &sealedNode{body: tc.body, want: tc.want}
			srv := httptest.NewServer(node)
			defer srv.Close()

			cmd := exec.Command("bash", filepath.Join(repoRoot, "test/integration/wait_stack.sh"),
				"unseal", "the node", "20", srv.URL)
			cmd.Env = append(os.Environ(), "WAIT_STACK_SEAL_PASSPHRASE=pass-0123456789",
				"WAIT_STACK_CA=", "QUICBAAS_INTEGRATION_CA_FILE=", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
			out, err := cmd.CombinedOutput()

			node.mu.Lock()
			defer node.mu.Unlock()
			if want := []string{tc.want}; !slices.Equal(node.posts, want) {
				t.Errorf("the gate called %v, want %v", node.posts, want)
			}
			if err != nil {
				t.Errorf("the gate failed: %v\noutput:\n%s", err, out)
			}
		})
	}
}
