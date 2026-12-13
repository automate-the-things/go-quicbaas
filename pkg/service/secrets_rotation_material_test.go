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

// A scheduled rotation replaces every value with a fresh one of the same
// length and shape, never the value it replaces.
func TestRotatedSecretMaterial_KeepsLengthAndShape(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		old      []byte
		alphabet string
	}{
		"pin":       {[]byte("1234"), rotationDigits},
		"hex lower": {[]byte("deadbeef0123"), rotationHexLower},
		"hex upper": {[]byte("DEADBEEF0123"), rotationHexUpper},
		"token":     {[]byte("abcXYZ0123456789"), rotationAlnum},
		"password":  {[]byte("p@ss-w0rd!"), rotationPrintables},
		"empty":     {nil, rotationAlnum},
	}
	data := map[string][]byte{}
	for name, tc := range cases {
		data[name] = tc.old
	}
	data["binary"] = []byte{0x00, 0xff, 0x10, 0x80, 0x7f, 0x01, 0x02, 0x03}

	rotated, err := rotatedSecretMaterial(data)
	require.NoError(t, err)
	require.Len(t, rotated, len(data))
	for name, tc := range cases {
		got := rotated[name]
		assert.NotEqual(t, tc.old, got, "%s is replaced", name)
		want := len(tc.old)
		if want == 0 {
			want = rotatedValueLength
		}
		assert.Len(t, got, want, "%s keeps its length", name)
		assert.True(t, onlyFrom(got, tc.alphabet), "%s keeps its alphabet: %q", name, got)
	}
	assert.Len(t, rotated["binary"], len(data["binary"]))
	assert.NotEqual(t, data["binary"], rotated["binary"])
}

// A due rotation writes new material: the value read before the rotation is
// not the value after it, and the previous version still holds the old
// value for rollback.
func TestSecretsService_ScheduledRotationReplacesTheValue(t *testing.T) {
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

	after, _, err := mgr.Get(context.Background(), path)
	require.NoError(t, err)
	assert.NotEqual(t, before, after, "the disclosed value is no longer the secret")
	v, err := strconv.Atoi(beforeMeta["version"])
	require.NoError(t, err)
	previous, _, err := mgr.GetVersion(context.Background(), path, v)
	require.NoError(t, err)
	assert.Equal(t, before, previous, "the replaced value stays the rollback target")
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
