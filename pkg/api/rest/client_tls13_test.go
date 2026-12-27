//go:build rest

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

package rest

import (
	"crypto/tls"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
)

// TestRESTClient_RefusesTLS12 proves the client refuses a server without TLS 1.3, by default and when the
// caller's configuration names TLS 1.2.
func TestRESTClient_RefusesTLS12(t *testing.T) {
	peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	log := testLogger(t)
	for name, opts := range map[string][]ClientOption{
		"default":              nil,
		"caller names TLS 1.2": {WithTLSConfig(&tls.Config{RootCAs: peer.Roots, MinVersion: tls.VersionTLS12})},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := NewRESTClient(peer.URL, log, opts...)
			if err != nil {
				t.Fatal(err)
			}
			peer.RequireClientRefuses(t, c.httpClient)
		})
	}
}
