//go:build vector && qrdb_vector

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

package embedding

import (
	"context"
	"crypto/tls"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
)

// TestNPUProvider_DefaultClientRefusesTLS12 proves the default client refuses a sidecar without TLS 1.3.
func TestNPUProvider_DefaultClientRefusesTLS12(t *testing.T) {
	peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	p, err := NewNPUProvider(context.Background(), NPUConfig{BaseURL: peer.URL})
	if err != nil {
		t.Fatal(err)
	}
	peer.RequireClientRefuses(t, p.client)
}
