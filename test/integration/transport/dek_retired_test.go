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

//go:build integration

package transport_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
)

// TestDEKPathAddressedSurfaceRetired_Embedded is the embedded case of
// TestDEKPathAddressedSurfaceRetired (test/integration/cli, which runs no
// embedded transport): against a booted embedded node, a request for each of
// the eleven path-addressed DEK methods row #1653 retired (R4), under both
// service names the transport served them at, fails with the transport's
// typed unknown-method error. Before the retirement each request reached the
// node's own DEK store.
func TestDEKPathAddressedSurfaceRetired_Embedded(t *testing.T) {
	tr, err := embedded.New(testService)
	require.NoError(t, err, "embedded transport over the booted node")
	t.Cleanup(func() { _ = tr.Close() })

	methods := []string{
		"CreateDEK",
		"GetDEK",
		"ListDEKs",
		"RotateDEK",
		"DeleteDEK",
		"GetDEKStatus",
		"SetDefaultDEK",
		"SetDEKSafety",
		"ClearDEKSafety",
		"StartReencryption",
		"GetReencryptionProgress",
	}
	for _, svc := range []string{"quicbaas.KMS", "quicbaas.DEK"} {
		for _, method := range methods {
			_, err := tr.Request(context.Background(), svc, method, struct{}{})
			var unknown *embedded.UnknownMethodError
			require.True(t, errors.As(err, &unknown), "%s/%s: want *embedded.UnknownMethodError, got %T: %v", svc, method, err, err)
			assert.Equal(t, svc, unknown.Service, "%s/%s: service of the refusal", svc, method)
			assert.Equal(t, method, unknown.Method, "%s/%s: method of the refusal", svc, method)
		}
	}
}
