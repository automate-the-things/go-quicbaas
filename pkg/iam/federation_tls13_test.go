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

package iam

import (
	"crypto/tls"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
)

// TestFederationManager_DefaultClientRefusesTLS12 proves the default client refuses an identity provider without TLS 1.3.
func TestFederationManager_DefaultClientRefusesTLS12(t *testing.T) {
	peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	manager, _, _, _, _, _ := setupTestFederationManager(t)
	peer.RequireClientRefuses(t, manager.httpClient)
}
