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

package platformtoken

import (
	"context"
	"crypto/tls"
	"net/http"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
)

// TestDefaultClientsRefuseTLS12 proves the JWKS and introspection clients refuse an issuer without TLS 1.3, and
// so does a supplied client that has no transport.
func TestDefaultClientsRefuseTLS12(t *testing.T) {
	peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	peer.RequireClientRefuses(t, newRemoteKeySource(peer.URL, nil, 0, nil).httpClient)
	for _, client := range []*http.Client{nil, {}} {
		_, err := NewIntrospectionLivenessChecker(peer.URL, client).CheckLiveness(context.Background(), "tok", &Claims{})
		peer.RequireRefused(t, err)
	}
}
