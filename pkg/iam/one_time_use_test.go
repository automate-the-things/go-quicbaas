package iam

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// oneTimeUseCallers is how many goroutines race for one record.
const oneTimeUseCallers = 16

// raceTogether starts n calls of fn behind one barrier and returns each
// call's error.
func raceTogether(n int, fn func() error) []error {
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = fn()
		}(i)
	}
	close(start)
	wg.Wait()
	return errs
}

// guardedDeleteKV is a KV store with the guarded delete the server's stores have.
type guardedDeleteKV interface {
	interfaces.KVStore
	CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
}

// contestedKV holds every successful Get, once armed, until two callers have
// read: both then hold the same bytes and contest one guarded delete. A take
// that ignored a lost CompareAndDelete would hand the record to both.
type contestedKV struct {
	guardedDeleteKV
	mu       sync.Mutex
	armed    bool
	readers  int
	release  chan struct{}
	timedOut atomic.Bool
}

func newContestedKV(kv guardedDeleteKV) *contestedKV {
	return &contestedKV{guardedDeleteKV: kv, release: make(chan struct{})}
}

func (k *contestedKV) arm() {
	k.mu.Lock()
	k.armed = true
	k.mu.Unlock()
}

func (k *contestedKV) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := k.guardedDeleteKV.Get(ctx, key)
	if err != nil {
		return data, err
	}
	k.mu.Lock()
	hold := k.armed && k.readers < 2
	if hold {
		k.readers++
		if k.readers == 2 {
			close(k.release)
		}
	}
	k.mu.Unlock()
	if hold {
		select {
		case <-k.release:
		case <-time.After(10 * time.Second):
			k.timedOut.Store(true)
		}
	}
	return data, err
}

// contest runs take twice at once on a contested store and requires one
// winner and one not-found result.
func contest(t *testing.T, kv *contestedKV, take func() error, notFound func(error) bool) {
	t.Helper()
	kv.arm()
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = take()
		}(i)
	}
	wg.Wait()
	if kv.timedOut.Load() {
		t.Fatal("the two callers never both read the record")
	}
	winners := 0
	for _, err := range errs {
		switch {
		case err == nil:
			winners++
		case notFound(err):
		default:
			t.Errorf("the losing caller got %v, want a not-found error", err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d callers took one record after both read it, want exactly 1", winners)
	}
}

func TestOneTimeUse_AuthCode_ContestedGuardedDelete(t *testing.T) {
	ctx := context.Background()
	kv := newContestedKV(newMemStore())
	storage := NewBackendStorage(kv)
	if err := storage.StoreAuthCode(ctx, newAuthCode("code-contested")); err != nil {
		t.Fatalf("StoreAuthCode: %v", err)
	}
	contest(t, kv, func() error {
		_, err := storage.TakeAuthCode(ctx, "code-contested")
		return err
	}, dberrors.IsNotFound)
}

func TestOneTimeUse_LoginState_ContestedGuardedDelete(t *testing.T) {
	ctx := context.Background()
	kv := newContestedKV(newRoutingTestKV())
	states := NewBackendStateStorage(kv, nil)
	token := saveOneTimeUseState(t, states)
	contest(t, kv, func() error {
		_, err := states.TakeState(ctx, token)
		return err
	}, func(err error) bool { return errors.Is(err, ErrStateNotFound) })
}

// failingDeleteKV refuses every delete, guarded or not.
type failingDeleteKV struct {
	*memStore
	err error
}

func (k *failingDeleteKV) Delete(context.Context, string) error { return k.err }

func (k *failingDeleteKV) CompareAndDelete(context.Context, string, []byte) (bool, error) {
	return false, k.err
}

func newAuthCode(code string) *AuthCodeData {
	return &AuthCodeData{
		Code:      code,
		ClientID:  "client-1",
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}
}

// checkOneAuthCodeWinner runs ValidateAuthCode concurrently on one stored
// code and requires exactly one success; every other caller is refused as
// not found.
func checkOneAuthCodeWinner(t *testing.T, storage TokenStorage) {
	t.Helper()
	ctx := context.Background()
	if err := storage.StoreAuthCode(ctx, newAuthCode("code-once")); err != nil {
		t.Fatalf("StoreAuthCode: %v", err)
	}
	svc := &TokenService{storage: storage}

	errs := raceTogether(oneTimeUseCallers, func() error {
		_, err := svc.ValidateAuthCode(ctx, "code-once")
		return err
	})

	winners := 0
	for _, err := range errs {
		switch {
		case err == nil:
			winners++
		case dberrors.IsNotFound(err):
		default:
			t.Errorf("a refused caller got %v, want a not-found error", err)
		}
	}
	if winners != 1 {
		t.Fatalf("ValidateAuthCode succeeded %d times for one code, want exactly 1", winners)
	}
	if _, err := svc.ValidateAuthCode(ctx, "code-once"); !dberrors.IsNotFound(err) {
		t.Fatalf("ValidateAuthCode after use: got %v, want a not-found error", err)
	}
}

func TestOneTimeUse_AuthCode_BackendStorage(t *testing.T) {
	checkOneAuthCodeWinner(t, NewBackendStorage(newMemStore()))
}

func TestOneTimeUse_AuthCode_MemoryStorage(t *testing.T) {
	checkOneAuthCodeWinner(t, NewMemoryStorage())
}

func TestOneTimeUse_AuthCode_ExpiredCodeIsConsumed(t *testing.T) {
	ctx := context.Background()
	storage := NewBackendStorage(newMemStore())
	code := newAuthCode("code-expired")
	code.ExpiresAt = time.Now().Add(-time.Minute)
	if err := storage.StoreAuthCode(ctx, code); err != nil {
		t.Fatalf("StoreAuthCode: %v", err)
	}
	svc := &TokenService{storage: storage}
	if _, err := svc.ValidateAuthCode(ctx, "code-expired"); err == nil || dberrors.IsNotFound(err) {
		t.Fatalf("ValidateAuthCode on an expired code: got %v, want an expired error", err)
	}
	if _, err := storage.TakeAuthCode(ctx, "code-expired"); !dberrors.IsNotFound(err) {
		t.Fatalf("an expired code is still stored after validation: %v", err)
	}
}

func TestOneTimeUse_AuthCode_StoreWithoutGuardedDeleteRefusesIssuance(t *testing.T) {
	ctx := context.Background()
	kv := newMemStore()
	storage := NewBackendStorage(plainKV{kv})
	var unsupported *guardedDeleteUnsupportedError
	if err := storage.StoreAuthCode(ctx, newAuthCode("code-refused")); !errors.As(err, &unsupported) {
		t.Fatalf("StoreAuthCode on a store without a guarded delete: got %v, want *guardedDeleteUnsupportedError", err)
	}
	if _, err := kv.Get(ctx, authCodeKey("code-refused")); !dberrors.IsNotFound(err) {
		t.Fatalf("a refused authorization code was written: %v", err)
	}
	svc := &TokenService{storage: storage, config: &OIDCConfig{AuthCodeTTL: time.Minute}}
	if _, err := svc.GenerateAuthCode(ctx, &AuthorizeRequest{ClientID: "client-1"}, 1); !errors.As(err, &unsupported) {
		t.Fatalf("GenerateAuthCode on a store without a guarded delete: got %v, want *guardedDeleteUnsupportedError", err)
	}
	if keys, err := kv.List(ctx, authCodeKey("")); err != nil || len(keys) != 0 {
		t.Fatalf("GenerateAuthCode left authorization codes behind on refusal: %v, %v", keys, err)
	}
}

// A code stored before the store lost its guarded delete (or by another
// writer) is still refused at the take.
func TestOneTimeUse_AuthCode_StoreWithoutGuardedDeleteRefusesTake(t *testing.T) {
	ctx := context.Background()
	kv := newMemStore()
	if err := NewBackendStorage(kv).StoreAuthCode(ctx, newAuthCode("code-unguarded")); err != nil {
		t.Fatalf("StoreAuthCode: %v", err)
	}
	storage := NewBackendStorage(plainKV{kv})
	svc := &TokenService{storage: storage}
	if _, err := svc.ValidateAuthCode(ctx, "code-unguarded"); err == nil {
		t.Fatal("ValidateAuthCode succeeded on a store without a guarded delete, want a refusal")
	}
	var unsupported *guardedDeleteUnsupportedError
	if _, err := storage.TakeAuthCode(ctx, "code-unguarded"); !errors.As(err, &unsupported) {
		t.Fatalf("TakeAuthCode on a store without a guarded delete: got %v, want *guardedDeleteUnsupportedError", err)
	}
}

// countingProviderStorage counts provider lookups: HandleCallback looks the
// provider up only after it has taken the login state.
type countingProviderStorage struct {
	*MemoryProviderStorage
	lookups atomic.Int32
}

func (p *countingProviderStorage) GetProvider(ctx context.Context, tenantID, providerID string) (*ExternalProvider, error) {
	p.lookups.Add(1)
	return p.MemoryProviderStorage.GetProvider(ctx, tenantID, providerID)
}

func newOneTimeUseFederationManager(t *testing.T, states StateStorage) (*DefaultFederationManager, *countingProviderStorage) {
	t.Helper()
	providers := &countingProviderStorage{MemoryProviderStorage: NewMemoryProviderStorage()}
	manager, err := NewFederationManager(
		WithProviderStorage(providers),
		WithLinkStorage(NewMemoryFederationStorage()),
		WithStateStorage(states),
		WithFederationIdentityStore(newTestIdentityStore()),
		WithFederationAuditLogger(newFederationTestAuditLogger()),
	)
	if err != nil {
		t.Fatalf("NewFederationManager: %v", err)
	}
	return manager, providers
}

func saveOneTimeUseState(t *testing.T, states StateStorage) string {
	t.Helper()
	state := &LoginState{
		Nonce:      "state-once",
		TenantID:   "acme",
		ProviderID: "provider-1",
		ExpiresAt:  time.Now().Add(5 * time.Minute),
	}
	if err := states.SaveState(context.Background(), state); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	return state.Nonce
}

// checkOneStateWinner runs HandleCallback concurrently on one login state.
// No provider is registered, so the one caller that takes the state fails
// later at the provider lookup; every other caller must be refused because
// the state is gone.
func checkOneStateWinner(t *testing.T, states StateStorage) {
	t.Helper()
	manager, providers := newOneTimeUseFederationManager(t, states)
	token := saveOneTimeUseState(t, states)

	errs := raceTogether(oneTimeUseCallers, func() error {
		_, err := manager.HandleCallback(context.Background(), token, "auth-code")
		return err
	})

	for _, err := range errs {
		if err == nil {
			t.Errorf("HandleCallback succeeded without a registered provider")
		}
	}
	if takers := providers.lookups.Load(); takers != 1 {
		t.Fatalf("HandleCallback took one login state %d times, want exactly 1", takers)
	}
}

func TestOneTimeUse_LoginState_MemoryStateStorage(t *testing.T) {
	checkOneStateWinner(t, NewMemoryStateStorage())
}

func TestOneTimeUse_LoginState_BackendStateStorage(t *testing.T) {
	checkOneStateWinner(t, NewBackendStateStorage(newRoutingTestKV(), nil))
}

func TestOneTimeUse_LoginState_FailedTakeRefusesCallback(t *testing.T) {
	deleteErr := errors.New("delete refused")
	kv := &failingDeleteKV{memStore: newMemStore(), err: deleteErr}
	states := NewBackendStateStorage(kv, nil)
	manager, providers := newOneTimeUseFederationManager(t, states)
	token := saveOneTimeUseState(t, states)

	_, err := manager.HandleCallback(context.Background(), token, "auth-code")
	if !errors.Is(err, deleteErr) {
		t.Fatalf("HandleCallback with a state that cannot be consumed: got %v, want the refused delete", err)
	}
	var qbErr *dberrors.QBError
	if !errors.As(err, &qbErr) || dberrors.DescribesRequest(qbErr.Code) {
		t.Fatalf("HandleCallback with a state that cannot be consumed: got %v, want a server-class error", err)
	}
	if n := providers.lookups.Load(); n != 0 {
		t.Fatalf("HandleCallback went on to the provider %d times after the state could not be consumed, want 0", n)
	}
}

// failingGetKV fails every read with err.
type failingGetKV struct {
	*memStore
	err error
}

func (k *failingGetKV) Get(context.Context, string) ([]byte, error) { return nil, k.err }

// TestOneTimeUse_LoginState_FailedReadIsAServerError pins that a state read
// failing with a code that is neither request-class nor 5xx (precondition
// failed answers 412) refuses the callback as a 5xx storage error, the read's
// error kept as the cause (#3671).
func TestOneTimeUse_LoginState_FailedReadIsAServerError(t *testing.T) {
	readErr := dberrors.New(dberrors.ErrPreconditionFailed, "kv.get", "shard 7 fenced")
	kv := &failingGetKV{memStore: newMemStore(), err: readErr}
	states := NewBackendStateStorage(kv, nil)
	manager, providers := newOneTimeUseFederationManager(t, states)
	token := saveOneTimeUseState(t, states)

	_, err := manager.HandleCallback(context.Background(), token, "auth-code")
	if !errors.Is(err, readErr) {
		t.Fatalf("HandleCallback with a failed state read: got %v, want the read error as the cause", err)
	}
	var qbErr *dberrors.QBError
	if !errors.As(err, &qbErr) || qbErr.Code != dberrors.ErrStorage || qbErr.Code.HTTPStatus() < 500 {
		t.Fatalf("HandleCallback with a failed state read: got %v, want a 5xx storage error", err)
	}
	if n := providers.lookups.Load(); n != 0 {
		t.Fatalf("HandleCallback went on to the provider %d times after the state read failed, want 0", n)
	}
}

func TestTakeStateFailure_KeepsOnlyServerFailureCodes(t *testing.T) {
	cases := []struct {
		cause error
		want  dberrors.ErrorCode
	}{
		{dberrors.New(dberrors.ErrPreconditionFailed, "kv", "fenced"), dberrors.ErrStorage},
		{dberrors.New(dberrors.ErrConflict, "kv", "raced"), dberrors.ErrStorage},
		{dberrors.New(dberrors.ErrNotFound, "kv", "gone"), dberrors.ErrStorage},
		{dberrors.New(dberrors.ErrInternal, "kv", "broken"), dberrors.ErrInternal},
		{errors.New("untyped"), dberrors.ErrStorage},
	}
	for _, tc := range cases {
		var qbErr *dberrors.QBError
		err := takeStateFailure(tc.cause)
		if !errors.As(err, &qbErr) || qbErr.Code != tc.want {
			t.Errorf("takeStateFailure(%v) = %v, want code %s", tc.cause, err, tc.want)
		}
		if !errors.Is(err, tc.cause) {
			t.Errorf("takeStateFailure(%v) lost its cause", tc.cause)
		}
	}
}

func TestOneTimeUse_LoginState_StoreWithoutGuardedDeleteRefuses(t *testing.T) {
	states := NewBackendStateStorage(plainKV{newMemStore()}, nil)
	token := saveOneTimeUseState(t, states)
	var unsupported *guardedDeleteUnsupportedError
	if _, err := states.TakeState(context.Background(), token); !errors.As(err, &unsupported) {
		t.Fatalf("TakeState on a store without a guarded delete: got %v, want *guardedDeleteUnsupportedError", err)
	}
}
