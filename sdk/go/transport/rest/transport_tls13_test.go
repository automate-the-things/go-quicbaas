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

package rest

import (
	"crypto/tls"
	"net/http"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestTransport_RefusesTLS12 proves the transport refuses a server without TLS 1.3: with no TLS
// configuration, with one that names TLS 1.2, and with a supplied client that
// has no transport.
func TestTransport_RefusesTLS12(t *testing.T) {
	peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	for name, tc := range map[string]struct {
		tls  *tls.Config
		opts []Option
	}{
		"no TLS configuration": {},
		"caller names TLS 1.2": {tls: &tls.Config{RootCAs: peer.Roots, MinVersion: tls.VersionTLS12}},
		"supplied client":      {opts: []Option{WithHTTPClient(&http.Client{})}},
	} {
		t.Run(name, func(t *testing.T) {
			tr, err := New(&transport.Config{Address: peer.URL, TLSConfig: tc.tls}, tc.opts...)
			if err != nil {
				t.Fatal(err)
			}
			peer.RequireClientRefuses(t, tr.client)
		})
	}
}
