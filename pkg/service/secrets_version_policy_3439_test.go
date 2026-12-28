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

package service

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func newSecretsService3439(t *testing.T) (*secretsService, *secrets.Manager) {
	t.Helper()
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	require.NoError(t, err)
	return newSecretsService(mgr, newMockLogger()), mgr
}

// GetSecretVersion refuses a disabled version with Forbidden, as GetSecret
// does, and never returns its payload (go-quicbaas#3439).
func TestSecretsService_GetSecretVersion_DisabledIsForbidden(t *testing.T) {
	t.Parallel()
	svc, _ := newSecretsService3439(t)
	ctx := tenantctx.WithSystem(context.Background())

	_, err := svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "db", Name: "db", Data: []byte("one")})
	require.NoError(t, err)
	_, err = svc.UpdateSecretStatus(ctx, &UpdateSecretStatusRequest{SecretID: "db", Status: SecretStatusDisabled})
	require.NoError(t, err)

	resp, err := svc.GetSecretVersion(ctx, &GetSecretVersionRequest{SecretID: "db", Version: 2})
	require.Nil(t, resp)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "GetSecretVersion of a disabled version = %v, want a QBError", err)
	require.Equal(t, errors.ErrForbidden, qbErr.Code)

	// The version written before the secret was disabled still records
	// status=enabled; it is refused too, on both read verbs, because the
	// secret is disabled.
	resp, err = svc.GetSecretVersion(ctx, &GetSecretVersionRequest{SecretID: "db", Version: 1})
	require.Nil(t, resp)
	require.True(t, stderrors.As(err, &qbErr), "GetSecretVersion of an older version of a disabled secret = %v, want a QBError", err)
	require.Equal(t, errors.ErrForbidden, qbErr.Code)
	got, err := svc.GetSecret(ctx, &GetSecretRequest{SecretID: "db", Version: 1})
	require.Nil(t, got)
	require.True(t, stderrors.As(err, &qbErr), "GetSecret of an older version of a disabled secret = %v, want a QBError", err)
	require.Equal(t, errors.ErrForbidden, qbErr.Code)

	// Re-enabled, the older version is readable again.
	_, err = svc.UpdateSecretStatus(ctx, &UpdateSecretStatusRequest{SecretID: "db", Status: SecretStatusEnabled})
	require.NoError(t, err)
	enabled, err := svc.GetSecretVersion(ctx, &GetSecretVersionRequest{SecretID: "db", Version: 1})
	require.NoError(t, err)
	require.Equal(t, []byte("one"), enabled.Version.Data)
}

// GetSecretVersion reports the version's stored creation time, the same on
// every read, not the time of the read (go-quicbaas#3439).
func TestSecretsService_GetSecretVersion_CreatedAtIsStored(t *testing.T) {
	t.Parallel()
	svc, _ := newSecretsService3439(t)
	ctx := tenantctx.WithSystem(context.Background())

	_, err := svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "db", Name: "db", Data: []byte("one")})
	require.NoError(t, err)

	first, err := svc.GetSecretVersion(ctx, &GetSecretVersionRequest{SecretID: "db", Version: 1})
	require.NoError(t, err)
	require.False(t, first.Version.CreatedAt.IsZero())
	time.Sleep(20 * time.Millisecond)
	second, err := svc.GetSecretVersion(ctx, &GetSecretVersionRequest{SecretID: "db", Version: 1})
	require.NoError(t, err)
	require.True(t, first.Version.CreatedAt.Equal(second.Version.CreatedAt),
		"CreatedAt moved between reads: %v then %v", first.Version.CreatedAt, second.Version.CreatedAt)

	versions, err := svc.ListSecretVersions(ctx, &ListSecretVersionsRequest{SecretID: "db"})
	require.NoError(t, err)
	require.Len(t, versions.Versions, 1)
	require.True(t, versions.Versions[0].CreatedAt.Equal(first.Version.CreatedAt))
}

// SetRotationPolicy persists every policy field and GetRotationPolicy
// restores them, RetainVersions included (go-quicbaas#3439). A custom
// rotation function is refused, since scheduled rotation runs none, and
// leaves no lambda behind.
func TestSecretsService_RotationPolicy_RoundTripsEveryField(t *testing.T) {
	t.Parallel()
	svc, _ := newSecretsService3439(t)
	ctx := tenantctx.WithSystem(context.Background())

	_, err := svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "db", Name: "db", Data: []byte("one")})
	require.NoError(t, err)
	_, err = svc.SetRotationPolicy(ctx, &SetRotationPolicyRequest{
		SecretID: "db",
		Policy:   &SecretRotationPolicy{Interval: time.Hour, RetainVersions: 3, RotationLambda: "fn"},
	})
	require.Error(t, err)
	_, err = svc.SetRotationPolicy(ctx, &SetRotationPolicyRequest{
		SecretID: "db",
		Policy:   &SecretRotationPolicy{Interval: 2 * time.Hour, RetainVersions: 5},
	})
	require.NoError(t, err)

	got, err := svc.GetRotationPolicy(ctx, &GetRotationPolicyRequest{SecretID: "db"})
	require.NoError(t, err)
	require.False(t, got.Policy.Enabled)
	require.Equal(t, 2*time.Hour, got.Policy.Interval)
	require.Equal(t, 5, got.Policy.RetainVersions)
	require.Empty(t, got.Policy.RotationLambda)
}

// rotatingManager commits a rotation between SetRotationPolicy's read and its
// conditional store, once, to model a concurrent writer.
type rotatingManager struct {
	*secrets.Manager
	rotate func()
	done   bool
}

func (m *rotatingManager) StoreVersionIfCurrent(ctx context.Context, path string, expected secrets.ReadVersion, data map[string][]byte, metadata map[string]string) (int, error) {
	if !m.done {
		m.done = true
		m.rotate()
	}
	return m.Manager.StoreVersionIfCurrent(ctx, path, expected, data, metadata)
}

// A rotation that commits after SetRotationPolicy read the secret is never
// overwritten by the setter's stale payload: the setter re-reads and writes
// the policy on top of the rotated value (go-quicbaas#3439).
func TestSecretsService_SetRotationPolicy_DoesNotRestoreSupersededValue(t *testing.T) {
	t.Parallel()
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	require.NoError(t, err)
	rm := &rotatingManager{Manager: mgr}
	svc := newSecretsService(rm, newMockLogger())
	ctx := tenantctx.WithSystem(context.Background())

	_, err = svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "db", Name: "db", Data: []byte("old")})
	require.NoError(t, err)
	rm.rotate = func() {
		_, rerr := svc.RotateSecret(ctx, &RotateSecretRequest{SecretID: "db", NewData: []byte("new")})
		require.NoError(t, rerr)
	}

	_, err = svc.SetRotationPolicy(ctx, &SetRotationPolicyRequest{
		SecretID: "db",
		Policy:   &SecretRotationPolicy{Interval: time.Hour, RetainVersions: 2},
	})
	require.NoError(t, err)
	require.True(t, rm.done)

	cur, err := svc.GetSecret(ctx, &GetSecretRequest{SecretID: "db"})
	require.NoError(t, err)
	require.Equal(t, []byte("new"), cur.Data, "the policy write restored the superseded payload")
	got, err := svc.GetRotationPolicy(ctx, &GetRotationPolicyRequest{SecretID: "db"})
	require.NoError(t, err)
	require.Equal(t, 2, got.Policy.RetainVersions)
}

// StoreVersionIfCurrent refuses a write whose expected version is no longer
// current with ErrVersionConflict, and stores it while it is.
func TestManager_StoreVersionIfCurrent_Conflict(t *testing.T) {
	t.Parallel()
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	require.NoError(t, err)
	ctx := context.Background()

	v1, err := mgr.StoreVersion(ctx, "p", map[string][]byte{"data": []byte("a")}, nil)
	require.NoError(t, err)
	lifetime, err := mgr.CurrentLifetime(ctx, "p")
	require.NoError(t, err)
	data, md, err := mgr.Get(ctx, "p")
	require.NoError(t, err)
	stale := secrets.ReadVersion{Version: v1, Data: data, Metadata: md, Lifetime: lifetime}
	_, err = mgr.StoreVersion(ctx, "p", map[string][]byte{"data": []byte("b")}, nil)
	require.NoError(t, err)

	_, err = mgr.StoreVersionIfCurrent(ctx, "p", stale, map[string][]byte{"data": []byte("stale")}, nil)
	require.ErrorIs(t, err, secrets.ErrVersionConflict)

	data, md, err = mgr.Get(ctx, "p")
	require.NoError(t, err)
	current := secrets.ReadVersion{Version: v1 + 1, Data: data, Metadata: md, Lifetime: lifetime}
	v3, err := mgr.StoreVersionIfCurrent(ctx, "p", current, map[string][]byte{"data": []byte("c")}, nil)
	require.NoError(t, err)
	require.Equal(t, v1+2, v3)
}
