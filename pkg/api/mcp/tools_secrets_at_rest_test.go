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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// TestSecretsTools_AtRestRefusesEveryValueOperation: each tool that reads or
// writes a value answers the precondition-failed code and names the settings
// to change.
func TestSecretsTools_AtRestRefusesEveryValueOperation(t *testing.T) {
	const id = "app/db-password"
	tools := []struct {
		tool string
		mock string
		args map[string]interface{}
	}{
		{"quicbaas_secrets_store", "StoreSecret", map[string]interface{}{"name": id, "data": "dg=="}},
		{"quicbaas_secrets_rotate", "RotateSecret", map[string]interface{}{"secret_id": id, "new_data": "dg=="}},
		{"quicbaas_secrets_rollback", "RollbackSecret", map[string]interface{}{"secret_id": id, "target_version": float64(1)}},
		{"quicbaas_secrets_ensure", "EnsureSecret", map[string]interface{}{"path": id, "length": float64(8), "encoding": secrets.EncodingHex}},
		{"quicbaas_secrets_get", "GetSecret", map[string]interface{}{"secret_id": id}},
		{"quicbaas_secrets_get_prefix", "GetSecretsByPrefix", map[string]interface{}{"prefix": "app/"}},
		{"quicbaas_secrets_list", "ListSecrets", map[string]interface{}{}},
		{"quicbaas_secrets_watch", "WatchSecretsByPrefix", map[string]interface{}{"prefix": "app/"}},
		{"quicbaas_secrets_set_rotation_policy", "SetRotationPolicy", map[string]interface{}{"secret_id": id, "policy": map[string]interface{}{"enabled": true}}},
		{"quicbaas_secrets_get_rotation_policy", "GetRotationPolicy", map[string]interface{}{"secret_id": id}},
		{"quicbaas_secrets_update_status", "UpdateSecretStatus", map[string]interface{}{"secret_id": id, "status": "disabled"}},
	}
	for _, tt := range tools {
		t.Run(tt.tool, func(t *testing.T) {
			registry, svc := newEnsureTestRegistry(t)
			refusal := &qberrors.QBError{Code: qberrors.ErrPreconditionFailed, Op: "Manager." + tt.mock, Err: secrets.ErrAtRestEncryptionRequired}
			svc.On(tt.mock, mock.Anything, mock.Anything).Return(nil, refusal).Once()

			_, err := registry.ExecuteTool(context.Background(), tt.tool, tt.args)

			require.ErrorIs(t, err, secrets.ErrAtRestEncryptionRequired)
			assert.Equal(t, mcptransport.MCPPreconditionFailed, toolErrorCode(err))
			message := toolErrorMessage(nil, tt.tool, err)
			assert.Contains(t, message, "seal.enabled")
			assert.Contains(t, message, "seal.strategy")
			svc.AssertExpectations(t)
		})
	}
}

// TestSecretsTools_AtRestCleanupWorks: the tools that list versions, delete
// and destroy reach the service and answer without an error.
func TestSecretsTools_AtRestCleanupWorks(t *testing.T) {
	const id = "app/db-password"

	t.Run("list versions", func(t *testing.T) {
		registry, svc := newEnsureTestRegistry(t)
		svc.On("ListSecretVersions", mock.Anything, &service.ListSecretVersionsRequest{SecretID: id}).
			Return(&service.ListSecretVersionsResponse{Versions: []*service.SecretVersion{{Version: 7}}}, nil).Once()
		out, err := registry.ExecuteTool(context.Background(), "quicbaas_secrets_versions", map[string]interface{}{"secret_id": id})
		require.NoError(t, err)
		assert.NotNil(t, out)
		svc.AssertExpectations(t)
	})

	for name, destroy := range map[string]bool{"delete": false, "destroy": true} {
		t.Run(name, func(t *testing.T) {
			registry, svc := newEnsureTestRegistry(t)
			svc.On("DeleteSecret", mock.Anything, &service.DeleteSecretRequest{SecretID: id, PermanentlyDelete: destroy}).
				Return(&service.DeleteSecretResponse{SecretID: id, Deleted: true}, nil).Once()
			out, err := registry.ExecuteTool(context.Background(), "quicbaas_secrets_delete", map[string]interface{}{"secret_id": id, "permanently_delete": destroy})
			require.NoError(t, err)
			assert.NotNil(t, out)
			svc.AssertExpectations(t)
		})
	}
}
