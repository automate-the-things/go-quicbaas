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

package sshstore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	sshscope "github.com/jeremyhahn/go-xkms/pkg/ssh/scope"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsssh "github.com/jeremyhahn/go-xkms/sdk/go/client/ssh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
)

// legacyKeys are the keys seedLegacyStore generates, as (scope, owner, name).
var legacyKeys = []xkmsssh.GetKeyRequest{
	{Scope: "user", Owner: "alice", Name: "fleet-deploy"},
	{Scope: "service", Owner: "agent-quicbaas", Name: "agent-quicbaas-signing"},
}

const pinnedHost = "node01.example.internal"

// seedLegacyStore writes a legacy file store under a fresh data dir in the
// pre-DAO record layout go-xkms's SSH migrator reads (pkg/ssh/migrate): two
// keys, one host pin and one authorized-keys entry. It returns the store
// directory and each key's authorized_keys line as generated.
func seedLegacyStore(t *testing.T) (string, map[string]string) {
	t.Helper()
	ctx := context.Background()
	dir := LegacyDir(t.TempDir())

	backend, err := xkmssdk.NewFileStorageBackend(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, backend.Close()) }()

	// put writes one record the way the pre-DAO stores did: its JSON, holding
	// the record's identity beside its body fields, at the record's
	// Kind.RecordPath.
	put := func(kind sshscope.Kind, scope sshscope.Scope, owner, name string, record map[string]any) {
		t.Helper()
		path, err := kind.RecordPath(scope, owner, name)
		require.NoError(t, err)
		value, err := json.Marshal(record)
		require.NoError(t, err)
		require.NoError(t, backend.Put(ctx, path, value))
	}
	created := time.Now().UTC().Truncate(time.Second)

	pubs := make(map[string]string, len(legacyKeys))
	for _, k := range legacyKeys {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		signer, err := gossh.NewSignerFromKey(priv)
		require.NoError(t, err)
		block, err := gossh.MarshalPrivateKey(priv, "")
		require.NoError(t, err)
		line := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(signer.PublicKey())))
		put(sshscope.KindKeys, sshscope.Scope(k.Scope), k.Owner, k.Name, map[string]any{
			"scope":   k.Scope,
			"owner":   k.Owner,
			"name":    k.Name,
			"algo":    "ed25519",
			"fp":      gossh.FingerprintSHA256(signer.PublicKey()),
			"created": created,
			"pub":     line,
			"pem_b64": string(pem.EncodeToMemory(block)),
		})
		pubs[k.Name] = line
	}

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hostSigner, err := gossh.NewSignerFromKey(hostPriv)
	require.NoError(t, err)
	hostPub := hostSigner.PublicKey()
	put(sshscope.KindKnownHosts, sshscope.User, "alice", pinnedHost, map[string]any{
		"scope": "user",
		"owner": "alice",
		"host":  pinnedHost,
		"fp":    gossh.FingerprintSHA256(hostPub),
		"algo":  hostPub.Type(),
		"added": created,
		"pub":   hostPub.Marshal(),
	})

	put(sshscope.KindAuthorizedKeys, sshscope.User, "alice", "laptop", map[string]any{
		"scope": "user",
		"owner": "alice",
		"name":  "laptop",
		"added": created,
		"line":  pubs["fleet-deploy"],
	})

	return dir, pubs
}

// keyRecordPath is where go-xkms's scope layout stores a user-scoped SSH
// key record.
func keyRecordPath(t *testing.T, owner, name string) string {
	t.Helper()
	path, err := sshscope.KindKeys.RecordPath(sshscope.User, owner, name)
	require.NoError(t, err)
	return path
}

func newSealed(t *testing.T) xkmssdk.StorageBackend {
	t.Helper()
	backend, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	return backend
}

// sealedDAOs returns a DAO factory serving the sealed stores from backend.
func sealedDAOs(t *testing.T, backend xkmssdk.StorageBackend) *qrdbsdk.DAOFactory {
	t.Helper()
	daos, err := xkmssdk.NewBackendDAOFactory(backend)
	require.NoError(t, err)
	return daos
}

// newDAOs returns a DAO factory over a fresh in-memory sealed backend.
func newDAOs(t *testing.T) *qrdbsdk.DAOFactory {
	t.Helper()
	return sealedDAOs(t, newSealed(t))
}

// sealedClient returns an embedded SSH client over the stores daos serves.
func sealedClient(t *testing.T, daos *qrdbsdk.DAOFactory) xkmsssh.Client {
	t.Helper()
	client, err := openClient(daos, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	return client
}

// importLegacy imports the legacy records at keys under dir into daos, as an
// earlier migration run would have.
func importLegacy(t *testing.T, dir string, daos *qrdbsdk.DAOFactory, keys ...string) {
	t.Helper()
	records := make([]record, 0, len(keys))
	for _, key := range keys {
		records = append(records, record{key: key, value: recordBytes(t, dir, key)})
	}
	require.NoError(t, importRecords(context.Background(), records, daos))
}

// requireLegacyIntact asserts the legacy store still opens and still serves
// every seeded key.
func requireLegacyIntact(t *testing.T, dir string) {
	t.Helper()
	for _, k := range legacyKeys {
		path, err := sshscope.KindKeys.RecordPath(sshscope.Scope(k.Scope), k.Owner, k.Name)
		require.NoError(t, err)
		require.NotEmpty(t, recordBytes(t, dir, path), "legacy key %s must survive a failed migration", k.Name)
	}
}

// recordBytes reads the raw legacy record for key.
func recordBytes(t *testing.T, dir, key string) []byte {
	t.Helper()
	backend, err := xkmssdk.NewFileStorageBackend(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, backend.Close()) }()
	value, err := backend.Get(context.Background(), key)
	require.NoError(t, err)
	return value
}

func TestMigrateLegacy_MovesVerifiesAndWipes(t *testing.T) {
	ctx := context.Background()
	dir, pubs := seedLegacyStore(t)
	daos := newDAOs(t)

	report, err := MigrateLegacy(ctx, dir, daos, nil)
	require.NoError(t, err)

	assert.True(t, report.Found)
	assert.False(t, report.ResumedWipe)
	assert.Equal(t, dir, report.LegacyDir)
	assert.Equal(t, 2, report.Keys)
	assert.Equal(t, 1, report.KnownHosts)
	assert.Equal(t, 1, report.AuthorizedKeys)
	assert.Equal(t, 0, report.Other)
	assert.Equal(t, 4, report.Records())

	assert.NoDirExists(t, dir, "the plaintext store must be gone")
	assert.NoDirExists(t, dir+wipingSuffix, "the wipe must complete")

	client := sealedClient(t, daos)
	for _, k := range legacyKeys {
		got, err := client.Keys().Get(ctx, k)
		require.NoError(t, err)
		assert.Equal(t, pubs[k.Name], got.PublicKey)

		signer, err := client.Keys().Signer(ctx, k)
		require.NoError(t, err)
		pub, _, _, _, err := gossh.ParseAuthorizedKey([]byte(pubs[k.Name]))
		require.NoError(t, err)
		sig, err := signer.Sign(rand.Reader, []byte("challenge"))
		require.NoError(t, err)
		require.NoError(t, pub.Verify([]byte("challenge"), sig))
	}
	pins, err := client.KnownHosts().List(ctx, xkmsssh.ListKnownHostsRequest{Scope: "user", Owner: "alice"})
	require.NoError(t, err)
	require.Len(t, pins, 1)
	entries, err := client.AuthorizedKeys().List(ctx, xkmsssh.ListAuthorizedKeysRequest{Scope: "user", Owner: "alice"})
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestMigrateLegacy_NothingToMigrate(t *testing.T) {
	dir := LegacyDir(t.TempDir())

	report, err := MigrateLegacy(context.Background(), dir, newDAOs(t), nil)
	require.NoError(t, err)
	assert.False(t, report.Found)
	assert.Zero(t, report.Records())
}

func TestMigrateLegacy_RetryAcceptsIdenticalRecords(t *testing.T) {
	ctx := context.Background()
	dir, _ := seedLegacyStore(t)
	daos := newDAOs(t)

	// A previous run copied this record and then failed.
	importLegacy(t, dir, daos, keyRecordPath(t, "alice", "fleet-deploy"))

	report, err := MigrateLegacy(ctx, dir, daos, nil)
	require.NoError(t, err)
	assert.Equal(t, 4, report.Records())
	assert.NoDirExists(t, dir)
}

func TestMigrateLegacy_ConflictLeavesLegacyIntact(t *testing.T) {
	ctx := context.Background()
	dir, pubs := seedLegacyStore(t)
	daos := newDAOs(t)

	// The sealed store already holds a different key under the same name.
	client := sealedClient(t, daos)
	existing, err := client.Keys().Generate(ctx, xkmsssh.GenerateRequest{
		Scope: "user", Owner: "alice", Name: "fleet-deploy", Algorithm: "ed25519",
	})
	require.NoError(t, err)
	require.NotEqual(t, pubs["fleet-deploy"], existing.PublicKey)

	key := keyRecordPath(t, "alice", "fleet-deploy")
	_, err = MigrateLegacy(ctx, dir, daos, nil)
	var conflict *RecordConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, key, conflict.Key)

	stored, err := client.Keys().Get(ctx, xkmsssh.GetKeyRequest{Scope: "user", Owner: "alice", Name: "fleet-deploy"})
	require.NoError(t, err)
	assert.Equal(t, existing.PublicKey, stored.PublicKey, "a conflicting record must not be overwritten")
	requireLegacyIntact(t, dir)
}

func TestMigrateLegacy_UnparseableKeyRecordLeavesLegacyIntact(t *testing.T) {
	ctx := context.Background()
	dir, _ := seedLegacyStore(t)

	backend, err := xkmssdk.NewFileStorageBackend(dir)
	require.NoError(t, err)
	require.NoError(t, backend.Put(ctx, keyRecordPath(t, "alice", "corrupt"), []byte("not an envelope")))
	require.NoError(t, backend.Close())

	_, err = MigrateLegacy(ctx, dir, newDAOs(t), nil)
	var verifyErr *KeyVerificationError
	var unparsed *UnparsedKeysError
	require.True(t, errors.As(err, &verifyErr) || errors.As(err, &unparsed),
		"an unparseable key record must stop the migration, got %v", err)
	requireLegacyIntact(t, dir)
}

// failingBackend fails the configured operation and delegates the rest. It
// forwards the inner backend's guarded writes, which the DAO stores require.
type failingBackend struct {
	xkmssdk.StorageBackend
	failPut bool
	failGet bool
	corrupt bool
}

// guardedWriter is the guarded edit and release a backend offers beside
// storage.Backend's PutIfAbsent.
type guardedWriter interface {
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, []byte, error)
	CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
}

var (
	errInjected       = errors.New("injected storage failure")
	errNoGuardedWrite = errors.New("inner backend offers no guarded writes")
)

func (b *failingBackend) Put(ctx context.Context, key string, value []byte) error {
	if b.failPut {
		return errInjected
	}
	return b.StorageBackend.Put(ctx, key, value)
}

func (b *failingBackend) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if b.failPut {
		return false, errInjected
	}
	return b.StorageBackend.PutIfAbsent(ctx, key, value)
}

func (b *failingBackend) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, []byte, error) {
	if b.failPut {
		return false, nil, errInjected
	}
	inner, ok := b.StorageBackend.(guardedWriter)
	if !ok {
		return false, nil, errNoGuardedWrite
	}
	return inner.CompareAndSwap(ctx, key, expected, next)
}

func (b *failingBackend) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	inner, ok := b.StorageBackend.(guardedWriter)
	if !ok {
		return false, errNoGuardedWrite
	}
	return inner.CompareAndDelete(ctx, key, expected)
}

func (b *failingBackend) Get(ctx context.Context, key string) ([]byte, error) {
	if b.failGet {
		return nil, errInjected
	}
	value, err := b.StorageBackend.Get(ctx, key)
	if err != nil || !b.corrupt {
		return value, err
	}
	return append(value, '!'), nil
}

func TestMigrateLegacy_SealedStoreFailures(t *testing.T) {
	tests := []struct {
		name    string
		backend func(xkmssdk.StorageBackend) xkmssdk.StorageBackend
		check   func(t *testing.T, err error)
	}{
		{
			name: "write fails",
			backend: func(inner xkmssdk.StorageBackend) xkmssdk.StorageBackend {
				return &failingBackend{StorageBackend: inner, failPut: true}
			},
			check: func(t *testing.T, err error) {
				var sealedErr *SealedStoreError
				require.ErrorAs(t, err, &sealedErr)
				assert.Equal(t, "import", sealedErr.Op)
				assert.ErrorIs(t, err, errInjected)
			},
		},
		{
			// The conflict check reads every legacy key from the sealed
			// stores before anything is written.
			name: "read fails",
			backend: func(inner xkmssdk.StorageBackend) xkmssdk.StorageBackend {
				return &failingBackend{StorageBackend: inner, failGet: true}
			},
			check: func(t *testing.T, err error) {
				var sealedErr *SealedStoreError
				require.ErrorAs(t, err, &sealedErr)
				assert.Equal(t, "get", sealedErr.Op)
				assert.ErrorIs(t, err, errInjected)
			},
		},
		{
			name: "read-back differs",
			backend: func(inner xkmssdk.StorageBackend) xkmssdk.StorageBackend {
				return &failingBackend{StorageBackend: inner, corrupt: true}
			},
			check: func(t *testing.T, err error) {
				var verifyErr *KeyVerificationError
				require.ErrorAs(t, err, &verifyErr)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, _ := seedLegacyStore(t)
			_, err := MigrateLegacy(context.Background(), dir, sealedDAOs(t, tt.backend(newSealed(t))), nil)
			tt.check(t, err)
			requireLegacyIntact(t, dir)
		})
	}
}

// TestVerifyKey_RejectsForeignPrivateKey covers the check a byte comparison
// cannot: a sealed envelope whose public half was swapped for another key's
// passes the public-key comparison, and only the signature proves the private
// half is not that key's.
func TestVerifyKey_RejectsForeignPrivateKey(t *testing.T) {
	ctx := context.Background()
	dir, pubs := seedLegacyStore(t)

	// Graft the service key's public half onto fleet-deploy's private half.
	otherPath, err := sshscope.KindKeys.RecordPath(sshscope.Service, "agent-quicbaas", "agent-quicbaas-signing")
	require.NoError(t, err)
	var other map[string]any
	require.NoError(t, json.Unmarshal(recordBytes(t, dir, otherPath), &other))
	key := keyRecordPath(t, "alice", "fleet-deploy")
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(recordBytes(t, dir, key), &envelope))
	envelope["pub"] = other["pub"]
	envelope["fp"] = other["fp"]
	tampered, err := json.Marshal(envelope)
	require.NoError(t, err)
	daos := newDAOs(t)
	require.NoError(t, importRecords(ctx, []record{{key: key, value: tampered}}, daos))
	client := sealedClient(t, daos)

	otherPub, _ := other["pub"].(string)
	otherFP, _ := other["fp"].(string)
	claimed := &xkmsssh.Key{Scope: "user", Owner: "alice", Name: "fleet-deploy", PublicKey: otherPub, Fingerprint: otherFP}
	err = verifyKey(ctx, client.Keys(), claimed)
	var verifyErr *KeyVerificationError
	require.ErrorAs(t, err, &verifyErr)
	assert.Contains(t, verifyErr.Reason, "does not verify")
	assert.NotEqual(t, pubs["fleet-deploy"], otherPub)
}

func TestVerifyKey_Failures(t *testing.T) {
	ctx := context.Background()
	client := sealedClient(t, newDAOs(t))
	key, err := client.Keys().Generate(ctx, xkmsssh.GenerateRequest{Scope: "user", Owner: "alice", Name: "k", Algorithm: "ed25519"})
	require.NoError(t, err)

	tests := []struct {
		name   string
		legacy *xkmsssh.Key
		reason string
	}{
		{
			name:   "missing from the sealed store",
			legacy: &xkmsssh.Key{Scope: "user", Owner: "alice", Name: "absent", PublicKey: key.PublicKey, Fingerprint: key.Fingerprint},
			reason: "read sealed key",
		},
		{
			name:   "public key differs",
			legacy: &xkmsssh.Key{Scope: "user", Owner: "alice", Name: "k", PublicKey: "ssh-ed25519 AAAA", Fingerprint: key.Fingerprint},
			reason: "differs",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := verifyKey(ctx, client.Keys(), tt.legacy)
			var verifyErr *KeyVerificationError
			require.ErrorAs(t, err, &verifyErr)
			assert.Contains(t, verifyErr.Reason, tt.reason)
		})
	}
	require.NoError(t, verifyKey(ctx, client.Keys(), key))
}

func TestMigrateLegacy_ResumesInterruptedWipe(t *testing.T) {
	dir, _ := seedLegacyStore(t)
	require.NoError(t, os.Rename(dir, dir+wipingSuffix))

	report, err := MigrateLegacy(context.Background(), dir, newDAOs(t), nil)
	require.NoError(t, err)
	assert.True(t, report.Found)
	assert.True(t, report.ResumedWipe)
	assert.Zero(t, report.Records(), "an interrupted wipe was already migrated")
	assert.NoDirExists(t, dir+wipingSuffix)
}

func TestMigrateLegacy_InvalidInput(t *testing.T) {
	tests := []struct {
		name   string
		dir    string
		sealed *qrdbsdk.DAOFactory
		field  string
	}{
		{name: "no legacy dir", dir: "", sealed: newDAOs(t), field: "legacyDir"},
		{name: "no sealed store", dir: LegacyDir(t.TempDir()), sealed: nil, field: "daos"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := MigrateLegacy(context.Background(), tt.dir, tt.sealed, nil)
			var nilErr *NilInputError
			require.ErrorAs(t, err, &nilErr)
			assert.Equal(t, tt.field, nilErr.Field)
		})
	}
}

func TestMigrateLegacy_LegacyPathIsNotADirectory(t *testing.T) {
	dir := LegacyDir(t.TempDir())
	require.NoError(t, os.WriteFile(dir, []byte("x"), 0o600))

	_, err := MigrateLegacy(context.Background(), dir, newDAOs(t), nil)
	var unexpected *UnexpectedEntryError
	require.ErrorAs(t, err, &unexpected)
	assert.Equal(t, dir, unexpected.Path)
	assert.FileExists(t, dir)
}

func TestLegacyPresent(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  bool
	}{
		{name: "absent", setup: func(*testing.T, string) {}, want: false},
		{name: "legacy store", setup: func(t *testing.T, dir string) { require.NoError(t, os.MkdirAll(dir, 0o700)) }, want: true},
		{name: "interrupted wipe", setup: func(t *testing.T, dir string) { require.NoError(t, os.MkdirAll(dir+wipingSuffix, 0o700)) }, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := LegacyDir(t.TempDir())
			tt.setup(t, dir)
			got, err := LegacyPresent(dir)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestLegacyPresent_NotADirectory(t *testing.T) {
	dir := LegacyDir(t.TempDir())
	require.NoError(t, os.WriteFile(dir, []byte("x"), 0o600))

	_, err := LegacyPresent(dir)
	var unexpected *UnexpectedEntryError
	require.ErrorAs(t, err, &unexpected)
}

func TestLegacyDir(t *testing.T) {
	assert.Equal(t, filepath.Join("/var/lib/quicbaas", "xkms-ssh"), LegacyDir("/var/lib/quicbaas"))
}
