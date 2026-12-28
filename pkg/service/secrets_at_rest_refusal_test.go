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
	"context"
	stderrors "errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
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
		{"WatchSecretsByPrefix", func(s *secretsService) error {
			ch, err := s.WatchSecretsByPrefix(secretsScopeCtx("t1"), &WatchSecretsRequest{Prefix: "app/"})
			if err != nil && ch != nil {
				return stderrors.New("a refused watch returned a channel")
			}
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			requireSealRefusal(t, tc.call(newUnsealedSecretsService(t)))
		})
	}
}

// serviceSecretsWithoutSeal stores a bound service "web", a service "old"
// whose binding was deleted, and a service "db" without a binding, then opens
// the same backend through a node that has no seal.
func serviceSecretsWithoutSeal(t *testing.T) (svc *secretsService, as func(id string) context.Context) {
	t.Helper()
	backend := secrets.NewMemoryBackend()
	sealed, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: backend})
	require.NoError(t, err)

	base := tenantctx.WithSystem(context.Background())
	tenantID, err := secretsScopedTenant(base, "", "test")
	require.NoError(t, err)
	seed := func(id string, meta map[string]string) {
		require.NoError(t, sealed.Store(base, secretsTenantScopedID(tenantID, id), map[string][]byte{"data": []byte("k-" + id)}, meta))
	}
	seed("services/web/binding", map[string]string{serviceBindingMeta: boundServiceIdentity})
	seed("services/web/app-config", nil)
	seed("services/old/binding", map[string]string{serviceBindingMeta: boundServiceIdentity})
	seed("services/old/app-config", nil)
	require.NoError(t, sealed.Delete(base, secretsTenantScopedID(tenantID, "services/old/binding")))
	seed("services/db/app-config", nil)
	for _, key := range []string{"svid", "tls"} {
		seed("services/db/"+key, nil)
	}

	unsealed, err := secrets.NewManager(&secrets.ManagerOptions{Backend: backend})
	require.NoError(t, err)
	return newSecretsService(unsealed, newMockLogger()), func(id string) context.Context {
		return auth.SubjectIntoContext(base, interfaces.Subject{ID: id, Authenticated: true})
	}
}

const boundServiceIdentity = "spiffe://example.org/tenant/acme/svc/web"

// cleanupCalls are the calls that read no secret value: they work without a
// seal, so that an operator can remove what an unsealed node stored.
var cleanupCalls = []struct {
	name string
	call func(s *secretsService, ctx context.Context, id string) error
}{
	{"list versions", func(s *secretsService, ctx context.Context, id string) error {
		resp, err := s.ListSecretVersions(ctx, &ListSecretVersionsRequest{SecretID: id})
		if err == nil && len(resp.Versions) != 1 {
			return fmt.Errorf("listed %d versions, want 1", len(resp.Versions))
		}
		return err
	}},
	{"delete", func(s *secretsService, ctx context.Context, id string) error {
		_, err := s.DeleteSecret(ctx, &DeleteSecretRequest{SecretID: id})
		return err
	}},
	{"destroy", func(s *secretsService, ctx context.Context, id string) error {
		_, err := s.DeleteSecret(ctx, &DeleteSecretRequest{SecretID: id, PermanentlyDelete: true})
		return err
	}},
}

func TestSecretsService_WithoutSealUnboundServiceCanBeCleanedUp(t *testing.T) {
	for _, tc := range cleanupCalls {
		t.Run(tc.name, func(t *testing.T) {
			svc, as := serviceSecretsWithoutSeal(t)
			require.NoError(t, tc.call(svc, as("operator"), "services/db/app-config"))
		})
		t.Run(tc.name+" a platform key", func(t *testing.T) {
			svc, as := serviceSecretsWithoutSeal(t)
			for _, key := range []string{"svid", "tls", "binding"} {
				requireBindingForbidden(t, tc.call(svc, as("operator"), "services/db/"+key), key)
			}
		})
	}
}

// TestSecretsService_WithoutSealBoundServiceStaysRefused: who a service is
// bound to cannot be read without a seal, so its secrets are refused to
// everyone, also when the binding's versions are deleted.
func TestSecretsService_WithoutSealBoundServiceStaysRefused(t *testing.T) {
	for _, tc := range cleanupCalls {
		for _, service := range []string{"web", "old"} {
			for _, id := range []string{boundServiceIdentity, "operator"} {
				t.Run(tc.name+" "+service+" as "+id, func(t *testing.T) {
					svc, as := serviceSecretsWithoutSeal(t)
					requireSealRefusal(t, tc.call(svc, as(id), "services/"+service+"/app-config"))
				})
			}
		}
	}
}

func TestSecretsService_WithoutSealUnboundServiceValuesStayRefused(t *testing.T) {
	const id = "services/db/app-config"
	svc, as := serviceSecretsWithoutSeal(t)

	got, err := svc.GetSecret(as("operator"), &GetSecretRequest{SecretID: id})
	requireSealRefusal(t, err)
	require.Nil(t, got)
	_, err = svc.StoreSecret(as("operator"), &StoreSecretRequest{SecretID: id, Name: "app-config", Data: []byte("v2")})
	requireSealRefusal(t, err)
}

// TestSecretsService_WithoutSealBindingLookupErrorStaysRefused: a binding
// whose versions cannot be listed is not taken for a missing one.
func TestSecretsService_WithoutSealBindingLookupErrorStaysRefused(t *testing.T) {
	svc, as := serviceSecretsWithoutSeal(t)
	svc.secretsManager = versionListFails{svc.secretsManager}
	requireSealRefusal(t, cleanupCalls[1].call(svc, as("operator"), "services/db/app-config"))
}

type versionListFails struct{ interfaces.SecretsManager }

func (versionListFails) ListVersions(context.Context, string) ([]*interfaces.SecretVersionMetadata, error) {
	return nil, stderrors.New("the store is not available")
}

// TestSecretsService_WithoutSealEndsARunningWatch: a refusal that shows up
// after the watch began closes the channel instead of leaving it silent.
func TestSecretsService_WithoutSealEndsARunningWatch(t *testing.T) {
	refusal := &qberrors.QBError{Code: qberrors.ErrPreconditionFailed, Op: "Manager", Err: secrets.ErrAtRestEncryptionRequired}
	tests := []struct {
		name string
		prep func(m *mockSecretsManager)
	}{
		{"on the poll's listing", func(m *mockSecretsManager) {
			var lists atomic.Int64
			m.listFn = func(context.Context, string) ([]string, error) {
				if lists.Add(1) == 1 {
					return nil, nil
				}
				return nil, refusal
			}
		}},
		{"on the read of a secret", func(m *mockSecretsManager) {
			m.listFn = func(context.Context, string) ([]string, error) { return []string{"app/db"}, nil }
			m.getFn = func(context.Context, string) (map[string][]byte, map[string]string, error) {
				return nil, nil, refusal
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mgr := newMockSecretsManager()
			tc.prep(mgr)
			ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
			defer cancel()
			ch, err := newSecretsService(mgr, newMockLogger()).WatchSecretsByPrefix(ctx, &WatchSecretsRequest{Prefix: "app/"})
			require.NoError(t, err)
			select {
			case change, open := <-ch:
				require.False(t, open, "unexpected change %+v", change)
			case <-time.After(5 * time.Second):
				t.Fatal("the watch stayed open after a seal refusal")
			}
		})
	}
}
