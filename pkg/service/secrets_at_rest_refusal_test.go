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

package service

import (
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
)

// newUnsealedSecretsService builds a real secretsService over a Manager
// whose node has no seal configured: every secret read and write is refused.
func newUnsealedSecretsService(t *testing.T) *secretsService {
	t.Helper()
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{
		Backend: secrets.NewMemoryBackend(),
	})
	require.NoError(t, err)
	return newSecretsService(mgr, nil)
}

// requireSealRefusal asserts err is the Manager's seal refusal, returned
// unchanged: the outermost code is the precondition failure and the message
// names the setting to change.
func requireSealRefusal(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	require.ErrorIs(t, err, secrets.ErrAtRestEncryptionRequired)
	var qb *qberrors.QBError
	require.True(t, stderrors.As(err, &qb), "outermost error is not a QBError: %T", err)
	assert.Equal(t, qberrors.ErrPreconditionFailed, qb.Code)
	assert.Contains(t, err.Error(), "seal.enabled")
}

func TestSecretsService_WithoutSealRefusesWithPrecondition(t *testing.T) {
	const id = "app/db-password"
	tests := []struct {
		name string
		call func(s *secretsService) error
	}{
		{"StoreSecret", func(s *secretsService) error {
			_, err := s.StoreSecret(secretsScopeCtx("t1"), &StoreSecretRequest{SecretID: id, Name: id, Data: []byte("v")})
			return err
		}},
		{"GetSecret", func(s *secretsService) error {
			_, err := s.GetSecret(secretsScopeCtx("t1"), &GetSecretRequest{SecretID: id})
			return err
		}},
		{"ListSecrets", func(s *secretsService) error {
			_, err := s.ListSecrets(secretsScopeCtx("t1"), &ListSecretsRequest{Prefix: "app/"})
			return err
		}},
		{"GetSecretVersion", func(s *secretsService) error {
			_, err := s.GetSecretVersion(secretsScopeCtx("t1"), &GetSecretVersionRequest{SecretID: id, Version: 1})
			return err
		}},
		{"RollbackSecret", func(s *secretsService) error {
			_, err := s.RollbackSecret(secretsScopeCtx("t1"), &RollbackSecretRequest{SecretID: id, TargetVersion: 1})
			return err
		}},
		{"RotateSecret", func(s *secretsService) error {
			_, err := s.RotateSecret(secretsScopeCtx("t1"), &RotateSecretRequest{SecretID: id, NewData: []byte("v2")})
			return err
		}},
		{"SetRotationPolicy", func(s *secretsService) error {
			_, err := s.SetRotationPolicy(secretsScopeCtx("t1"), &SetRotationPolicyRequest{
				SecretID: id,
				Policy:   &SecretRotationPolicy{Enabled: true, Interval: 24 * time.Hour, RetainVersions: 3},
			})
			return err
		}},
		{"GetRotationPolicy", func(s *secretsService) error {
			_, err := s.GetRotationPolicy(secretsScopeCtx("t1"), &GetRotationPolicyRequest{SecretID: id})
			return err
		}},
		{"UpdateSecretStatus", func(s *secretsService) error {
			_, err := s.UpdateSecretStatus(secretsScopeCtx("t1"), &UpdateSecretStatusRequest{SecretID: id, Status: SecretStatusDisabled})
			return err
		}},
		{"GetSecretsByPrefix", func(s *secretsService) error {
			_, err := s.GetSecretsByPrefix(secretsScopeCtx("t1"), &GetSecretsByPrefixRequest{Prefix: "app/", IncludeData: true})
			return err
		}},
		{"EnsureSecret", func(s *secretsService) error {
			_, err := s.EnsureSecret(secretsScopeCtx("t1"), &EnsureSecretRequest{SecretID: id, Length: 32, Encoding: "base64"})
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			requireSealRefusal(t, tc.call(newUnsealedSecretsService(t)))
		})
	}
}
