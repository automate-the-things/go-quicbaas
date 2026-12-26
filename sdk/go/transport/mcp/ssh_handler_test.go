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

package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"

	sshclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/ssh"
)

// TestIsMCPSSHService pins the routing predicate.
func TestIsMCPSSHService(t *testing.T) {
	assert.True(t, isMCPSSHService("SSH"))
	assert.True(t, isMCPSSHService(sshclient.ServiceName))
	assert.False(t, isMCPSSHService("quicbaas.Account"))
}
