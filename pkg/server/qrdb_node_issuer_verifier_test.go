//go:build !integration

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

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A server without a node has no issuer verifier: it says so with an error, so
// a presented client certificate is refused and never passes unresolved.
func TestNodeIssuerVerifier_WithoutANodeIsAnError(t *testing.T) {
	verifier, err := (&Server{}).nodeIssuerVerifier()

	assert.Nil(t, verifier)
	var nodeErr *QRDBNodeError
	require.ErrorAs(t, err, &nodeErr)
	var unavailable *QRDBNodeClientUnavailableError
	require.ErrorAs(t, err, &unavailable)
}
