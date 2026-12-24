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
	"strconv"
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

// afterWriteSecretsManager runs after just once, right after a conditional
// write: another writer landing between a rotation's write and its prune.
type afterWriteSecretsManager struct {
	*secrets.Manager
	after func()
}

func (m *afterWriteSecretsManager) StoreVersionIfCurrent(ctx context.Context, path string, expected secrets.ReadVersion, data map[string][]byte, metadata map[string]string) (int, error) {
	v, err := m.Manager.StoreVersionIfCurrent(ctx, path, expected, data, metadata)
	if after := m.after; after != nil && err == nil {
		m.after = nil
		after()
	}
	return v, err
}

// A rotation policy is written over the version it read: an update landing
// between the read and the write is kept, and the policy is applied on top.
func TestSecretsService_SetRotationPolicyKeepsAnInterleavedUpdate(t *testing.T) {
	t.Parallel()
	const path = "tenant/acme/db/policy"
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	wrapped := &interleavingSecretsManager{Manager: mgr}
	svc := newSecretsService(wrapped, newMockLogger())
	acme := tenantctx.WithTenant(context.Background(), "acme")
	storeWithPolicy(t, svc, acme, "db/policy", nil)

	sys := tenantctx.WithSystem(context.Background())
	wrapped.before = func() {
		require.NoError(t, mgr.Store(sys, path, map[string][]byte{"data": []byte("updated")}, rotationSpecMetadata()))
	}
	_, err = svc.SetRotationPolicy(acme, &SetRotationPolicyRequest{SecretID: "db/policy", Policy: &SecretRotationPolicy{
		Enabled: true, Interval: time.Hour, RetainVersions: 3,
	}})
	require.NoError(t, err)

	data, meta, err := mgr.Get(sys, path)
	require.NoError(t, err)
	assert.Equal(t, []byte("updated"), data["data"], "the interleaved update is not overwritten")
	assert.Equal(t, "true", meta[secretRotationEnabledKey], "the policy is applied over the update")
}

// TestSecretsService_UpdateSecretStatusKeepsAnInterleavedRotation: the
// scheduler rotates between the status edit's read and its write. The status
// write must not restore the deadline and value the rotation consumed: it is
// retried over the rotated record, and the secret is not due again.
func TestSecretsService_UpdateSecretStatusKeepsAnInterleavedRotation(t *testing.T) {
	t.Parallel()
	const path = "tenant/acme/db/status"
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	wrapped := &interleavingSecretsManager{Manager: mgr}
	svc := newSecretsService(wrapped, newMockLogger())
	acme := tenantctx.WithTenant(context.Background(), "acme")
	now := time.Now().UTC().Truncate(time.Second)
	storeWithPolicy(t, svc, acme, "db/status", &SecretRotationPolicy{Enabled: true, Interval: time.Hour, NextRotation: now.Add(-time.Minute)})

	sys := tenantctx.WithSystem(context.Background())
	var rotatedNext string
	var rotatedValue []byte
	wrapped.before = func() {
		result, rerr := svc.RotateDueSecrets(context.Background())
		require.NoError(t, rerr)
		require.Equal(t, 1, result.Rotated)
		data, meta, gerr := mgr.Get(sys, path)
		require.NoError(t, gerr)
		rotatedNext, rotatedValue = meta[secretRotationNextKey], data["data"]
	}
	resp, err := svc.UpdateSecretStatus(acme, &UpdateSecretStatusRequest{SecretID: "db/status", Status: SecretStatusDisabled})
	require.NoError(t, err)
	assert.Equal(t, SecretStatusDisabled, resp.NewStatus)

	data, meta, err := mgr.Get(sys, path)
	require.NoError(t, err)
	assert.Equal(t, string(SecretStatusDisabled), meta["status"], "the status is applied over the rotation")
	assert.Equal(t, rotatedNext, meta[secretRotationNextKey], "the consumed deadline is not restored")
	assert.Equal(t, rotatedValue, data["data"], "the rotated value is not replaced by the old one")

	result, err := svc.RotateDueSecrets(context.Background())
	require.NoError(t, err)
	assert.Zero(t, result.Rotated, "the secret does not rotate twice for one interval")
}

// TestSecretsService_SetRotationPolicyRefusesNegativeRetention: a negative
// retention count is refused before anything is written; readback would
// otherwise report zero while pruning applied the default.
func TestSecretsService_SetRotationPolicyRefusesNegativeRetention(t *testing.T) {
	svc, mgr := newRotationTestService(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")
	storeWithPolicy(t, svc, acme, "db/neg", nil)
	const path = "tenant/acme/db/neg"
	before, err := mgr.ListVersions(context.Background(), path)
	require.NoError(t, err)

	resp, err := svc.SetRotationPolicy(acme, &SetRotationPolicyRequest{SecretID: "db/neg", Policy: &SecretRotationPolicy{
		Enabled: true, Interval: time.Hour, RetainVersions: -1,
	}})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, qberrors.ErrInvalidInput, qberrors.Code(err), "got %v", err)

	after, err := mgr.ListVersions(context.Background(), path)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "a refused policy writes no version")
}

// A node with no scheduler refuses to enable a rotation policy, which it
// would store and never perform; disabling one is still allowed.
func TestSecretsService_SetRotationPolicyRefusedWithoutScheduler(t *testing.T) {
	t.Parallel()
	svc, mgr := newRotationTestService(t)
	svc.rotationUnscheduled = true
	acme := tenantctx.WithTenant(context.Background(), "acme")
	storeWithPolicy(t, svc, acme, "db/unscheduled", nil)

	_, err := svc.SetRotationPolicy(acme, &SetRotationPolicyRequest{SecretID: "db/unscheduled", Policy: &SecretRotationPolicy{
		Enabled: true, Interval: time.Hour,
	}})
	require.Error(t, err)
	assert.Equal(t, qberrors.ErrPreconditionFailed, qberrors.Code(err))
	var notScheduled *SecretRotationNotScheduledError
	assert.True(t, stderrors.As(err, &notScheduled))
	_, meta, err := mgr.Get(context.Background(), "tenant/acme/db/unscheduled")
	require.NoError(t, err)
	assert.Empty(t, meta[secretRotationEnabledKey], "no policy is stored")

	_, err = svc.SetRotationPolicy(acme, &SetRotationPolicyRequest{SecretID: "db/unscheduled", Policy: &SecretRotationPolicy{
		Enabled: false, Interval: time.Hour,
	}})
	require.NoError(t, err, "a disabled policy needs no scheduler")
}

// The facade built without a scheduler marks its secrets service so that
// enabling a policy is refused.
func TestQuicBaaS_SecretsWithoutSchedulerRefuseRotationPolicies(t *testing.T) {
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	svc := createTestService(t, func(b *serviceBuilder) {
		b.config.EnableScheduler = false
		b.secretsManager = mgr
	})
	t.Cleanup(func() { _ = svc.Close() })
	acme := tenantctx.WithTenant(context.Background(), "acme")
	_, err = svc.Secrets().StoreSecret(acme, &StoreSecretRequest{SecretID: "db/x", Name: "db/x", Data: []byte("v")})
	require.NoError(t, err)
	_, err = svc.Secrets().SetRotationPolicy(acme, &SetRotationPolicyRequest{SecretID: "db/x", Policy: &SecretRotationPolicy{
		Enabled: true, Interval: time.Hour,
	}})
	require.Error(t, err)
	assert.Equal(t, qberrors.ErrPreconditionFailed, qberrors.Code(err))
}

// A rotation prunes only after its own write: when another write lands
// between the rotation's write and its prune, nothing is pruned, so that
// writer's retention stands.
func TestSecretsService_RotationPruneSkippedAfterAnInterleavedWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		interleave bool
		wantLive   int
	}{
		{name: "no interleaved write prunes to the retention", interleave: false, wantLive: 2},
		{name: "an interleaved write skips the prune", interleave: true, wantLive: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const path = "tenant/acme/db/pruned"
			mgr, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
			require.NoError(t, err)
			wrapped := &afterWriteSecretsManager{Manager: mgr}
			svc := newSecretsService(wrapped, newMockLogger())
			acme := tenantctx.WithTenant(context.Background(), "acme")
			start := time.Now().UTC().Truncate(time.Second)
			policy := &SecretRotationPolicy{Enabled: true, Interval: time.Hour, NextRotation: start.Add(-time.Minute), RetainVersions: 1}
			storeWithPolicy(t, svc, acme, "db/pruned", policy)
			for i := 0; i < 2; i++ {
				_, err = svc.SetRotationPolicy(acme, &SetRotationPolicyRequest{SecretID: "db/pruned", Policy: policy})
				require.NoError(t, err)
			}
			if tc.interleave {
				wrapped.after = func() {
					_, err := svc.SetRotationPolicy(acme, &SetRotationPolicyRequest{SecretID: "db/pruned", Policy: &SecretRotationPolicy{
						Enabled: true, Interval: time.Hour, NextRotation: start.Add(time.Hour), RetainVersions: 10,
					}})
					require.NoError(t, err)
				}
			}

			data, meta, lifetime, err := svc.readSecretForWrite(context.Background(), path)
			require.NoError(t, err)
			sysCtx := secretsRotationWriteContext(auth.NewSystemContext(context.Background()), path)
			require.NoError(t, svc.rotateDueSecret(sysCtx, path, data, meta, lifetime, start))

			versions, err := mgr.ListVersions(context.Background(), path)
			require.NoError(t, err)
			live := 0
			for _, v := range versions {
				if !v.Deleted {
					live++
				}
			}
			assert.Equal(t, tc.wantLive, live)
		})
	}
}

// TestSecretsService_RotateSecretKeepsAnInterleavedScheduledRotation: the
// scheduler rotates between a manual rotation's read and its write. The
// manual write must not restore the deadline the scheduler advanced, and it
// reports the scheduled version as the one it replaced.
func TestSecretsService_RotateSecretKeepsAnInterleavedScheduledRotation(t *testing.T) {
	t.Parallel()
	const path = "tenant/acme/db/manual"
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	wrapped := &interleavingSecretsManager{Manager: mgr}
	svc := newSecretsService(wrapped, newMockLogger())
	acme := tenantctx.WithTenant(context.Background(), "acme")
	now := time.Now().UTC().Truncate(time.Second)
	storeWithPolicy(t, svc, acme, "db/manual", &SecretRotationPolicy{Enabled: true, Interval: time.Hour, NextRotation: now.Add(-time.Minute)})

	sys := tenantctx.WithSystem(context.Background())
	var rotatedNext, rotatedVersion string
	wrapped.before = func() {
		result, rerr := svc.RotateDueSecrets(context.Background())
		require.NoError(t, rerr)
		require.Equal(t, 1, result.Rotated)
		_, meta, gerr := mgr.Get(sys, path)
		require.NoError(t, gerr)
		rotatedNext, rotatedVersion = meta[secretRotationNextKey], meta[secretVersionKey]
	}
	resp, err := svc.RotateSecret(acme, &RotateSecretRequest{SecretID: "db/manual", NewData: []byte("operator-value")})
	require.NoError(t, err)
	assert.Equal(t, rotatedVersion, strconv.FormatUint(resp.OldVersion, 10), "the replaced version is the scheduled one")

	data, meta, err := mgr.Get(sys, path)
	require.NoError(t, err)
	assert.Equal(t, []byte("operator-value"), data["data"], "the manual value is stored")
	assert.Equal(t, rotatedNext, meta[secretRotationNextKey], "the advanced deadline is not restored")
	assert.Equal(t, strconv.FormatUint(resp.NewVersion, 10), meta[secretVersionKey])

	result, err := svc.RotateDueSecrets(context.Background())
	require.NoError(t, err)
	assert.Zero(t, result.Rotated, "the operator's value is not replaced by the next scan")
}

// TestSecretsService_RotateSecretRefusesAnUnconditionalManager: a manager
// that cannot condition its write is refused rather than written blind.
func TestSecretsService_RotateSecretRefusesAnUnconditionalManager(t *testing.T) {
	t.Parallel()
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	sys := tenantctx.WithSystem(context.Background())
	require.NoError(t, mgr.Store(sys, "tenant/acme/db/blind", map[string][]byte{"data": []byte("v1")}, nil))
	svc := newSecretsService(unconditionalSecretsManager{SecretsManager: mgr}, newMockLogger())
	_, err = svc.RotateSecret(tenantctx.WithTenant(context.Background(), "acme"), &RotateSecretRequest{SecretID: "db/blind", NewData: []byte("v2")})
	require.Error(t, err)
	var notReported *SecretVersionNotReportedError
	assert.ErrorAs(t, err, &notReported)
	data, _, err := mgr.Get(sys, "tenant/acme/db/blind")
	require.NoError(t, err)
	assert.Equal(t, []byte("v1"), data["data"], "nothing is written")
}

// unconditionalSecretsManager hides the manager's conditional write.
type unconditionalSecretsManager struct {
	interfaces.SecretsManager
}
