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

package volume

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam/iamtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

const (
	tenantA = "tenant-a"
	tenantB = "tenant-b"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := NewStore(iamtest.NewMemoryStoreResolver())
	require.NoError(t, err)
	return store
}

// asTenant is the context of a caller of tenant that writes through the API.
func asTenant(t *testing.T, tenant string) context.Context {
	t.Helper()
	return writerclass.WithWriter(tenantctx.WithTenant(t.Context(), tenant), writerclass.Record{Class: writerclass.ClassAPI})
}

func testSpec(name string) Spec {
	return Spec{
		Name:      name,
		SizeBytes: 1 << 30,
		Class:     "fast",
		Cipher:    "aes256-gcm",
		Integrity: "aead",
		Replicas:  3,
	}
}

func TestStore_TenantReadsItsOwnOnly(t *testing.T) {
	store := newTestStore(t)
	ctxA, ctxB := asTenant(t, tenantA), asTenant(t, tenantB)

	created, err := store.Create(ctxA, testSpec("data"))
	require.NoError(t, err)
	assert.Equal(t, tenantA, created.Tenant)
	assert.Equal(t, testSpec("data"), created.Spec)
	_, err = store.Create(ctxA, testSpec("alpha"))
	require.NoError(t, err)
	_, err = store.Attach(ctxA, "data", "node-1", "db-0")
	require.NoError(t, err)

	got, err := store.Get(ctxA, "data")
	require.NoError(t, err)
	assert.Equal(t, created, got)
	listed, err := store.List(ctxA)
	require.NoError(t, err)
	require.Len(t, listed, 2)
	assert.Equal(t, "alpha", listed[0].Name)
	assert.Equal(t, created, listed[1])

	// For tenant B, A's volume answers as a volume nobody has: B's store and
	// a store in which "data" was never created give the same error.
	empty := newTestStore(t)
	for verb, call := range map[string]func(*Store) error{
		"get":            func(s *Store) error { _, err := s.Get(ctxB, "data"); return err },
		"attach":         func(s *Store) error { _, err := s.Attach(ctxB, "data", "node-2", "db-1"); return err },
		"get attachment": func(s *Store) error { _, err := s.GetAttachment(ctxB, "data"); return err },
	} {
		foreign, absent := call(store), call(empty)
		require.ErrorIs(t, foreign, ErrNotFound, verb)
		assert.Equal(t, absent, foreign, verb)
	}
	listed, err = store.List(ctxB)
	require.NoError(t, err)
	assert.Empty(t, listed)

	// The name is free for B, and B's volume leaves A's alone.
	_, err = store.Create(ctxB, testSpec("data"))
	require.NoError(t, err)
	got, err = store.Get(ctxA, "data")
	require.NoError(t, err)
	assert.Equal(t, tenantA, got.Tenant)
}

func TestStore_NoTenantRefused(t *testing.T) {
	store := newTestStore(t)
	ctx := writerclass.WithWriter(t.Context(), writerclass.Record{Class: writerclass.ClassAPI})

	for verb, call := range map[string]func() error{
		"create":         func() error { _, err := store.Create(ctx, testSpec("data")); return err },
		"get":            func() error { _, err := store.Get(ctx, "data"); return err },
		"list":           func() error { _, err := store.List(ctx); return err },
		"attach":         func() error { _, err := store.Attach(ctx, "data", "node-1", "db-0"); return err },
		"get attachment": func() error { _, err := store.GetAttachment(ctx, "data"); return err },
	} {
		err := call()
		require.ErrorIs(t, err, ErrNoTenant, verb)
		var missing *tenantctx.MissingTenantError
		require.ErrorAs(t, err, &missing, verb)
	}
}

// TestStore_CreateRequiresIdentifiers holds while the pinned go-xkms names no
// default: an identifier the caller left empty is refused, never filled in
// here.
func TestStore_CreateRequiresIdentifiers(t *testing.T) {
	store := newTestStore(t)
	ctx := asTenant(t, tenantA)

	for field, clear := range map[string]func(*Spec){
		"cipher":    func(s *Spec) { s.Cipher = "" },
		"integrity": func(s *Spec) { s.Integrity = "" },
	} {
		spec := testSpec("data")
		clear(&spec)
		_, err := store.Create(ctx, spec)
		require.ErrorIs(t, err, ErrAlgorithmRequired, field)
		assert.ErrorContains(t, err, field)
	}
	_, err := store.Get(ctx, "data")
	require.ErrorIs(t, err, ErrNotFound, "a refused create records nothing")
}

func TestStore_UnknownIdentifierRefused(t *testing.T) {
	store := newTestStore(t)
	ctx := asTenant(t, tenantA)
	spec := testSpec("data")
	spec.Cipher = "rot13"

	_, err := store.Create(ctx, spec)
	require.ErrorIs(t, err, ErrUnknownAlgorithm)
	assert.ErrorContains(t, err, "rot13")
	_, err = store.Get(ctx, "data")
	require.ErrorIs(t, err, ErrNotFound, "a refused create records nothing")
}

func TestStore_RecordsWriter(t *testing.T) {
	store := newTestStore(t)
	tenant := tenantctx.WithTenant(t.Context(), tenantA)

	_, err := store.Create(tenant, testSpec("data"))
	require.ErrorIs(t, err, writerclass.ErrRefused, "a create with no writer class")
	var refused *writerclass.RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "volume", refused.Kind)
	assert.Equal(t, "data", refused.Name)

	writer := writerclass.Record{
		Class: writerclass.ClassController,
		Owner: writerclass.OwnerReference{Kind: "service", Name: "db"},
	}
	_, err = store.Create(writerclass.WithWriter(tenant, writer), testSpec("data"))
	require.NoError(t, err)
	got, err := store.Get(tenant, "data")
	require.NoError(t, err)
	assert.Equal(t, writer, got.Writer)
}

func TestStore_CreateRefusesBadSpecAndTakenName(t *testing.T) {
	store := newTestStore(t)
	ctx := asTenant(t, tenantA)

	for name, change := range map[string]func(*Spec){
		"name":     func(s *Spec) { s.Name = "../data" },
		"size":     func(s *Spec) { s.SizeBytes = 0 },
		"replicas": func(s *Spec) { s.Replicas = -1 },
	} {
		spec := testSpec("data")
		change(&spec)
		_, err := store.Create(ctx, spec)
		require.ErrorIs(t, err, ErrInvalid, name)
		require.ErrorIs(t, err, orchestration.ErrVolumeClaim, name)
	}

	first, err := store.Create(ctx, testSpec("data"))
	require.NoError(t, err)
	other := testSpec("data")
	other.SizeBytes = 1
	_, err = store.Create(ctx, other)
	require.ErrorIs(t, err, ErrExists)
	got, err := store.Get(ctx, "data")
	require.NoError(t, err)
	assert.Equal(t, first, got)
}

func TestAttachment_OneWriter(t *testing.T) {
	store := newTestStore(t)
	ctx := asTenant(t, tenantA)
	_, err := store.Create(ctx, testSpec("data"))
	require.NoError(t, err)
	_, err = store.GetAttachment(ctx, "data")
	require.ErrorIs(t, err, ErrNotAttached)

	const writers = 32
	won := make([]*Attachment, writers)
	errs := make([]error, writers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			<-start
			won[i], errs[i] = store.Attach(ctx, "data", fmt.Sprintf("node-%d", i), fmt.Sprintf("db-%d", i))
		})
	}
	close(start)
	wg.Wait()

	var winner *Attachment
	for i, err := range errs {
		if err != nil {
			require.ErrorIs(t, err, ErrAttached)
			assert.Nil(t, won[i])
			continue
		}
		require.Nil(t, winner, "two writers got the attachment")
		winner = won[i]
	}
	require.NotNil(t, winner, "no writer got the attachment")
	assert.False(t, winner.Fenced)
	stored, err := store.GetAttachment(ctx, "data")
	require.NoError(t, err)
	assert.Equal(t, winner, stored)
}

func TestAttachment_NeedsNodeAndHolder(t *testing.T) {
	store := newTestStore(t)
	ctx := asTenant(t, tenantA)
	_, err := store.Create(ctx, testSpec("data"))
	require.NoError(t, err)

	_, err = store.Attach(ctx, "data", "", "db-0")
	require.ErrorIs(t, err, ErrInvalid)
	_, err = store.Attach(ctx, "data", "node-1", "")
	require.ErrorIs(t, err, ErrInvalid)
}

// plainKV is a store without the conditional writes.
type plainKV struct{ qrdbsdk.KVStore }

// fixedResolver answers every tenant with the same store or error.
type fixedResolver struct {
	kv  qrdbsdk.KVStore
	err error
}

func (r fixedResolver) Resolve(context.Context, string) (qrdbsdk.KVStore, error) {
	return r.kv, r.err
}

func TestStore_FailsClosed(t *testing.T) {
	_, err := NewStore(nil)
	require.ErrorIs(t, err, ErrNoResolver)

	ctx := asTenant(t, tenantA)
	plain, err := NewStore(fixedResolver{kv: plainKV{qrdbsdk.NewMemoryKVStore()}})
	require.NoError(t, err)
	_, err = plain.Create(ctx, testSpec("data"))
	require.ErrorIs(t, err, ErrGuardedWriteUnsupported)
	_, err = plain.Attach(ctx, "data", "node-1", "db-0")
	require.ErrorIs(t, err, ErrGuardedWriteUnsupported)

	sealed := errors.New("sealed")
	broken, err := NewStore(fixedResolver{err: sealed})
	require.NoError(t, err)
	_, err = broken.Get(ctx, "data")
	require.ErrorIs(t, err, ErrStore)
	require.ErrorIs(t, err, sealed)
	require.NotErrorIs(t, err, ErrNotFound)
}
