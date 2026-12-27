package secrets

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKVBackend_FirstWriteRaceLoserIsNotHistory reproduces two nodes racing
// on a path's first write: the loser reserved version 1 over the absent
// pointer and crashed before unreserving it; the winner, which also saw no
// pointer, reserved version 2 and published it. Version 1 never became the
// secret's value, so it is not readable, listable or a rollback target.
func TestKVBackend_FirstWriteRaceLoserIsNotHistory(t *testing.T) {
	ctx := context.Background()
	base := newInMemKV()
	loser, err := json.Marshal(&kvEntry{Path: casPath, Version: 1, First: true,
		Data: map[string][]byte{"k": []byte("loser")}})
	require.NoError(t, err)
	require.NoError(t, base.Put(ctx, versionKey(casPath, 1), loser))

	b := NewKVBackend(base)
	v, err := b.StoreVersion(ctx, casPath, map[string][]byte{"k": []byte("winner")}, nil)
	require.NoError(t, err)
	require.Equal(t, 2, v, "the winner's number is past the loser's reservation")

	_, _, err = b.GetVersion(ctx, casPath, 1)
	require.ErrorIs(t, err, ErrVersionNotFound, "the losing first write is not committed history")
	require.Error(t, b.Rollback(ctx, casPath, 1), "the losing first write is no rollback target")
	versions, err := b.ListVersions(ctx, casPath)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, 2, versions[0].Version)

	data, _, err := b.Get(ctx, casPath)
	require.NoError(t, err)
	assert.Equal(t, "winner", string(data["k"]))
}

// TestKVBackend_LegacyRecordWithoutPrevStaysHistory keeps the old rule for
// records written before Prev and First existed: a record below a chain
// that ends without a lifetime's first record is committed.
func TestKVBackend_LegacyRecordWithoutPrevStaysHistory(t *testing.T) {
	ctx := context.Background()
	base := newInMemKV()
	for v, payload := range map[int]string{1: "one", 2: "two"} {
		raw, err := json.Marshal(&kvEntry{Path: casPath, Version: v, Data: map[string][]byte{"k": []byte(payload)}})
		require.NoError(t, err)
		require.NoError(t, base.Put(ctx, versionKey(casPath, v), raw))
	}
	ptr, err := json.Marshal(&kvCurrentEntry{Version: 2})
	require.NoError(t, err)
	require.NoError(t, base.Put(ctx, currentKey(casPath), ptr))

	data, _, err := NewKVBackend(base).GetVersion(ctx, casPath, 1)
	require.NoError(t, err)
	assert.Equal(t, "one", string(data["k"]))
}

// TestKVBackend_CorruptHistoricalVersionIsNotMissing damages a non-current
// version's record: reading it or rolling back to it reports the damage,
// never ErrVersionNotFound, so corruption is not mistaken for a prune.
func TestKVBackend_CorruptHistoricalVersionIsNotMissing(t *testing.T) {
	ctx := context.Background()
	base := newInMemKV()
	b := NewKVBackend(base)
	for _, payload := range []string{"one", "two", "three"} {
		_, err := b.StoreVersion(ctx, casPath, map[string][]byte{"k": []byte(payload)}, nil)
		require.NoError(t, err)
	}
	require.NoError(t, base.Put(ctx, versionKey(casPath, 1), []byte("{not json")))

	_, _, err := b.GetVersion(ctx, casPath, 1)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrVersionNotFound, "a damaged record is not an absent one")
	assert.Contains(t, err.Error(), "decode version record 1")

	err = b.Rollback(ctx, casPath, 1)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrVersionNotFound, "a rollback onto a damaged record reports the damage")

	_, err = b.ListVersions(ctx, casPath)
	require.Error(t, err, "listing over a damaged record reports the damage")

	data, _, err := b.Get(ctx, casPath)
	require.NoError(t, err, "the current version stays readable")
	assert.Equal(t, "three", string(data["k"]))
}
