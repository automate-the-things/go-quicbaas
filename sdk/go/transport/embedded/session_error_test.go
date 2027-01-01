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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// A token store that fails while a session is ended answers a fixed text. The
// store's error is still found in the chain.
func TestSessionError_RevokeHidesAFailingStore(t *testing.T) {
	c := newCallerFixture(t)
	c.tokens.setFail(true)
	_, err := c.call(identityContext("alice", endTenant), verb(t, sessionServiceName+"/Revoke"), callerOwnID, "")
	require.ErrorIs(t, err, errEndTokenStore)
	assert.Equal(t, sdkerrors.CodeInternal, sdkerrors.Code(err))
	assert.Equal(t, "INTERNAL: quicbaas.IAM.Session/Revoke: the session request failed: cause withheld", err.Error())
	c.requireRecordKept(callerOwnID)
}
