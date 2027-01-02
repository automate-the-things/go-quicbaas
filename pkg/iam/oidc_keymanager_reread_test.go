package iam

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// rereadSigningBackend is a registered backend instance whose key-material
// reads these tests count and fail.
const rereadSigningBackend = "reread-signing"

// Messages of the two warnings and the start line the key manager logs.
const (
	rereadLogRepaired = "another signing key than the stored one"
	rereadLogFailed   = "could not refresh the signing key"
	rereadLogLoaded   = "signing key loaded"
)

var errRereadStorage = errors.New("key storage is down")

// rereadStorage counts the reads of key material and fails them while down.
// While a gate is set it holds each read until the gate is closed.
type rereadStorage struct {
	xkmssdk.StorageBackend
	gets atomic.Int64
	down atomic.Bool
	gate atomic.Pointer[chan struct{}]
}

// Get counts the read, waits on any gate, and delegates it, or fails while
// the store is down.
func (s *rereadStorage) Get(ctx context.Context, key string) ([]byte, error) {
	s.gets.Add(1)
	if gate := s.gate.Load(); gate != nil {
		<-*gate
	}
	if s.down.Load() {
		return nil, errRereadStorage
	}
	return s.StorageBackend.Get(ctx, key)
}

// setupRereadBackend registers rereadSigningBackend beside the shared one.
func setupRereadBackend(t *testing.T) *rereadStorage {
	t.Helper()
	keys, _ := setupRereadStores(t)
	return keys
}

// setupRereadStores is setupRereadBackend that returns the store of the
// key-version records too.
func setupRereadStores(t *testing.T) (*rereadStorage, *countingStorage) {
	t.Helper()
	records := setupSharedSigningXKMS(t)
	keys := &rereadStorage{StorageBackend: xkmssdk.NewStorageMemory()}
	software, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{KeyStorage: keys})
	if err != nil {
		t.Fatalf("software backend: %v", err)
	}
	backend, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     software,
		CertStorage: xkmssdk.NewStorageMemory(),
	})
	if err != nil {
		t.Fatalf("service backend: %v", err)
	}
	if err := xkms.RegisterBackend(rereadSigningBackend, backend); err != nil {
		t.Fatalf("register backend: %v", err)
	}
	return keys, records
}

// newRereadManager builds a node's manager of the signing key on backend.
func newRereadManager(t *testing.T, backend string) *SigningKeyManager {
	t.Helper()
	m, err := NewSigningKeyManagerFromXKMSBackend(OIDCSigningKeyCN, "", backend)
	if err != nil {
		t.Fatalf("signing key manager: %v", err)
	}
	return m
}

// holdForeignKey makes m hold a key the store does not hold under m's name as
// its current key, and returns that key's kid.
func holdForeignKey(t *testing.T, m *SigningKeyManager) string {
	t.Helper()
	other, err := NewSigningKeyManagerFromXKMSBackend("foreign-"+m.cn, m.tenantID, m.storeType)
	if err != nil {
		t.Fatalf("foreign key: %v", err)
	}
	foreign := other.load().current
	held := m.load()
	if foreign.kid == held.current.kid {
		t.Fatal("the foreign key is the stored key")
	}
	m.snap.Store(&keySnapshot{current: foreign, previous: held.previous, adopted: held.adopted, version: held.version})
	return foreign.kid
}

// TestOIDCProvider_ForeignKeyNodeReadsStoredKeyAgain proves a node that holds
// another signing key than the store verifies a token signed with the stored
// key at the first lookup, signs with the stored key from then on, and still
// verifies the tokens it signed before. The version record says nothing of
// the difference: it is absent, or names the version the node holds.
func TestOIDCProvider_ForeignKeyNodeReadsStoredKeyAgain(t *testing.T) {
	for name, rotated := range map[string]bool{"no version record": false, "record at the held version": true} {
		t.Run(name, func(t *testing.T) {
			setupSharedSigningXKMS(t)
			a := newSharedSigningNode(t, "")
			earlierTok := a.mint(t, "ordinary-tenant")
			if rotated {
				if err := a.global.Rotate(); err != nil {
					t.Fatalf("A rotate: %v", err)
				}
			}
			b := newSharedSigningNode(t, "")
			version := b.global.load().version
			if (version != 0) != rotated {
				t.Fatalf("B holds version %d, rotated %v", version, rotated)
			}
			foreignKID := holdForeignKey(t, b.global)
			foreignTok := b.mint(t, "ordinary-tenant")
			if kid, _ := xkms.JWTExtractKID(foreignTok); kid != foreignKID {
				t.Fatalf("B signed with %q, want its foreign key %q", kid, foreignKID)
			}
			logs := captureDefaultLog(t)

			storedTok := a.mint(t, "ordinary-tenant")
			storedKID, _ := xkms.JWTExtractKID(storedTok)
			if _, err := b.provider.parseVerifiedAccessTokenClaims(context.Background(), storedTok); err != nil {
				t.Fatalf("B verifying a token of the stored key: %v", err)
			}
			if kid, _, _ := b.global.Current(); kid != storedKID {
				t.Fatalf("B signs with %q, want the stored key %q", kid, storedKID)
			}
			if got := b.global.load().version; got != version {
				t.Fatalf("B holds version %d after the repair, want %d", got, version)
			}
			if _, err := b.provider.parseVerifiedAccessTokenClaims(context.Background(), foreignTok); err != nil {
				t.Fatalf("B verifying a token it signed before the repair: %v", err)
			}
			if _, err := b.provider.parseVerifiedAccessTokenClaims(context.Background(), earlierTok); err != nil {
				t.Fatalf("B verifying a token of the version before the stored one: %v", err)
			}
			wantKeys := 2
			if rotated {
				wantKeys = 3
			}
			if got := b.global.JWKS().Keys; len(got) != wantKeys {
				t.Fatalf("B publishes %d keys, want %d", len(got), wantKeys)
			}
			if got := logs.String(); strings.Count(got, rereadLogRepaired) != 1 ||
				!strings.Contains(got, storedKID) || !strings.Contains(got, foreignKID) {
				t.Fatalf("want one warning naming %q and %q, got: %s", storedKID, foreignKID, got)
			}
		})
	}
}

// TestSigningKeyManager_FailedRereadKeepsKeysAndLogsOnce proves a store that
// cannot be read leaves the snapshot as it is, that the failure is logged
// once per interval on both background paths, and that the lookup's answer
// is UnknownKIDRefreshError with the cause: the kid may be a stored key's.
func TestSigningKeyManager_FailedRereadKeepsKeysAndLogsOnce(t *testing.T) {
	keys := setupRereadBackend(t)
	advance := fakeRefreshClock(t)
	m := newRereadManager(t, rereadSigningBackend)
	storedKID := m.load().current.kid
	foreignKID := holdForeignKey(t, m)
	held := m.load()
	logs := captureDefaultLog(t)
	keys.down.Store(true)

	lookup := func() {
		t.Helper()
		m.lastUnknownKIDRefresh.Store(0)
		_, err := m.PublicForKID(context.Background(), storedKID)
		if !errors.As(err, new(*UnknownKIDRefreshError)) || !errors.Is(err, errRereadStorage) {
			t.Fatalf("lookup while the store is down: %v, want UnknownKIDRefreshError with its cause", err)
		}
		if m.load() != held {
			t.Fatal("a failed read replaced the snapshot")
		}
	}
	lookup()
	lookup()
	advance(signingKeyRereadInterval)
	if kid, _, _ := m.Current(); kid != foreignKID {
		t.Fatalf("current kid %q, want the held %q", kid, foreignKID)
	}
	if got := logs.String(); strings.Count(got, rereadLogFailed) != 1 || !strings.Contains(got, errRereadStorage.Error()) {
		t.Fatalf("want one warning with the cause, got: %s", got)
	}
	advance(signingKeyRefreshWarnInterval)
	lookup()
	if got := logs.String(); strings.Count(got, rereadLogFailed) != 2 {
		t.Fatalf("want a second warning after the interval, got: %s", got)
	}

	keys.down.Store(false)
	m.lastUnknownKIDRefresh.Store(0)
	if _, err := m.PublicForKID(context.Background(), storedKID); err != nil {
		t.Fatalf("lookup once the store is back: %v", err)
	}
}

// TestSigningKeyManager_RereadNeverCreatesAKey proves the re-read of a key
// the store does not hold is an error that leaves the snapshot, and creates
// nothing.
func TestSigningKeyManager_RereadNeverCreatesAKey(t *testing.T) {
	setupSharedSigningXKMS(t)
	m := newRereadManager(t, sharedSigningBackend)
	held := m.load()
	m.cn = "never-created"
	for range 2 {
		if err := m.Refresh(); err == nil {
			t.Fatal("re-reading a key the store does not hold succeeded")
		}
	}
	if m.load() != held {
		t.Fatal("re-reading a missing key replaced the snapshot")
	}
}

// TestSigningKeyManager_UnknownKIDFloodRereadsOncePerInterval proves a flood
// of unknown kids reads the stored key only at the unknown-kid pace.
func TestSigningKeyManager_UnknownKIDFloodRereadsOncePerInterval(t *testing.T) {
	keys := setupRereadBackend(t)
	m := newRereadManager(t, rereadSigningBackend)
	keys.gets.Store(0)
	if err := m.Refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	perRefresh := keys.gets.Load()
	if perRefresh == 0 {
		t.Fatal("a refresh does not read the stored key")
	}

	const flood = 500
	keys.gets.Store(0)
	start := time.Now()
	for range flood {
		if _, err := m.PublicForKID(context.Background(), "never-issued-kid"); !errors.As(err, new(*UnknownKeyIDError)) {
			t.Fatalf("got %v, want UnknownKeyIDError", err)
		}
	}
	elapsed := time.Since(start)
	windows := int64(elapsed/unknownKIDRefreshInterval) + 1 + int64(elapsed/signingKeyRereadInterval) + 1
	if got, limit := keys.gets.Load(), perRefresh*windows; got == 0 || got > limit {
		t.Fatalf("%d unknown kids in %v read the stored key %d times, want 1..%d", flood, elapsed, got, limit)
	}
}

// TestSigningKeyManager_RoutineRefreshRepairsASigningNode proves a node that
// only signs, and so never meets a kid it does not hold, reads the stored key
// again on its routine refresh, at most once per signingKeyRereadInterval.
func TestSigningKeyManager_RoutineRefreshRepairsASigningNode(t *testing.T) {
	keys := setupRereadBackend(t)
	advance := fakeRefreshClock(t)
	m := newRereadManager(t, rereadSigningBackend)
	storedKID := m.load().current.kid
	foreignKID := holdForeignKey(t, m)

	keys.gets.Store(0)
	for range int(signingKeyRereadInterval/signingKeyRefreshInterval) - 1 {
		advance(signingKeyRefreshInterval)
		if kid, _, _ := m.Current(); kid != foreignKID {
			t.Fatalf("current kid %q before the interval passed, want %q", kid, foreignKID)
		}
	}
	if got := keys.gets.Load(); got != 0 {
		t.Fatalf("the routine refresh read the stored key %d times within the interval", got)
	}
	advance(signingKeyRefreshInterval)
	if kid, _, _ := m.Current(); kid != storedKID {
		t.Fatalf("current kid %q after the interval, want the stored %q", kid, storedKID)
	}
}

// TestNewSigningKeyManager_LogsLoadedKID proves a node names the signing key
// it loaded when it starts.
func TestNewSigningKeyManager_LogsLoadedKID(t *testing.T) {
	setupSharedSigningXKMS(t)
	logs := captureDefaultLog(t)
	m := newRereadManager(t, sharedSigningBackend)
	got := logs.String()
	for _, want := range []string{rereadLogLoaded, OIDCSigningKeyCN, sharedSigningBackend, m.load().current.kid, "level=INFO"} {
		if !strings.Contains(got, want) {
			t.Errorf("start log lacks %q: %s", want, got)
		}
	}
}
