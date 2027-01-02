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

package kvstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	qkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// plainTransport is a client transport over an in-memory store that has no
// conditional writes. The labels declare no index, so its index client is nil.
type plainTransport struct {
	transport.IndexClient
	mem *qkvstore.MemoryKVStore
}

func newPlainTransport() plainTransport {
	return plainTransport{mem: qkvstore.NewMemoryKVStore()}
}

func (p plainTransport) Connect(context.Context) error                   { return nil }
func (p plainTransport) Close() error                                    { return nil }
func (p plainTransport) Healthy(context.Context) bool                    { return true }
func (p plainTransport) Request(context.Context, string, any, any) error { return nil }

func (p plainTransport) Put(ctx context.Context, key string, value []byte, _ ...transport.WriteOption) error {
	return p.mem.Put(ctx, key, value)
}

func (p plainTransport) Get(ctx context.Context, key string, _ ...transport.ReadOption) ([]byte, error) {
	value, err := p.mem.Get(ctx, key)
	if err == nil && value == nil {
		return nil, &transport.KeyNotFoundError{Key: key}
	}
	return value, err
}

func (p plainTransport) Delete(ctx context.Context, key string, _ ...transport.WriteOption) error {
	return p.mem.Delete(ctx, key)
}

func (p plainTransport) List(ctx context.Context, prefix string, _ ...transport.ReadOption) ([]string, error) {
	return p.mem.List(ctx, prefix)
}

func (p plainTransport) Scan(ctx context.Context, prefix string, _ ...transport.ReadOption) (map[string][]byte, error) {
	out := make(map[string][]byte)
	err := p.mem.Scan(ctx, prefix, func(key string, value []byte) error {
		out[key] = value
		return nil
	})
	return out, err
}

func (p plainTransport) Exists(ctx context.Context, key string, _ ...transport.ReadOption) (bool, error) {
	return p.mem.Exists(ctx, key)
}

// guardedTransport adds the conditional writes.
type guardedTransport struct{ plainTransport }

func (g guardedTransport) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return g.mem.PutIfAbsent(ctx, key, value)
}

func (g guardedTransport) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return g.mem.CompareAndDelete(ctx, key, expected)
}

func (g guardedTransport) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return g.mem.CompareAndSwap(ctx, key, expected, next)
}

// clientLabels opens the label records over tr as a new process would.
func clientLabels(t *testing.T, tr transport.Transport) *NamedDAO[*label] {
	t.Helper()
	client, err := qrdbsdk.NewClient(tr)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	d, err := NewNamedDAO(NewClientStore(client), "labels", func() *label { return &label{} })
	if err != nil {
		t.Fatalf("NewNamedDAO: %v", err)
	}
	return d
}

// TestClientStore_CreateHasOneWinner: creators that share only the store, as
// separate processes do, never both create one name.
func TestClientStore_CreateHasOneWinner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tr := guardedTransport{newPlainTransport()}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range 16 {
		d := clientLabels(t, tr)
		wg.Go(func() {
			created, err := d.Create(ctx, &label{Name: "a", Text: fmt.Sprint(i)})
			if err != nil {
				t.Errorf("Create: %v", err)
			}
			if created {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d creators won, want 1", wins.Load())
	}
}

// TestClientStore_ListIsWholeInAnyScanOrder: the client scans in a random
// order, and a listing of several pages' worth still holds each record once.
func TestClientStore_ListIsWholeInAnyScanOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := clientLabels(t, guardedTransport{newPlainTransport()})
	const count = namedPageSize*3 + 1
	for i := range count {
		if err := d.Put(ctx, &label{Name: fmt.Sprintf("n%d", i)}); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}
	all, err := d.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	names := make(map[string]bool, len(all))
	for _, l := range all {
		names[l.Name] = true
	}
	if len(all) != count || len(names) != count {
		t.Fatalf("List = %d records of %d names, want %d", len(all), len(names), count)
	}
}

// TestClientStore_RefusesGuardedWritesTheTransportLacks: without conditional
// writes nothing is written and the refusal says why.
func TestClientStore_RefusesGuardedWritesTheTransportLacks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := clientLabels(t, newPlainTransport())
	if created, err := d.Create(ctx, &label{Name: "a"}); created || !errors.Is(err, qkvstore.ErrAtomicWriteUnsupported) {
		t.Fatalf("Create = %v, %v; want ErrAtomicWriteUnsupported", created, err)
	}
	if _, found, err := d.Get(ctx, "a"); found || err != nil {
		t.Fatalf("Get = %v, %v; want absent", found, err)
	}
}

// TestClientStore_ForwardsTheOtherConditionalWrites: a stale expectation
// changes nothing and the current one does.
func TestClientStore_ForwardsTheOtherConditionalWrites(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client, err := qrdbsdk.NewClient(guardedTransport{newPlainTransport()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	store, ok := NewClientStore(client).(qkvstore.AtomicKVStore)
	if !ok {
		t.Fatal("the store dropped the transport's conditional writes")
	}
	if err := store.Put(ctx, "k", []byte("one")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	for _, step := range []struct {
		expected string
		want     bool
	}{{"stale", false}, {"one", true}} {
		if got, err := store.CompareAndSwap(ctx, "k", []byte(step.expected), []byte("two")); err != nil || got != step.want {
			t.Fatalf("CompareAndSwap(%s) = %v, %v; want %v", step.expected, got, err, step.want)
		}
	}
	for _, step := range []struct {
		expected string
		want     bool
	}{{"one", false}, {"two", true}} {
		if got, err := store.CompareAndDelete(ctx, "k", []byte(step.expected)); err != nil || got != step.want {
			t.Fatalf("CompareAndDelete(%s) = %v, %v; want %v", step.expected, got, err, step.want)
		}
	}
}
