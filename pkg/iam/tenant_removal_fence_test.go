// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package iam

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// pausePoint stops the first caller that reaches it until it is resumed.
type pausePoint struct {
	once            sync.Once
	reached, resume chan struct{}
}

func newPausePoint() *pausePoint {
	return &pausePoint{reached: make(chan struct{}), resume: make(chan struct{})}
}

func (p *pausePoint) wait() {
	p.once.Do(func() {
		close(p.reached)
		<-p.resume
	})
}

// pausedMemoryStorage pauses directly before its first cascade.
type pausedMemoryStorage struct {
	*MemoryStorage
	pause *pausePoint
}

func (s *pausedMemoryStorage) cascadeTenant(ctx context.Context, id string, part cascadePart, check func(*Tenant) error) error {
	s.pause.wait()
	return s.MemoryStorage.cascadeTenant(ctx, id, part, check)
}

// pausedKV pauses directly before its first delete of a key that holds match.
type pausedKV struct {
	*qrdbsdk.MemoryKVStore
	match string
	pause *pausePoint
}

func (k *pausedKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if strings.Contains(key, k.match) {
		k.pause.wait()
	}
	return k.MemoryKVStore.CompareAndDelete(ctx, key, expected)
}

// pausedUsers holds every user delete until all workers of a page have
// reached theirs and the pause is over.
type pausedUsers struct {
	*MemoryStorage
	arrived sync.WaitGroup
	pause   *pausePoint
	over    chan struct{}
}

func (s *pausedUsers) DeleteUser(ctx context.Context, tenantID string, userID uint64) error {
	select {
	case <-s.over:
	default:
		s.arrived.Done()
		s.arrived.Wait()
		s.pause.wait()
	}
	return s.MemoryStorage.DeleteUser(ctx, tenantID, userID)
}

// emailCredentials are WebAuthn credentials by the user's email address, as
// production keeps them.
type emailCredentials struct {
	mu   sync.Mutex
	held map[string]bool
}

func (c *emailCredentials) set(email string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held[email] = true
}

func (c *emailCredentials) has(email string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.held[email]
}

func (c *emailCredentials) DeleteCredentials(_ context.Context, _, email string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.held[email] {
		return 0, nil
	}
	delete(c.held, email)
	return 1, nil
}

// overtakenRemoval runs a's DELETE of keepid up to pause. b is refused while
// a's lease runs, removes the tenant after it, and creates another one under
// the same ID, which contents then fills. It returns a's answer.
func overtakenRemoval(t *testing.T, a, b *DefaultTenantManager, clock *leaseClock, pause *pausePoint, contents func()) error {
	t.Helper()
	ctx := context.Background()
	done := make(chan error, 1)
	go func() { done <- a.DeleteTenant(ctx, "keepid") }()
	select {
	case <-pause.reached:
	case err := <-done:
		t.Fatalf("DeleteTenant returned %v before its pause", err)
	}
	resume := sync.OnceFunc(func() { close(pause.resume) })
	defer resume()

	requireTakenOver(t, b.DeleteTenant(ctx, "keepid"))
	clock.move(tenantCreationLease + time.Second)
	if err := b.DeleteTenant(ctx, "keepid"); err != nil {
		t.Fatalf("DeleteTenant after the lease error = %v", err)
	}
	if _, err := b.CreateTenant(ctx, CreateTenantOptions{ID: "keepid", Name: "second"}); err != nil {
		t.Fatalf("later CreateTenant error = %v", err)
	}
	contents()
	resume()
	return <-done
}

// requireSecond wants the record of the later tenant, finished.
func requireSecond(t *testing.T, m *DefaultTenantManager) {
	t.Helper()
	if got, err := m.GetTenant(context.Background(), "keepid"); err != nil || got.Name != "second" {
		t.Fatalf("GetTenant = %+v (%v), want the later tenant", got, err)
	}
}

// A DELETE that stands directly before a storage delete while another one
// finishes the removal changes nothing of the tenant that then takes the ID.
// Only without an engine can the ID be taken again.
func TestTenantRemovalFence_Storage(t *testing.T) {
	type stores struct {
		paused, plain removalTestStorage
	}
	memory := func(p *pausePoint) stores {
		s := NewMemoryStorage()
		return stores{&pausedMemoryStorage{MemoryStorage: s, pause: p}, s}
	}
	backend := func(match string) func(p *pausePoint) stores {
		return func(p *pausePoint) stores {
			kv := qrdbsdk.NewMemoryKVStore()
			return stores{NewBackendStorage(&pausedKV{MemoryKVStore: kv, match: match, pause: p}), NewBackendStorage(kv)}
		}
	}
	for name, mk := range map[string]func(*pausePoint) stores{
		"memory":       memory,
		"backend":      backend(""),
		"backend_role": backend(KeyPrefixRole),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := tenantctx.WithTenant(context.Background(), "keepid")
			clock := &leaseClock{t: time.Now()}
			pause := newPausePoint()
			s := mk(pause)
			users := NewMemoryStorage()
			a, b := NewDefaultTenantManager(s.paused), NewDefaultTenantManager(s.plain)
			for _, m := range []*DefaultTenantManager{a, b} {
				m.SetUserStorage(users)
				setLeaseClock(m, clock.now)
			}
			if _, err := b.CreateTenant(context.Background(), CreateTenantOptions{ID: "keepid", Name: "first"}); err != nil {
				t.Fatal(err)
			}
			seedContents(t, s.plain)
			seedTenantUsers(t, users, "keepid", 1)

			user := &User{TenantID: "keepid", Name: "later", Email: "1@keepid.local"}
			requireTakenOver(t, overtakenRemoval(t, a, b, clock, pause, func() {
				for what, err := range map[string]error{
					"user": users.CreateUser(ctx, user),
					"role": s.plain.CreateRole(ctx, &Role{ID: "role-1", TenantID: "keepid", Name: "later"}),
					"app":  s.plain.CreateApp(ctx, &Application{ClientID: "client-1", TenantID: "keepid", Name: "later"}),
				} {
					if err != nil {
						t.Fatalf("create the later tenant's %s: %v", what, err)
					}
				}
			}))

			requireSecond(t, b)
			if _, err := users.GetUser(ctx, "keepid", user.ID); err != nil {
				t.Errorf("the later tenant's user: %v", err)
			}
			if role, err := s.plain.GetRole(ctx, "keepid", "role-1"); err != nil || role.Name != "later" {
				t.Errorf("the later tenant's role = %+v (%v)", role, err)
			}
			if app, err := s.plain.GetApp(ctx, "client-1"); err != nil || app.Name != "later" {
				t.Errorf("the later tenant's app = %+v (%v)", app, err)
			}
		})
	}
}

// The same for the user page: the users that the overtaken DELETE listed have
// the addresses of the later tenant's, and credentials are kept by address.
func TestTenantRemovalFence_UserPage(t *testing.T) {
	for name, mk := range map[string]func() removalTestStorage{
		"memory":  func() removalTestStorage { return NewMemoryStorage() },
		"backend": func() removalTestStorage { return NewBackendStorage(qrdbsdk.NewMemoryKVStore()) },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			clock := &leaseClock{t: time.Now()}
			store, users := mk(), NewMemoryStorage()
			paused := &pausedUsers{MemoryStorage: users, pause: newPausePoint(), over: make(chan struct{})}
			paused.arrived.Add(tenantUserDeprovisionWorkers)
			credentials := &emailCredentials{held: map[string]bool{}}
			a, b := NewDefaultTenantManager(store), NewDefaultTenantManager(store)
			a.SetUserStorage(paused)
			b.SetUserStorage(users)
			for _, m := range []*DefaultTenantManager{a, b} {
				m.webauthnCredentials = credentials
				setLeaseClock(m, clock.now)
			}
			if _, err := b.CreateTenant(ctx, CreateTenantOptions{ID: "keepid", Name: "first"}); err != nil {
				t.Fatal(err)
			}
			// More users than workers: some are not begun at the pause.
			const count = 2 * tenantUserDeprovisionWorkers
			seedTenantUsers(t, users, "keepid", count)
			email := func(i int) string { return fmt.Sprintf("%d@keepid.local", i) }
			for i := 1; i <= count; i++ {
				credentials.set(email(i))
			}

			requireTakenOver(t, overtakenRemoval(t, a, b, clock, paused.pause, func() {
				for i := 1; i <= count; i++ {
					if err := users.CreateUser(ctx, &User{TenantID: "keepid", Name: "later", Email: email(i)}); err != nil {
						t.Fatal(err)
					}
					credentials.set(email(i))
				}
				close(paused.over)
			}))

			requireSecond(t, b)
			left, err := users.ListUsers(ctx, "keepid", ListOptions{})
			if err != nil || len(left) != count {
				t.Errorf("the later tenant's users = %d (%v), want %d", len(left), err, count)
			}
			for i := 1; i <= count; i++ {
				if !credentials.has(email(i)) {
					t.Errorf("the credentials of the later tenant's user %s are gone", email(i))
				}
			}
		})
	}
}
