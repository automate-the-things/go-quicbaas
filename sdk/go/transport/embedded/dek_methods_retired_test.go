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

package embedded

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// retiredDEKMethods are the eleven path-addressed DEK methods the embedded
// transport served under both quicbaas.KMS and quicbaas.DEK before row
// #1653 retired them (R4, owner decision 2026-12-09).
var retiredDEKMethods = []string{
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

// retiredDEKServices are the two service names the methods were served under.
var retiredDEKServices = []string{"quicbaas.KMS", "quicbaas.DEK"}

// TestEmbeddedHandlersHoldNoPathAddressedDEKMethod requires that neither
// handler table holds one of the retired DEK methods under either service
// name, and that the transport answers a request for each with its typed
// unknown-method error before it reaches the service.
func TestEmbeddedHandlersHoldNoPathAddressedDEKMethod(t *testing.T) {
	tr, err := New(&mockQuicBaaS{kmsService: &mockKMSService{}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	for _, svc := range retiredDEKServices {
		for _, method := range retiredDEKMethods {
			key := svc + "/" + method
			_, unary := unaryHandlers[key]
			assert.False(t, unary, "unary handler table still serves %s", key)
			_, stream := streamHandlers[key]
			assert.False(t, stream, "stream handler table still serves %s", key)

			_, err := tr.Request(context.Background(), svc, method, struct{}{})
			var unknown *UnknownMethodError
			require.True(t, errors.As(err, &unknown), "%s: want *UnknownMethodError, got %T: %v", key, err, err)
			assert.Equal(t, svc, unknown.Service, "%s: service of the refusal", key)
			assert.Equal(t, method, unknown.Method, "%s: method of the refusal", key)
		}
	}
}
