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

package credentials

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestReservedCredentialID_RoundTrip proves a reserved ID set on the context
// is the one the generator reads back.
func TestReservedCredentialID_RoundTrip(t *testing.T) {
	ctx := WithReservedCredentialID(context.Background(), "abc123")
	id, ok := ReservedCredentialID(ctx)
	require.True(t, ok)
	require.Equal(t, "abc123", id)
}

// TestReservedCredentialID_AbsentOrEmpty proves a context with no reserved ID,
// or an empty one, reports none, so the generator mints its own ID.
func TestReservedCredentialID_AbsentOrEmpty(t *testing.T) {
	id, ok := ReservedCredentialID(context.Background())
	require.False(t, ok)
	require.Empty(t, id)

	_, ok = ReservedCredentialID(WithReservedCredentialID(context.Background(), ""))
	require.False(t, ok, "an empty reserved ID must not count as reserved")
}
