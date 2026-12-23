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

package credstore

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// fakeStores is an in-memory credential store per tenant ("" is the system
// store).
type fakeStores struct {
	mu        sync.Mutex
	data      map[string]map[string][]byte
	putErr    error
	deleteErr error
	lastPut   []byte
	failFor   error
	// retained holds a credential's non-current versions, as a rotation
	// with a grace period leaves them.
	retained map[string]map[string][]fakeVersion
}

// fakeVersion is one retained version; expired is a version whose grace
// period has elapsed.
type fakeVersion struct {
	value   []byte
	expired bool
}

// retain records value as a retained version of name in tenant's store.
func (f *fakeStores) retain(tenant, name string, value []byte, expired bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.retained == nil {
		f.retained = map[string]map[string][]fakeVersion{}
	}
	if f.retained[tenant] == nil {
		f.retained[tenant] = map[string][]fakeVersion{}
	}
	f.retained[tenant][name] = append(f.retained[tenant][name], fakeVersion{value: append([]byte(nil), value...), expired: expired})
}

// expireAll ends the grace period of every retained version.
func (f *fakeStores) expireAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, byName := range f.retained {
		for name, vs := range byName {
			for i := range vs {
				vs[i].expired = true
			}
			byName[name] = vs
		}
	}
}

func newFakeStores() *fakeStores {
	return &fakeStores{data: map[string]map[string][]byte{}}
}

func (s *fakeStore) ListVersions(_ context.Context, name string) ([]qrdbsdk.CredentialVersion, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	old := s.f.retained[s.tenant][name]
	_, current := s.f.data[s.tenant][name]
	if !current && len(old) == 0 {
		return nil, fmt.Errorf("fake list versions: %w", qrdbsdk.ErrCredentialNotFound)
	}
	var out []qrdbsdk.CredentialVersion
	for i := range old {
		out = append(out, qrdbsdk.CredentialVersion{Name: name, Version: uint64(i + 1)})
	}
	if current {
		out = append(out, qrdbsdk.CredentialVersion{Name: name, Version: uint64(len(old) + 1), IsCurrent: true})
	}
	return out, nil
}

func (s *fakeStore) RetrieveVersion(_ context.Context, name string, version uint64) ([]byte, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	old := s.f.retained[s.tenant][name]
	if version == 0 || version > uint64(len(old)) {
		return nil, fmt.Errorf("fake retrieve version: %w", qrdbsdk.ErrVersionNotFound)
	}
	v := old[version-1]
	if v.expired {
		return nil, fmt.Errorf("fake retrieve version: %w", qrdbsdk.ErrVersionExpired)
	}
	return append([]byte(nil), v.value...), nil
}

func (f *fakeStores) storeFor(ctx context.Context) (Store, error) {
	if f.failFor != nil {
		return nil, f.failFor
	}
	tid, _ := tenantctx.Lookup(ctx)
	return &fakeStore{f: f, tenant: tid}, nil
}

func (f *fakeStores) get(tenant, name string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.data[tenant][name]
	return v, ok
}

func (f *fakeStores) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.data {
		n += len(m)
	}
	return n
}

type fakeStore struct {
	f      *fakeStores
	tenant string
}

func (s *fakeStore) Put(_ context.Context, name string, value []byte) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.lastPut = append([]byte(nil), value...)
	if s.f.putErr != nil {
		return s.f.putErr
	}
	if s.f.data[s.tenant] == nil {
		s.f.data[s.tenant] = map[string][]byte{}
	}
	s.f.data[s.tenant][name] = append([]byte(nil), value...)
	return nil
}

func (s *fakeStore) Delete(_ context.Context, name string) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.deleteErr != nil {
		return s.f.deleteErr
	}
	if _, ok := s.f.data[s.tenant][name]; !ok {
		return fmt.Errorf("fake delete: %w", qrdbsdk.ErrCredentialNotFound)
	}
	delete(s.f.data[s.tenant], name)
	return nil
}

func (s *fakeStore) Retrieve(_ context.Context, name string) ([]byte, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	v, ok := s.f.data[s.tenant][name]
	if !ok {
		return nil, fmt.Errorf("fake retrieve: %w", qrdbsdk.ErrCredentialNotFound)
	}
	return append([]byte(nil), v...), nil
}

func newTestGenerator(t *testing.T, f *fakeStores) *Generator {
	t.Helper()
	g, err := NewGenerator(f.storeFor)
	require.NoError(t, err)
	return g
}

func testRole(config map[string]string) *credentials.Role {
	return &credentials.Role{Name: "r", GeneratorType: GeneratorType, Config: config, DefaultTTL: time.Hour}
}

func TestCredstore_NewGeneratorRejectsNil(t *testing.T) {
	_, err := NewGenerator(nil)
	require.Error(t, err)
}

func TestCredstore_GenerateStoresOnlyInTheStore(t *testing.T) {
	ctx := context.Background()
	f := newFakeStores()
	g := newTestGenerator(t, f)
	require.True(t, g.KeepsMaterial())
	require.Equal(t, GeneratorType, g.Type())

	cred, err := g.Generate(ctx, testRole(nil))
	require.NoError(t, err)
	require.Equal(t, GeneratorType, cred.Type)
	require.Equal(t, "credential://dynamic-"+cred.CredentialID, cred.Data["reference"])
	require.Equal(t, "dynamic-"+cred.CredentialID, ReferenceName(cred.CredentialID))
	require.False(t, cred.ExpiresAt.Before(cred.CreatedAt.Add(time.Hour)))

	stored, ok := f.get("", ReferenceName(cred.CredentialID))
	require.True(t, ok, "credential %s not in the store", cred.CredentialID)
	require.True(t, string(stored) == cred.Data["value"], "stored value of credential %s differs", cred.CredentialID)
	decoded, err := base64.RawURLEncoding.DecodeString(cred.Data["value"])
	require.NoError(t, err)
	require.Len(t, decoded, 32)

	cred2, err := g.Generate(ctx, testRole(map[string]string{"length": "48", "encoding": "hex"}))
	require.NoError(t, err)
	require.Len(t, cred2.Data["value"], 96)
	_, err = hex.DecodeString(cred2.Data["value"])
	require.NoError(t, err)
}

func TestCredstore_TwoGenerationsDiffer(t *testing.T) {
	f := newFakeStores()
	g := newTestGenerator(t, f)
	a, err := g.Generate(context.Background(), testRole(nil))
	require.NoError(t, err)
	b, err := g.Generate(context.Background(), testRole(nil))
	require.NoError(t, err)
	require.NotEqual(t, a.CredentialID, b.CredentialID)
	require.True(t, a.Data["value"] != b.Data["value"], "credentials %s and %s share a value", a.CredentialID, b.CredentialID)
	require.Equal(t, 2, f.count())
}

func TestCredstore_RevokeDeletesAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	f := newFakeStores()
	g := newTestGenerator(t, f)
	cred, err := g.Generate(ctx, testRole(nil))
	require.NoError(t, err)

	require.NoError(t, g.Revoke(ctx, cred))
	_, ok := f.get("", ReferenceName(cred.CredentialID))
	require.False(t, ok)
	require.NoError(t, g.Revoke(ctx, cred), "second revoke must succeed")

	f.deleteErr = fmt.Errorf("wrapped: %w", qrdbsdk.ErrCredentialNotFound)
	require.NoError(t, g.Revoke(ctx, cred))

	require.Error(t, g.Revoke(ctx, &credentials.Credential{}))
	require.Error(t, g.Revoke(ctx, nil))
}

// writeOnlyStore is a credential store that cannot read a value back.
type writeOnlyStore struct{ deletes int }

func (w *writeOnlyStore) Put(context.Context, string, []byte) error { return nil }
func (w *writeOnlyStore) Delete(context.Context, string) error {
	w.deletes++
	return nil
}

// TestCredstore_RevokeDeletesOnlyTheMintedValue: a name a caller reused
// after the credential was destroyed holds another value, and the revoke of
// the old credential leaves it alone; a store that cannot read the value
// back is refused rather than deleted from by name, and a read-back failure
// is reported with the credential it was for.
func TestCredstore_RevokeDeletesOnlyTheMintedValue(t *testing.T) {
	ctx := context.Background()
	f := newFakeStores()
	g := newTestGenerator(t, f)
	cred, err := g.Generate(ctx, testRole(nil))
	require.NoError(t, err)
	name := ReferenceName(cred.CredentialID)

	store, err := f.storeFor(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Put(ctx, name, []byte("replacement")))
	require.NoError(t, g.Revoke(ctx, cred))
	held, ok := f.get("", name)
	require.True(t, ok, "the revoke deleted the replacement")
	require.Equal(t, []byte("replacement"), held)

	bare := &credentials.Credential{CredentialID: cred.CredentialID}
	require.NoError(t, g.Revoke(ctx, bare), "a credential without its value is deleted by name")
	_, ok = f.get("", name)
	require.False(t, ok)

	w := &writeOnlyStore{}
	blind, err := NewGenerator(func(context.Context) (Store, error) { return w, nil })
	require.NoError(t, err)
	err = blind.Revoke(ctx, cred)
	require.ErrorContains(t, err, cred.CredentialID)
	require.Zero(t, w.deletes, "a store that cannot read back was deleted from by name")

	boom := errors.New("barrier sealed")
	failing, err := NewGenerator(func(context.Context) (Store, error) { return failingReadStore{boom}, nil })
	require.NoError(t, err)
	err = failing.Revoke(ctx, cred)
	require.ErrorIs(t, err, boom)
	require.ErrorContains(t, err, cred.CredentialID)
}

// countingPutStore counts the writes a store without read-back, or without
// retained versions, is asked for.
type countingPutStore struct{ puts int }

func (s *countingPutStore) Put(context.Context, string, []byte) error {
	s.puts++
	return nil
}
func (s *countingPutStore) Delete(context.Context, string) error { return nil }

type countingNoVersionsStore struct{ countingPutStore }

func (s *countingNoVersionsStore) Retrieve(context.Context, string) ([]byte, error) { return nil, nil }

// A store Revoke could not finish a teardown over is refused before
// anything is minted into it: one that cannot read a value back, and one
// that cannot read retained versions.
func TestCredstore_GenerateRefusesAStoreItCannotTearDown(t *testing.T) {
	ctx := context.Background()
	writeOnly, noVersions := &countingPutStore{}, &countingNoVersionsStore{}
	for name, c := range map[string]struct {
		store Store
		puts  *int
		want  string
	}{
		"no read-back":         {store: writeOnly, puts: &writeOnly.puts, want: "cannot read a value back"},
		"no retained versions": {store: noVersions, puts: &noVersions.puts, want: "cannot read retained versions"},
	} {
		t.Run(name, func(t *testing.T) {
			g, err := NewGenerator(func(context.Context) (Store, error) { return c.store, nil })
			require.NoError(t, err)
			cred, err := g.Generate(ctx, testRole(nil))
			require.ErrorIs(t, err, ErrStoreCannotTearDown)
			require.ErrorContains(t, err, c.want)
			require.Nil(t, cred)
			require.Zero(t, *c.puts, "material was written to a store that cannot tear it down")
		})
	}

	f := newFakeStores()
	cred, err := newTestGenerator(t, f).Generate(ctx, testRole(nil))
	require.NoError(t, err, "a store with read-back and retained versions mints")
	_, ok := f.get("", ReferenceName(cred.CredentialID))
	require.True(t, ok)
}

// noVersionsStore reads back the current value but cannot read retained
// versions.
type noVersionsStore struct {
	value   []byte
	deletes int
}

func (s *noVersionsStore) Put(context.Context, string, []byte) error { return nil }
func (s *noVersionsStore) Delete(context.Context, string) error {
	s.deletes++
	return nil
}
func (s *noVersionsStore) Retrieve(context.Context, string) ([]byte, error) {
	return append([]byte(nil), s.value...), nil
}

// A credential rotated with a grace period keeps its minted value readable
// by version: the revoke fails, so the teardown keeps the lease binding,
// until that version is inaccessible. The rotated value is never deleted.
func TestCredstore_RevokeKeepsTheBindingWhileTheMintedVersionIsRetained(t *testing.T) {
	ctx := context.Background()
	f := newFakeStores()
	g := newTestGenerator(t, f)
	cred, err := g.Generate(ctx, testRole(nil))
	require.NoError(t, err)
	name := ReferenceName(cred.CredentialID)
	minted := []byte(cred.Data["value"])

	// A rotation in grace: the minted value is a retained version.
	f.retain("", name, []byte("older"), false)
	f.retain("", name, minted, false)
	store, err := f.storeFor(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Put(ctx, name, []byte("rotated")))

	for _, c := range []*credentials.Credential{
		cred,
		{CredentialID: cred.CredentialID, Data: credentials.DurableData(cred.Data)},
	} {
		err = g.Revoke(ctx, c)
		require.ErrorIs(t, err, ErrMintedVersionRetained)
		require.ErrorContains(t, err, cred.CredentialID)
		require.NotContains(t, err.Error(), string(minted))
		held, ok := f.get("", name)
		require.True(t, ok, "the revoke deleted the rotated value")
		require.Equal(t, []byte("rotated"), held)
	}

	f.expireAll()
	require.NoError(t, g.Revoke(ctx, cred), "a minted version past its grace is inaccessible")
	held, ok := f.get("", name)
	require.True(t, ok)
	require.Equal(t, []byte("rotated"), held)

	nv := &noVersionsStore{value: []byte("rotated")}
	blind, err := NewGenerator(func(context.Context) (Store, error) { return nv, nil })
	require.NoError(t, err)
	err = blind.Revoke(ctx, cred)
	require.ErrorContains(t, err, "cannot read retained versions", "a store that cannot show the version is gone is refused")
	require.Zero(t, nv.deletes)
}

// TestCredstore_RetriedRevokeFromTheStoredRecordKeepsAReplacement is a
// teardown whose first pass deleted the minted value but stopped before it
// deleted the credential record: the retry revokes from the stored record,
// which keeps only the material ID, and must leave a value stored under the
// freed name since.
func TestCredstore_RetriedRevokeFromTheStoredRecordKeepsAReplacement(t *testing.T) {
	ctx := context.Background()
	f := newFakeStores()
	g := newTestGenerator(t, f)
	cred, err := g.Generate(ctx, testRole(nil))
	require.NoError(t, err)
	name := ReferenceName(cred.CredentialID)
	record := &credentials.Credential{CredentialID: cred.CredentialID, Data: credentials.DurableData(cred.Data)}
	require.Equal(t, map[string]string{credentials.MaterialIDKey: cred.Data[credentials.MaterialIDKey]}, record.Data)
	require.NotContains(t, record.Data[credentials.MaterialIDKey], cred.Data["value"])

	require.NoError(t, g.Revoke(ctx, record), "the first teardown pass")
	_, ok := f.get("", name)
	require.False(t, ok, "the stored record did not delete its own minted value")

	store, err := f.storeFor(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Put(ctx, name, []byte("replacement")))
	require.NoError(t, g.Revoke(ctx, record), "the retried teardown")
	held, ok := f.get("", name)
	require.True(t, ok, "the retried teardown deleted the replacement")
	require.Equal(t, []byte("replacement"), held)
}

type failingReadStore struct{ err error }

func (s failingReadStore) Put(context.Context, string, []byte) error { return nil }
func (s failingReadStore) Delete(context.Context, string) error      { return errors.New("deleted") }
func (s failingReadStore) Retrieve(context.Context, string) ([]byte, error) {
	return nil, s.err
}

func TestCredstore_TenantIsolation(t *testing.T) {
	f := newFakeStores()
	g := newTestGenerator(t, f)
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")
	ctxB := tenantctx.WithTenant(context.Background(), "tenant-b")

	cred, err := g.Generate(ctxA, testRole(nil))
	require.NoError(t, err)
	name := ReferenceName(cred.CredentialID)
	_, ok := f.get("tenant-a", name)
	require.True(t, ok)
	_, ok = f.get("tenant-b", name)
	require.False(t, ok)
	_, ok = f.get("", name)
	require.False(t, ok)

	require.NoError(t, g.Revoke(ctxB, cred))
	_, ok = f.get("tenant-a", name)
	require.True(t, ok, "revoke under tenant-b removed tenant-a's credential %s", cred.CredentialID)
}

func TestCredstore_StoreForFailsClosed(t *testing.T) {
	f := newFakeStores()
	f.failFor = errors.New("tenant has no unsealed barrier")
	g := newTestGenerator(t, f)
	_, err := g.Generate(tenantctx.WithTenant(context.Background(), "tenant-x"), testRole(nil))
	require.Error(t, err)
	require.Equal(t, 0, f.count())
}

func TestCredstore_ValidateConfig(t *testing.T) {
	g := newTestGenerator(t, newFakeStores())
	cases := []struct {
		name   string
		config map[string]string
		ok     bool
		key    string
	}{
		{"defaults", nil, true, ""},
		{"min", map[string]string{"length": "16"}, true, ""},
		{"max hex", map[string]string{"length": "1024", "encoding": "hex"}, true, ""},
		{"base64", map[string]string{"encoding": "base64"}, true, ""},
		{"too short", map[string]string{"length": "15"}, false, "length"},
		{"too long", map[string]string{"length": "1025"}, false, "length"},
		{"not a number", map[string]string{"length": "abc"}, false, "length"},
		{"bad encoding", map[string]string{"encoding": "rot13"}, false, "encoding"},
		{"unknown key", map[string]string{"prefix": "x"}, false, "prefix"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := g.ValidateConfig(tc.config)
			if tc.ok {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.key)
			_, genErr := g.Generate(context.Background(), testRole(tc.config))
			require.Error(t, genErr)
		})
	}
}

func TestCredstore_ErrorsNeverCarryTheValue(t *testing.T) {
	ctx := context.Background()
	f := newFakeStores()
	f.putErr = errors.New("put refused")
	g := newTestGenerator(t, f)

	_, err := g.Generate(ctx, testRole(nil))
	require.Error(t, err)
	require.NotEmpty(t, f.lastPut)
	require.False(t, strings.Contains(err.Error(), string(f.lastPut)), "generate error carries the secret value")
	require.Equal(t, 0, f.count())

	f.putErr = nil
	cred, err := g.Generate(ctx, testRole(nil))
	require.NoError(t, err)
	f.deleteErr = errors.New("delete refused")
	err = g.Revoke(ctx, cred)
	require.Error(t, err)
	require.False(t, strings.Contains(err.Error(), cred.Data["value"]), "revoke error for credential %s carries the secret value", cred.CredentialID)
	require.Contains(t, err.Error(), cred.CredentialID)
}

func TestCredstore_RotateKeepsTheNewCredentialOnRevokeFailure(t *testing.T) {
	ctx := context.Background()
	f := newFakeStores()
	g := newTestGenerator(t, f)
	old, err := g.Generate(ctx, testRole(nil))
	require.NoError(t, err)

	f.deleteErr = errors.New("delete refused")
	next, err := g.Rotate(ctx, old, testRole(nil))
	require.Error(t, err)
	require.NotNil(t, next)
	require.NotEqual(t, old.CredentialID, next.CredentialID)
	_, ok := f.get("", ReferenceName(next.CredentialID))
	require.True(t, ok)

	f.deleteErr = nil
	rotated, err := g.Rotate(ctx, next, testRole(nil))
	require.NoError(t, err)
	_, ok = f.get("", ReferenceName(next.CredentialID))
	require.False(t, ok)
	_, ok = f.get("", ReferenceName(rotated.CredentialID))
	require.True(t, ok)
}
