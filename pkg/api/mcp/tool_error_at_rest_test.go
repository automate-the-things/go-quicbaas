//go:build mcp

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
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// TestToolError_SealRequired: a secret refused because the node has no seal
// answers the precondition-failed code with the message naming the setting to
// change, not the generic server-failure sentence.
func TestToolError_SealRequired(t *testing.T) {
	refusal := &qberrors.QBError{Code: qberrors.ErrPreconditionFailed, Op: "Manager.Store", Err: secrets.ErrAtRestEncryptionRequired}
	err := fmt.Errorf("secrets_store: %w", refusal)

	msg := toolErrorMessage(nil, "secrets_store", err)
	require.Contains(t, msg, "seal.enabled")
	require.NotContains(t, msg, qberrors.ServerFailureMessage)
	require.Equal(t, mcptransport.MCPPreconditionFailed, toolErrorCode(err))
}
