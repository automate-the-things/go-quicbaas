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

// Package sshstore moves the legacy plaintext go-xkms SSH file store into the
// barrier-sealed store quicbaasd serves SSH from, proves every record arrived
// intact, and then destroys the plaintext.
//
// quicbaasd used to keep SSH private keys, host pins and authorized-keys
// entries as files under <data-dir>/xkms-ssh. The store now lives in the
// embedded qrdb node's barrier-encrypted keyspace; this package performs the
// one-time move on the first boot that finds the old directory.
package sshstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	sshscope "github.com/jeremyhahn/go-xkms/pkg/ssh/scope"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsssh "github.com/jeremyhahn/go-xkms/sdk/go/client/ssh"
	gossh "golang.org/x/crypto/ssh"
)

const (
	// LegacyDirName is the directory under the data dir that held the SSH
	// store as plaintext files before it moved behind the barrier.
	LegacyDirName = "xkms-ssh"

	// wipingSuffix marks a legacy tree that has been migrated and verified
	// and is being destroyed. A boot that finds it finishes the wipe.
	wipingSuffix = ".wiping"

	// recordPrefix is the namespace go-xkms keeps every SSH record under.
	// Within it, go-xkms's scope layout (pkg/ssh/scope) places a record at
	// ssh/{shared|users/<owner>|services/<owner>}/<kind>/<name>; the kinds
	// are classified with that layout's own matcher, never re-derived here.
	recordPrefix = sshscope.Feature + "/"

	// challengeSize is the length of the random message each migrated key
	// signs to prove the sealed copy holds the legacy private key.
	challengeSize = 32
)

// Report describes one migration run.
type Report struct {
	// LegacyDir is the legacy store directory that was examined.
	LegacyDir string

	// Found is true when a legacy store or an interrupted wipe was present.
	Found bool

	// ResumedWipe is true when a previous run had migrated and verified the
	// store but was interrupted while destroying it; this run finished that.
	ResumedWipe bool

	// Keys, KnownHosts and AuthorizedKeys count the records migrated by kind.
	// Other counts records under the SSH namespace of no known kind; they
	// are migrated byte for byte like the rest.
	Keys           int
	KnownHosts     int
	AuthorizedKeys int
	Other          int
}

// Records returns the total number of records migrated.
func (r Report) Records() int {
	return r.Keys + r.KnownHosts + r.AuthorizedKeys + r.Other
}

// LegacyDir returns the legacy plaintext store directory under dataDir.
func LegacyDir(dataDir string) string {
	return filepath.Join(dataDir, LegacyDirName)
}

// LegacyPresent reports whether legacyDir, or an interrupted wipe of it,
// still exists on disk.
func LegacyPresent(legacyDir string) (bool, error) {
	for _, dir := range []string{legacyDir, legacyDir + wipingSuffix} {
		exists, err := dirExists(dir)
		if err != nil || exists {
			return exists, err
		}
	}
	return false, nil
}

// MigrateLegacy moves every record of the legacy file store at legacyDir into
// the DAO-backed SSH stores daos serves, then destroys the legacy files.
//
// The records are imported by go-xkms's own legacy migration
// (xkmsssh.MigrateLegacyStores). Before anything moves, the legacy records are
// decoded in a scratch store so every key record is known to parse; a record
// that does not is an *UnparsedKeysError and nothing is moved. After the
// import, each key must prove that its sealed copy holds the same key pair:
// the public key and fingerprint must match, and a signature over a random
// challenge made by the sealed signer must verify against the legacy public
// key. The legacy tree is destroyed only after every key passes. Each file is
// overwritten with random bytes and synced before it is unlinked.
//
// Any failure leaves the legacy tree in place and returns a typed error. The
// run is idempotent: the import deletes each legacy record only once it has
// been imported, so a boot that failed part-way can simply retry.
//
// provider is the backend provider the sealed store serves with. It is needed
// only to verify backend-backed keys, and may be nil when there are none.
// daos stays owned by the caller.
//
// When neither legacyDir nor an interrupted wipe of it exists, MigrateLegacy
// returns a Report with Found false and does nothing.
func MigrateLegacy(ctx context.Context, legacyDir string, daos *qrdbsdk.DAOFactory, provider xkmsssh.BackendProvider) (Report, error) {
	report := Report{LegacyDir: legacyDir}
	if legacyDir == "" {
		return report, &NilInputError{Field: "legacyDir"}
	}
	if daos == nil {
		return report, &NilInputError{Field: "daos"}
	}

	tombstone := legacyDir + wipingSuffix
	interrupted, err := dirExists(tombstone)
	if err != nil {
		return report, err
	}
	if interrupted {
		report.Found = true
		report.ResumedWipe = true
		if err := wipeTree(tombstone); err != nil {
			return report, err
		}
	}

	present, err := dirExists(legacyDir)
	if err != nil || !present {
		return report, err
	}
	report.Found = true

	if err := migrate(ctx, legacyDir, daos, provider, &report); err != nil {
		return report, err
	}

	// Rename first so an interrupted wipe is recognisable as already
	// migrated and verified, and is never read as a store to migrate.
	if err := os.Rename(legacyDir, tombstone); err != nil {
		return report, &LegacyStoreError{Op: "rename", Path: legacyDir, Err: err}
	}
	return report, wipeTree(tombstone)
}

// record is one raw key/value pair of the legacy store.
type record struct {
	key   string
	value []byte
}

// migrate imports and verifies every legacy record. The legacy store is closed
// before it returns, so the caller can safely destroy its files.
func migrate(ctx context.Context, legacyDir string, daos *qrdbsdk.DAOFactory, provider xkmsssh.BackendProvider, report *Report) (err error) {
	legacy, err := xkmssdk.NewFileStorageBackend(legacyDir)
	if err != nil {
		return &LegacyStoreError{Op: "open", Path: legacyDir, Err: err}
	}
	defer func() {
		if cerr := legacy.Close(); cerr != nil {
			err = errors.Join(err, &LegacyStoreError{Op: "close", Path: legacyDir, Err: cerr})
		}
	}()

	records, err := readRecords(ctx, legacy, legacyDir)
	defer func() {
		for _, r := range records {
			clear(r.value)
		}
	}()
	if err != nil {
		return err
	}
	for _, r := range records {
		switch recordKind(r.key) {
		case sshscope.KindKeys:
			report.Keys++
		case sshscope.KindKnownHosts:
			report.KnownHosts++
		case sshscope.KindAuthorizedKeys:
			report.AuthorizedKeys++
		default:
			report.Other++
		}
	}

	legacyKeys, err := decodeLegacyKeys(ctx, records)
	if err != nil {
		return err
	}
	if len(legacyKeys) != report.Keys {
		return &UnparsedKeysError{Records: report.Keys, Parsed: len(legacyKeys)}
	}

	// The import upserts, so a key the sealed stores already hold with a
	// different key pair is refused here, before anything is written.
	if err := checkConflicts(ctx, legacyKeys, daos); err != nil {
		return err
	}
	if err := importRecords(ctx, records, daos); err != nil {
		return err
	}
	return verifyKeys(ctx, legacyKeys, daos, provider)
}

// checkConflicts returns a *RecordConflictError for the first legacy key the
// sealed stores already hold with a different public key. A key they hold
// with the same public key was moved by an earlier run and is accepted.
func checkConflicts(ctx context.Context, legacyKeys []*xkmsssh.Key, daos *qrdbsdk.DAOFactory) (err error) {
	sealed, err := openClient(daos, nil)
	if err != nil {
		return &SealedStoreError{Op: "open", Key: recordPrefix, Err: err}
	}
	defer func() {
		err = errors.Join(err, sealed.Close())
	}()
	for _, k := range legacyKeys {
		got, err := sealed.Keys().Get(ctx, xkmsssh.GetKeyRequest{Scope: k.Scope, Owner: k.Owner, Name: k.Name})
		switch {
		case err != nil && xkmsssh.HTTPStatusForError(err) == http.StatusNotFound:
			// A key store's Get reports a missing key as its typed
			// key-not-found error, which the SDK classifies as not found.
			continue
		case err != nil:
			return &SealedStoreError{Op: "get", Key: k.Scope + "/" + k.Owner + "/" + k.Name, Err: err}
		case got.PublicKey != k.PublicKey || got.Fingerprint != k.Fingerprint:
			return &RecordConflictError{Key: keyRecordKey(k)}
		}
	}
	return nil
}

// keyRecordKey returns the legacy record key of k, or its scope/owner/name id
// when the scope layout cannot place it.
func keyRecordKey(k *xkmsssh.Key) string {
	owner := k.Owner
	if sshscope.Scope(k.Scope) == sshscope.Tenant {
		owner = ""
	}
	if path, err := sshscope.KindKeys.RecordPath(sshscope.Scope(k.Scope), owner, k.Name); err == nil {
		return path
	}
	return k.Scope + "/" + k.Owner + "/" + k.Name
}

// importRecords imports a staged copy of records into the stores daos serves.
// The import deletes each record from its source once it has moved, so it
// runs over the copy: the legacy files stay whole until every key is verified.
func importRecords(ctx context.Context, records []record, daos *qrdbsdk.DAOFactory) (err error) {
	staged := xkmssdk.NewStorageMemory()
	defer func() {
		err = errors.Join(err, staged.Close())
	}()
	for _, r := range records {
		if err := staged.Put(ctx, r.key, r.value); err != nil {
			return &SealedStoreError{Op: "stage", Key: r.key, Err: err}
		}
	}
	if _, err := xkmsssh.MigrateLegacyStores(ctx, staged, daos); err != nil {
		return &SealedStoreError{Op: "import", Key: recordPrefix, Err: err}
	}
	return nil
}

// readRecords returns every record under the SSH namespace, sorted by key.
func readRecords(ctx context.Context, backend xkmssdk.StorageBackend, legacyDir string) ([]record, error) {
	var records []record
	err := backend.Scan(ctx, recordPrefix, func(key string, value []byte) error {
		records = append(records, record{key: key, value: bytes.Clone(value)})
		return nil
	})
	if err != nil {
		return records, &LegacyStoreError{Op: "scan", Path: legacyDir, Err: err}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].key < records[j].key })
	return records, nil
}

// recordKind returns the store kind of a record key, or "" when the key is
// not a record of a known kind. The key is matched against the paths go-xkms's
// scope layout builds, so the layout is never re-derived here.
func recordKind(key string) sshscope.Kind {
	parts := strings.Split(key, "/")
	if len(parts) < 4 {
		return ""
	}
	name, owner := parts[len(parts)-1], parts[2]
	for _, kind := range []sshscope.Kind{sshscope.KindKeys, sshscope.KindKnownHosts, sshscope.KindAuthorizedKeys} {
		for _, sc := range []sshscope.Scope{sshscope.Tenant, sshscope.User, sshscope.Service} {
			o := owner
			if sc == sshscope.Tenant {
				o = ""
			}
			if path, err := kind.RecordPath(sc, o, name); err == nil && path == key {
				return kind
			}
		}
	}
	return ""
}

// decodeLegacyKeys decodes the legacy key records by importing a copy of
// records into a scratch in-memory store, and lists the keys it holds. A
// record that fails to decode is left out, which the caller's count check
// reports.
func decodeLegacyKeys(ctx context.Context, records []record) (keys []*xkmsssh.Key, err error) {
	src := xkmssdk.NewStorageMemory()
	scratch := xkmssdk.NewStorageMemory()
	defer func() {
		err = errors.Join(err, src.Close(), scratch.Close())
	}()
	for _, r := range records {
		if err := src.Put(ctx, r.key, r.value); err != nil {
			return nil, &KeyVerificationError{Key: r.key, Reason: "stage legacy record", Err: err}
		}
	}
	daos, err := xkmssdk.NewBackendDAOFactory(scratch)
	if err != nil {
		return nil, &KeyVerificationError{Key: string(sshscope.KindKeys), Reason: "open scratch store", Err: err}
	}
	var failed *xkmsssh.MigrateRecordsFailedError
	if _, err := xkmsssh.MigrateLegacyStores(ctx, src, daos); err != nil && !errors.As(err, &failed) {
		return nil, &KeyVerificationError{Key: string(sshscope.KindKeys), Reason: "decode legacy records", Err: err}
	}
	view, err := openClient(daos, nil)
	if err != nil {
		return nil, &KeyVerificationError{Key: string(sshscope.KindKeys), Reason: "open scratch store", Err: err}
	}
	defer func() {
		err = errors.Join(err, view.Close())
	}()
	keys, err = view.Keys().List(ctx, xkmsssh.ListKeysRequest{})
	if err != nil {
		return nil, &KeyVerificationError{Key: string(sshscope.KindKeys), Reason: "list legacy keys", Err: err}
	}
	return keys, nil
}

// openClient returns an embedded client over the stores daos serves.
func openClient(daos *qrdbsdk.DAOFactory, provider xkmsssh.BackendProvider) (xkmsssh.Client, error) {
	stores, err := xkmsssh.NewStores(daos)
	if err != nil {
		return nil, err
	}
	return xkmsssh.NewEmbedded(xkmsssh.EmbeddedOptions{Stores: stores, BackendProvider: provider})
}

// verifyKeys proves every legacy key is usable from the sealed stores.
func verifyKeys(ctx context.Context, legacyKeys []*xkmsssh.Key, daos *qrdbsdk.DAOFactory, provider xkmsssh.BackendProvider) (err error) {
	verifier, err := openClient(daos, provider)
	if err != nil {
		return &KeyVerificationError{Key: string(sshscope.KindKeys), Reason: "open sealed store", Err: err}
	}
	defer func() {
		err = errors.Join(err, verifier.Close())
	}()
	for _, k := range legacyKeys {
		if err := verifyKey(ctx, verifier.Keys(), k); err != nil {
			return err
		}
	}
	return nil
}

// verifyKey proves the sealed copy of legacyKey holds the same key pair.
func verifyKey(ctx context.Context, sealed xkmsssh.KeysClient, legacyKey *xkmsssh.Key) error {
	id := legacyKey.Scope + "/" + legacyKey.Owner + "/" + legacyKey.Name
	req := xkmsssh.GetKeyRequest{Scope: legacyKey.Scope, Owner: legacyKey.Owner, Name: legacyKey.Name}

	got, err := sealed.Get(ctx, req)
	if err != nil {
		return &KeyVerificationError{Key: id, Reason: "read sealed key", Err: err}
	}
	if got.PublicKey != legacyKey.PublicKey || got.Fingerprint != legacyKey.Fingerprint {
		return &KeyVerificationError{Key: id, Reason: "sealed public key differs from the legacy public key"}
	}

	legacyPub, _, _, _, err := gossh.ParseAuthorizedKey([]byte(legacyKey.PublicKey))
	if err != nil {
		return &KeyVerificationError{Key: id, Reason: "parse legacy public key", Err: err}
	}
	signer, err := sealed.Signer(ctx, req)
	if err != nil {
		return &KeyVerificationError{Key: id, Reason: "open sealed signer", Err: err}
	}
	challenge := make([]byte, challengeSize)
	if _, err := rand.Read(challenge); err != nil {
		return &KeyVerificationError{Key: id, Reason: "generate challenge", Err: err}
	}
	sig, err := signer.Sign(rand.Reader, challenge)
	if err != nil {
		return &KeyVerificationError{Key: id, Reason: "sign challenge with the sealed key", Err: err}
	}
	if err := legacyPub.Verify(challenge, sig); err != nil {
		return &KeyVerificationError{Key: id, Reason: "sealed signature does not verify against the legacy public key", Err: err}
	}
	return nil
}

// dirExists reports whether path is an existing directory. A path that exists
// but is not a directory is an *UnexpectedEntryError.
func dirExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, &LegacyStoreError{Op: "stat", Path: path, Err: err}
	}
	if !info.IsDir() {
		return false, &UnexpectedEntryError{Path: path, Mode: info.Mode().Type()}
	}
	return true, nil
}
