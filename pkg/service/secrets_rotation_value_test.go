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
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestSecretsRotation_KeepsStoredValue: a scheduled rotation writes the
// stored value as a new version (encrypted afresh, rotation_reason=scheduled)
// and never replaces it: the docs promise the job keeps the secret's value,
// and a new value comes only from RotateSecret.
func TestSecretsRotation_KeepsStoredValue(t *testing.T) {
	t.Parallel()
	svc, mgr := newRotationTestService(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")
	now := time.Now().UTC().Truncate(time.Second)
	storeWithPolicy(t, svc, acme, "db/pw", &SecretRotationPolicy{Enabled: true, Interval: time.Hour, NextRotation: now.Add(-time.Minute)})
	const path = "tenant/acme/db/pw"

	before, beforeMeta, err := mgr.Get(context.Background(), path)
	require.NoError(t, err)
	result, err := svc.RotateDueSecrets(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, result.Rotated)

	after, afterMeta, err := mgr.Get(context.Background(), path)
	require.NoError(t, err)
	assert.Equal(t, before, after, "a scheduled rotation destroyed the stored value")
	v, err := strconv.Atoi(beforeMeta["version"])
	require.NoError(t, err)
	assert.Equal(t, strconv.Itoa(v+1), afterMeta["version"], "the rotation writes a new version")
	assert.Equal(t, "scheduled", afterMeta["rotation_reason"])
	previous, _, err := mgr.GetVersion(context.Background(), path, v)
	require.NoError(t, err)
	assert.Equal(t, before, previous, "the earlier version stays the rollback target")
}

// The prune after a rotation carries the record the rotation wrote into the
// backend: when another node's policy change (keeping more versions) has
// landed since, the prune removes nothing.
func TestSecretsService_PruneAfterRotationSparesANewerPolicy(t *testing.T) {
	t.Parallel()
	svc, mgr := newRotationTestService(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")
	start := time.Now().UTC().Truncate(time.Second)
	storeWithPolicy(t, svc, acme, "db/policy", &SecretRotationPolicy{
		Enabled: true, Interval: time.Hour, NextRotation: start.Add(-time.Minute), RetainVersions: 1,
	})
	const path = "tenant/acme/db/policy"
	sysCtx := secretsRotationWriteContext(auth.NewSystemContext(context.Background()), path)
	for i := 0; i < 4; i++ {
		data, meta, err := mgr.Get(context.Background(), path)
		require.NoError(t, err)
		require.NoError(t, svc.rotateDueSecret(sysCtx, path, data, meta, start.Add(time.Duration(i)*time.Hour)))
	}
	written, writtenMeta, err := mgr.Get(context.Background(), path)
	require.NoError(t, err)
	version, err := strconv.Atoi(writtenMeta["version"])
	require.NoError(t, err)

	// Another node raises retention after the rotation's write.
	_, err = svc.SetRotationPolicy(acme, &SetRotationPolicyRequest{SecretID: "db/policy", Policy: &SecretRotationPolicy{
		Enabled: true, Interval: time.Hour, NextRotation: start.Add(time.Hour), RetainVersions: 10,
	}})
	require.NoError(t, err)
	listed := func() int {
		versions, err := mgr.ListVersions(context.Background(), path)
		require.NoError(t, err)
		return len(versions)
	}
	before := listed()

	svc.pruneAfterRotation(sysCtx, path, secrets.ReadVersion{Version: version, Data: written, Metadata: writtenMeta})
	assert.Equal(t, before, listed(), "the stale rotation's prune removes nothing")
}
