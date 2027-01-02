package kmsdelete

import (
	"bytes"
	"context"
	stderrors "errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

var errDown = stderrors.New("store down")

// plainStore is a KVStore without the compare calls. fail names the calls that
// do not work.
type plainStore struct {
	interfaces.KVStore
	data map[string][]byte
	fail map[string]bool
}

func newPlainStore() *plainStore {
	return &plainStore{data: map[string][]byte{}, fail: map[string]bool{}}
}

func (s *plainStore) down(call string) error {
	if s.fail[call] {
		return errDown
	}
	return nil
}

func (s *plainStore) Get(_ context.Context, key string) ([]byte, error) {
	if err := s.down("get"); err != nil {
		return nil, err
	}
	value, ok := s.data[key]
	if !ok {
		return nil, errors.New(errors.ErrNotFound, "kv.Get", "no such key")
	}
	return value, nil
}

func (s *plainStore) Put(_ context.Context, key string, value []byte) error {
	if err := s.down("put"); err != nil {
		return err
	}
	s.data[key] = bytes.Clone(value)
	return nil
}

func (s *plainStore) Delete(_ context.Context, key string) error {
	if err := s.down("delete"); err != nil {
		return err
	}
	delete(s.data, key)
	return nil
}

// compareStore is a KVStore with the compare calls. It has no plain writes, so
// a record written without a comparison panics on the nil KVStore.
type compareStore struct {
	interfaces.KVStore
	plain *plainStore
	// taken makes that many PutIfAbsent calls lose to a record that is gone
	// again when it is read.
	taken int
}

func (s *compareStore) Get(ctx context.Context, key string) ([]byte, error) {
	return s.plain.Get(ctx, key)
}

func (s *compareStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if s.taken > 0 {
		s.taken--
		return false, nil
	}
	if _, ok := s.plain.data[key]; ok {
		return false, nil
	}
	err := s.plain.Put(ctx, key, value)
	return err == nil, err
}

func (s *compareStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if err := s.plain.down("swap"); err != nil {
		return false, err
	}
	if !bytes.Equal(s.plain.data[key], expected) {
		return false, nil
	}
	err := s.plain.Put(ctx, key, next)
	return err == nil, err
}

func (s *compareStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if !bytes.Equal(s.plain.data[key], expected) {
		return false, nil
	}
	err := s.plain.Delete(ctx, key)
	return err == nil, err
}

type recordStore struct {
	name    string
	records Records
	// plain holds the stored data and the failures; nil for the memory.
	plain *plainStore
}

func recordStores() []recordStore {
	plain, compare := newPlainStore(), newPlainStore()
	return []recordStore{
		{name: "memory", records: Records{Memory: &sync.Map{}}},
		{name: "plain", records: Records{KV: plain}, plain: plain},
		{name: "compare", records: Records{KV: &compareStore{plain: compare}}, plain: compare},
	}
}

func missingKey(context.Context, string) (interface{}, error) { return nil, kms.ErrKeyNotFound }

func existingKey(context.Context, string) (interface{}, error) { return &kms.KeyMetadata{}, nil }

type deleterFunc func() error

func (f deleterFunc) DeleteKey(context.Context, string) error { return f() }

func createRecord(t *testing.T, r Records, protected bool) {
	t.Helper()
	claim, err := r.Claim(context.Background(), getterFunc(missingKey), "k", protected, "test")
	require.NoError(t, err)
	require.NoError(t, claim.Settle(context.Background()))
}

func stored(t *testing.T, r Records) []byte {
	t.Helper()
	data, err := r.get(context.Background(), RecordKey("k"))
	require.NoError(t, err)
	return data
}

func TestRecords_Lifecycle(t *testing.T) {
	ctx := context.Background()
	for _, st := range recordStores() {
		t.Run(st.name, func(t *testing.T) {
			r := st.records
			flag, err := r.Protected(ctx, "k", false)
			require.NoError(t, err)
			assert.True(t, flag, "no record: an ordinary delete is refused")
			_, err = r.AllowDelete(ctx, getterFunc(existingKey), "k", false)
			requireCode(t, err, errors.ErrForbidden)
			d, err := r.AllowDelete(ctx, getterFunc(existingKey), "k", true)
			require.NoError(t, err)
			require.NoError(t, d.Clear(ctx))

			claim, err := r.Claim(ctx, getterFunc(missingKey), "k", false, "test")
			require.NoError(t, err)
			_, err = r.AllowDelete(ctx, getterFunc(existingKey), "k", false)
			requireCode(t, err, errors.ErrForbidden)
			flag, err = r.Protected(ctx, "k", false)
			require.NoError(t, err)
			assert.True(t, flag, "a creation that is not finished answers for no key")
			require.NoError(t, claim.Settle(ctx))

			flag, err = r.Protected(ctx, "k", false)
			require.NoError(t, err)
			assert.False(t, flag)
			flag, err = r.Protected(ctx, "k", true)
			require.NoError(t, err)
			assert.True(t, flag, "the flag of the metadata counts too")
			d, err = r.AllowDelete(ctx, getterFunc(existingKey), "k", false)
			require.NoError(t, err)
			require.NoError(t, d.Clear(ctx))
			assert.Nil(t, stored(t, r))

			createRecord(t, r, true)
			for _, force := range []bool{false, true} {
				_, err = r.AllowDelete(ctx, getterFunc(existingKey), "k", force)
				requireCode(t, err, errors.ErrForbidden)
			}
		})
	}
}

func TestRecords_ClearKeepsRecordOfNextKey(t *testing.T) {
	ctx := context.Background()
	for _, st := range recordStores() {
		t.Run(st.name, func(t *testing.T) {
			createRecord(t, st.records, false)
			d, err := st.records.AllowDelete(ctx, getterFunc(existingKey), "k", false)
			require.NoError(t, err)
			createRecord(t, st.records, true)
			next := stored(t, st.records)
			require.NoError(t, d.Clear(ctx))
			assert.Equal(t, next, stored(t, st.records))
		})
	}
}

func TestRecords_ClaimOfTakenName(t *testing.T) {
	ctx := context.Background()
	for _, st := range recordStores() {
		t.Run(st.name, func(t *testing.T) {
			createRecord(t, st.records, true)
			before := stored(t, st.records)

			_, err := st.records.Claim(ctx, getterFunc(existingKey), "k", false, "test")
			requireCode(t, err, errors.ErrAlreadyExists)
			_, err = st.records.Claim(ctx, getterFunc(func(context.Context, string) (interface{}, error) {
				return nil, errDown
			}), "k", false, "test")
			require.ErrorIs(t, err, errDown)
			assert.Equal(t, before, stored(t, st.records))

			claim, err := st.records.Claim(ctx, getterFunc(missingKey), "k", false, "test")
			require.NoError(t, err)
			require.NoError(t, claim.Release(ctx))
			assert.Equal(t, before, stored(t, st.records), "the leftover is restored")
		})
	}
}

// Two creations of one name: the second takes the record over, so the first
// one cannot finish and takes its key back.
func TestRecords_ConcurrentCreations(t *testing.T) {
	ctx := context.Background()
	for _, st := range recordStores() {
		t.Run(st.name, func(t *testing.T) {
			first, err := st.records.Claim(ctx, getterFunc(missingKey), "k", true, "test")
			require.NoError(t, err)
			second, err := st.records.Claim(ctx, getterFunc(missingKey), "k", false, "test")
			require.NoError(t, err)
			cause := first.Settle(ctx)
			requireCode(t, cause, errors.ErrConflict)
			deleted := false
			err = first.Rollback(ctx, deleterFunc(func() error { deleted = true; return nil }), "k", cause)
			require.ErrorIs(t, err, cause)
			assert.True(t, deleted)
			require.NoError(t, second.Settle(ctx), "the rollback removed a record that is not its own")
		})
	}

	t.Run("name freed in between", func(t *testing.T) {
		plain := newPlainStore()
		r := Records{KV: &compareStore{plain: plain, taken: 1}}
		createRecord(t, r, false)
		r = Records{KV: &compareStore{plain: newPlainStore(), taken: 2}}
		_, err := r.Claim(ctx, getterFunc(missingKey), "k", false, "test")
		requireCode(t, err, errors.ErrConflict)
	})
}

func TestClaim_Rollback(t *testing.T) {
	ctx := context.Background()
	for _, st := range recordStores() {
		t.Run(st.name, func(t *testing.T) {
			claim, err := st.records.Claim(ctx, getterFunc(missingKey), "k", true, "test")
			require.NoError(t, err)
			errDelete := stderrors.New("delete failed")
			cause := stderrors.New("metadata failed")
			err = claim.Rollback(ctx, deleterFunc(func() error { return errDelete }), "k", cause)
			require.ErrorIs(t, err, cause)
			require.ErrorIs(t, err, errDelete)
			_, err = st.records.AllowDelete(ctx, getterFunc(existingKey), "k", true)
			requireCode(t, err, errors.ErrForbidden)

			err = claim.Rollback(ctx, deleterFunc(func() error { return errDelete }), "k", cause)
			require.ErrorIs(t, err, errDelete)
			require.NotNil(t, stored(t, st.records))

			err = claim.Rollback(ctx, deleterFunc(func() error { return kms.ErrKeyNotFound }), "k", cause)
			require.ErrorIs(t, err, cause)
			assert.Nil(t, stored(t, st.records), "the key is gone, its record is not")
		})
	}
}

func TestRecords_StoreFailures(t *testing.T) {
	ctx := context.Background()
	for _, st := range recordStores() {
		if st.plain == nil {
			continue
		}
		t.Run(st.name, func(t *testing.T) {
			set := func(calls ...string) {
				st.plain.fail = map[string]bool{}
				for _, call := range calls {
					st.plain.fail[call] = true
				}
			}
			requireDown := func(err error) {
				t.Helper()
				require.ErrorIs(t, err, errDown)
				requireCode(t, err, errors.ErrStorage)
			}
			set("put")
			_, err := st.records.Claim(ctx, getterFunc(missingKey), "k", true, "test")
			requireDown(err)
			set()
			claim, err := st.records.Claim(ctx, getterFunc(missingKey), "k", false, "test")
			require.NoError(t, err)
			set("put", "swap")
			requireDown(claim.Settle(ctx))
			_, err = st.records.Claim(ctx, getterFunc(missingKey), "k", true, "test")
			requireDown(err)
			set("delete")
			requireDown(claim.Release(ctx))
			set("get")
			_, err = st.records.Claim(ctx, getterFunc(missingKey), "k", true, "test")
			requireDown(err)
			_, err = st.records.Protected(ctx, "k", true)
			requireDown(err)
			_, err = st.records.AllowDelete(ctx, getterFunc(existingKey), "k", true)
			requireDown(err)
			_, err = st.records.AllowDelete(ctx, getterFunc(func(context.Context, string) (interface{}, error) {
				return nil, errDown
			}), "k", true)
			require.ErrorIs(t, err, errDown)
			set()
			require.NoError(t, claim.Release(ctx))
			assert.Empty(t, st.plain.data)
		})
	}
}

func TestRecords_UnreadableRecord(t *testing.T) {
	ctx := context.Background()
	for _, data := range []string{"\x01", "{}", `{"id":"a"}`, `{"protected":false}`, `{"id":"a","protected":null}`} {
		r := Records{Memory: &sync.Map{}}
		r.Memory.Store(RecordKey("k"), data)
		_, err := r.Protected(ctx, "k", true)
		requireCode(t, err, errors.ErrStorage)
		_, err = r.AllowDelete(ctx, getterFunc(existingKey), "k", true)
		requireCode(t, err, errors.ErrStorage)
	}
}

// A value in Memory that is not a record keeps the key, with force too.
func TestRecords_ForeignValueInMemory(t *testing.T) {
	ctx := context.Background()
	r := Records{Memory: &sync.Map{}}
	r.Memory.Store(RecordKey("k"), 1)
	_, err := r.Protected(ctx, "k", false)
	requireCode(t, err, errors.ErrStorage)
	_, err = r.AllowDelete(ctx, getterFunc(existingKey), "k", true)
	requireCode(t, err, errors.ErrStorage)
}

// A key the manager does not know is left to the delete, which reports it.
func TestRecords_AllowDeleteOfMissingKey(t *testing.T) {
	ctx := context.Background()
	r := Records{Memory: &sync.Map{}}
	d, err := r.AllowDelete(ctx, getterFunc(missingKey), "k", false)
	require.NoError(t, err)
	require.NoError(t, d.Clear(ctx))

	createRecord(t, r, false)
	d, err = r.AllowDelete(ctx, getterFunc(missingKey), "k", false)
	require.NoError(t, err)
	require.NoError(t, d.Clear(ctx))
	assert.Nil(t, stored(t, r), "an interrupted deletion is finished with its record")

	_, err = r.AllowDelete(ctx, getterFunc(func(context.Context, string) (interface{}, error) {
		return &kms.KeyMetadata{DeletionProtection: true}, nil
	}), "k", true)
	requireCode(t, err, errors.ErrForbidden)
}
