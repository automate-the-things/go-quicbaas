package iam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// slowDeleteKV is a flat in-memory KVStore whose Delete takes a fixed time,
// like a replicated write, and records how many deletes run at once.
type slowDeleteKV struct {
	mu          sync.Mutex
	data        map[string][]byte
	delay       time.Duration
	failKey     string
	failErr     error
	inFlight    int
	maxInFlight int
}

var _ interfaces.KVStore = (*slowDeleteKV)(nil)

func newSlowDeleteKV() *slowDeleteKV {
	return &slowDeleteKV{data: make(map[string][]byte)}
}

func (s *slowDeleteKV) Put(_ context.Context, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = append([]byte(nil), value...)
	return nil
}

func (s *slowDeleteKV) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	if !ok {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "slow.get"}
	}
	return append([]byte(nil), v...), nil
}

func (s *slowDeleteKV) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	s.inFlight++
	if s.inFlight > s.maxInFlight {
		s.maxInFlight = s.inFlight
	}
	delay := s.delay
	s.mu.Unlock()

	if delay > 0 {
		time.Sleep(delay)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.inFlight--
	if s.failKey != "" && key == s.failKey {
		return s.failErr
	}
	delete(s.data, key)
	return nil
}

func (s *slowDeleteKV) Scan(_ context.Context, prefix string, fn func(key string, value []byte) error) error {
	type kv struct {
		k string
		v []byte
	}
	s.mu.Lock()
	var matches []kv
	for k, v := range s.data {
		if strings.HasPrefix(k, prefix) {
			matches = append(matches, kv{k: k, v: append([]byte(nil), v...)})
		}
	}
	s.mu.Unlock()
	for _, m := range matches {
		if err := fn(m.k, m.v); err != nil {
			return err
		}
	}
	return nil
}

func (s *slowDeleteKV) List(_ context.Context, prefix string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.data {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func (s *slowDeleteKV) Exists(_ context.Context, key string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.data[key]
	return ok, nil
}

func (s *slowDeleteKV) has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.data[key]
	return ok
}

func (s *slowDeleteKV) peakInFlight() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxInFlight
}

const latTenant = "lat-tenant"

// seedLatencyTenant stores a tenant with 24 roles, 24 role-name index
// entries, 24 policies, 24 sessions and 8 apps, and returns the keys by kind.
func seedLatencyTenant(t *testing.T, kv *slowDeleteKV) (all []string, sessions []string) {
	t.Helper()
	ctx := context.Background()
	put := func(key string, value []byte) {
		require.NoError(t, kv.Put(ctx, key, value))
		all = append(all, key)
	}

	rec, err := json.Marshal(Tenant{ID: latTenant})
	require.NoError(t, err)
	put(tenantKey(latTenant), rec)
	put(tenantSettingsKey(latTenant), []byte("{}"))
	put(tenantQuotaKey(latTenant), []byte("{}"))

	for i := 0; i < 24; i++ {
		put(roleKey(latTenant, fmt.Sprintf("r%02d", i)), []byte("{}"))
		put(roleNameIndexKey(latTenant, fmt.Sprintf("n%02d", i)), []byte(fmt.Sprintf("r%02d", i)))
		put(policyKey(latTenant, fmt.Sprintf("p%02d", i)), []byte("{}"))
		sk := sessionKey(latTenant, fmt.Sprintf("s%02d", i))
		put(sk, []byte("{}"))
		sessions = append(sessions, sk)
	}

	for i := 0; i < 8; i++ {
		clientID := fmt.Sprintf("%s%s%s%02d", ClientIDPrefix, latTenant, ClientIDSeparator, i)
		require.Equal(t, latTenant, TenantFromClientID(clientID))
		put(KeyPrefixTenant+latTenant+KeyPrefixApp+clientID, []byte(clientID))
		put(appKey(latTenant, clientID), []byte("{}"))
		put(legacyAppKey(clientID), []byte("{}"))
		put(KeyPrefixAppIndex+clientID, []byte(latTenant))
	}
	return all, sessions
}

func TestBackendStorage_DeleteTenantCascadeIsBoundedConcurrent(t *testing.T) {
	kv := newSlowDeleteKV()
	all, _ := seedLatencyTenant(t, kv)
	kv.delay = 25 * time.Millisecond

	storage := NewBackendStorage(kv)
	start := time.Now()
	err := storage.DeleteTenant(context.Background(), latTenant)
	elapsed := time.Since(start)
	peak := kv.peakInFlight()
	t.Logf("tenant delete elapsed=%s max in-flight=%d", elapsed, peak)

	require.NoError(t, err)
	for _, key := range all {
		require.False(t, kv.has(key), "key %q left after tenant delete", key)
	}
	require.Less(t, elapsed, 1500*time.Millisecond,
		"tenant delete must not pay one store round trip per record in series")
	require.GreaterOrEqual(t, peak, 2, "tenant delete must remove records concurrently")
	require.LessOrEqual(t, peak, 8, "tenant delete must bound its concurrent deletes")
}

func TestBackendStorage_DeleteTenantCascadeReturnsDeleteError(t *testing.T) {
	kv := newSlowDeleteKV()
	_, sessions := seedLatencyTenant(t, kv)
	failErr := errors.New("role delete failed")
	kv.failKey = roleKey(latTenant, "r07")
	kv.failErr = failErr

	err := NewBackendStorage(kv).DeleteTenant(context.Background(), latTenant)
	require.Error(t, err)
	require.True(t, errors.Is(err, failErr), "error must wrap the failed delete: %v", err)

	var qbErr *dberrors.QBError
	require.True(t, errors.As(err, &qbErr), "error must be a QBError: %v", err)
	require.Equal(t, "iam.tenant.delete.roles", qbErr.Op)

	require.True(t, kv.has(tenantKey(latTenant)), "tenant record must remain after a failed cascade")
	for _, key := range sessions {
		require.True(t, kv.has(key), "session %q deleted after an earlier phase failed", key)
	}
}
