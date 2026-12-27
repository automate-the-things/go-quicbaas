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

package workerimage

import (
	"crypto/tls"
	"net/http"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
)

// TestNewNPMRegistry_RefusesTLS12 proves a nil client, and a client without a transport, refuse a registry without TLS 1.3.
func TestNewNPMRegistry_RefusesTLS12(t *testing.T) {
	peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	for _, client := range []*http.Client{nil, {}} {
		r, err := NewNPMRegistry(peer.URL, client)
		if err != nil {
			t.Fatal(err)
		}
		peer.RequireClientRefuses(t, r.client)
	}
}
