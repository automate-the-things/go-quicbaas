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

package secrets

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A first write conditional on absence publishes once: a second writer that
// also observed the path absent is refused, and a soft-deleted path counts
// as absent again.
func TestStoreVersionIfAbsent_OnePublisher(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, b := range conditionalBackends(t) {
		t.Run(name, func(t *testing.T) {
			absent, ok := b.(AbsentConditionalBackend)
			require.True(t, ok, "%s must condition a first write on absence", name)

			v, err := absent.StoreVersionIfAbsent(ctx, "app/s", map[string][]byte{"k": []byte("first")}, nil)
			require.NoError(t, err)
			assert.Equal(t, 1, v)

			_, err = absent.StoreVersionIfAbsent(ctx, "app/s", map[string][]byte{"k": []byte("second")}, nil)
			requireStale(t, err)
			data, _, err := b.Get(ctx, "app/s")
			require.NoError(t, err)
			assert.Equal(t, []byte("first"), data["k"], "the losing first write stored nothing")

			require.NoError(t, b.Delete(ctx, "app/s"))
			_, err = absent.StoreVersionIfAbsent(ctx, "app/s", map[string][]byte{"k": []byte("again")}, nil)
			require.NoError(t, err, "a soft-deleted path is absent")
			data, _, err = b.Get(ctx, "app/s")
			require.NoError(t, err)
			assert.Equal(t, []byte("again"), data["k"])
		})
	}
}

// An encrypted backend over a store without the guarded verbs cannot make
// the absence check part of its publication, so it refuses.
func TestStoreVersionIfAbsent_RefusesAnUnguardedStore(t *testing.T) {
	t.Parallel()
	eb := newGuardedEncryptedBackend(t, newTestMockKVStore(), newTestMockSecretsEncryptor())
	_, err := eb.StoreVersionIfAbsent(context.Background(), "app/s", map[string][]byte{"k": []byte("v")}, nil)
	require.ErrorIs(t, err, ErrConditionalWriteUnsupported)
	_, _, err = eb.Get(context.Background(), "app/s")
	require.Error(t, err, "nothing was stored")
}

// racingAbsentBackend runs before once, just before the first absent-only
// write reaches the backend: another node publishing between this node's
// read of an absent path and its first write.
type racingAbsentBackend struct {
	ConditionalVersionedBackend
	before func()
}

func (r *racingAbsentBackend) StoreVersionIfAbsent(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	if hook := r.before; hook != nil {
		r.before = nil
		hook()
	}
	return r.ConditionalVersionedBackend.(AbsentConditionalBackend).StoreVersionIfAbsent(ctx, path, data, metadata)
}

// Two first-time ensures of one path: the one that publishes second loses,
// reads the winner's value and returns it, so both callers configure the
// same secret. A winner of another spec is refused, not adopted.
func TestEnsureSecret_ConcurrentFirstEnsureReturnsTheWinner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	spec := &SecretSpec{Length: 16, Encoding: EncodingHex}
	for name, b := range conditionalBackends(t) {
		t.Run(name, func(t *testing.T) {
			winner := []byte("00112233445566778899aabbccddeeff")
			racing := &racingAbsentBackend{ConditionalVersionedBackend: b}
			racing.before = func() {
				_, err := b.StoreVersion(ctx, "app/ensure", map[string][]byte{EnsureSecretDataKey: winner}, specToMetadata(spec, nil))
				require.NoError(t, err)
			}
			m, err := NewManager(&ManagerOptions{Backend: racing, AtRestEncrypted: true})
			require.NoError(t, err)

			got, generated, err := m.EnsureSecret(ctx, "app/ensure", spec)
			require.NoError(t, err)
			assert.False(t, generated, "the loser did not generate the stored value")
			assert.Equal(t, winner, got, "the loser returns the winner's value")
			versions, err := b.ListVersions(ctx, "app/ensure")
			require.NoError(t, err)
			assert.Len(t, versions, 1, "the loser appended no second value")
		})
		t.Run(name+"/spec-mismatch", func(t *testing.T) {
			fresh := conditionalBackends(t)[name]
			racing := &racingAbsentBackend{ConditionalVersionedBackend: fresh}
			racing.before = func() {
				other := &SecretSpec{Length: 8, Encoding: EncodingHex}
				_, err := fresh.StoreVersion(ctx, "app/ensure", map[string][]byte{EnsureSecretDataKey: []byte("0011223344556677")}, specToMetadata(other, nil))
				require.NoError(t, err)
			}
			m, err := NewManager(&ManagerOptions{Backend: racing, AtRestEncrypted: true})
			require.NoError(t, err)
			_, _, err = m.EnsureSecret(ctx, "app/ensure", spec)
			require.ErrorIs(t, err, ErrSecretSpecMismatch)
		})
	}
}

// A backend that cannot condition its first write on absence is refused:
// the lock does not span nodes, so an unconditional first write could
// publish a second value over a concurrent ensure's.
func TestEnsureSecret_RefusesABackendWithoutAbsentWrites(t *testing.T) {
	t.Parallel()
	m, err := NewManager(&ManagerOptions{Backend: absentlessBackend{NewMemoryBackend()}, AtRestEncrypted: true})
	require.NoError(t, err)
	_, generated, err := m.EnsureSecret(context.Background(), "app/ensure", &SecretSpec{Length: 8, Encoding: EncodingHex})
	require.ErrorIs(t, err, ErrConditionalWriteUnsupported)
	assert.False(t, generated)
}

// absentlessBackend hides the memory backend's absent-only write.
type absentlessBackend struct {
	VersionedBackend
}
