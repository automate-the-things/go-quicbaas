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
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// VerifyPlatformBearer has no answer without an identity provider, and takes a
// raw token only: an empty one or one with a second word is refused before any
// validation.
func TestServer_VerifyPlatformBearerRefusals(t *testing.T) {
	s := &Server{}
	for _, token := range []string{"", "one two"} {
		identity, err := s.VerifyPlatformBearer(context.Background(), token)
		require.Nil(t, identity)
		var header *PlatformBearerInvalidHeaderError
		require.ErrorAs(t, err, &header)
	}
	identity, err := s.VerifyPlatformBearer(context.Background(), "token")
	require.Nil(t, identity)
	var unavailable *PlatformBearerAuthUnavailableError
	require.ErrorAs(t, err, &unavailable)
}
