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

//go:build integration

package vector

import (
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// embeddedNode is the package's in-process node: the one TestMain started,
// or, when TestMain's environment did not enable embedded testing, the one
// sharedEmbedded starts for the first test that asks. A process holds one
// embedded node at a time, so every test reuses it, and TestMain stops it
// after the last test.
var embeddedNode struct {
	mu  sync.Mutex
	svc service.QuicBaaS
	srv *server.Server
}

// sharedEmbedded returns the package's in-process node, starting it with
// helpers.SetupEmbeddedServer when TestMain did not. The caller must have
// enabled embedded testing (QUICBAAS_EMBEDDED_ENABLED=true).
func sharedEmbedded(t *testing.T) (service.QuicBaaS, *server.Server) {
	t.Helper()
	embeddedNode.mu.Lock()
	defer embeddedNode.mu.Unlock()
	if embeddedNode.srv == nil {
		svc, srv, err := helpers.SetupEmbeddedServer()
		require.NoError(t, err, "start the package's embedded server")
		embeddedNode.svc, embeddedNode.srv = svc, srv
	}
	require.NotNil(t, embeddedNode.svc, "the embedded server's service")
	return embeddedNode.svc, embeddedNode.srv
}

// TestMain runs before all tests in this package.
func TestMain(m *testing.M) {
	// Boot embedded server for multi-protocol tests
	svc, srv, err := helpers.SetupEmbeddedServer()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: Failed to start embedded server: %v\n", err)
	}
	embeddedNode.svc, embeddedNode.srv = svc, srv

	code := m.Run()
	if err := helpers.ReleaseDataPlaneTenants(); err != nil {
		fmt.Fprintf(os.Stderr, "release data-plane tenants: %v\n", err)
	}

	// Cleanup
	embeddedNode.mu.Lock()
	srv = embeddedNode.srv
	embeddedNode.mu.Unlock()
	if srv != nil {
		helpers.TeardownEmbeddedServer(srv)
	}
	os.Exit(code)
}
