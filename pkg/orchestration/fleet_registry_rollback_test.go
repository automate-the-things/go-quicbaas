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

package orchestration

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// ctxKV refuses every read, write and delete once its context is done, as a
// store reached over the network does. When failKey is set, the write of
// that key cancels the request first and then fails.
type ctxKV struct {
	interfaces.KVStore

	failKey string
	cancel  context.CancelFunc
}

func (k *ctxKV) Get(ctx context.Context, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return k.KVStore.Get(ctx, key)
}

func (k *ctxKV) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return k.KVStore.Delete(ctx, key)
}

func (k *ctxKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if k.failKey != "" && key == k.failKey {
		k.cancel()
		return false, context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return forwardPutIfAbsent(ctx, k.KVStore, key, value)
}

// heldName reports the node holding name in store, empty when none does.
func heldName(t *testing.T, store interfaces.KVStore, name string) string {
	t.Helper()
	key, err := fleetNodeNameKey(reserveTestTenant, name)
	if err != nil {
		t.Fatalf("fleetNodeNameKey: %v", err)
	}
	held, _ := store.Get(context.Background(), key)
	return string(held)
}

// The release an enrolment runs after a failure frees what the reservation
// made even when the request context is already canceled.
func TestReserveFleetNodeNames_ReleaseUnderCanceledContext(t *testing.T) {
	store := NewMemoryTaskKV()
	registry := NewFleetRegistry(&ctxKV{KVStore: store})
	reserver := registry.(FleetNodeNameReserver)

	release, err := reserver.ReserveFleetNodeNames(context.Background(), reserveTestNode("node-one", "shared.fleet.test"))
	if err != nil {
		t.Fatalf("ReserveFleetNodeNames: %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := release(canceled); err != nil {
		t.Fatalf("release under a canceled context: %v", err)
	}
	for _, name := range []string{"node-one.principal.test", "shared.fleet.test"} {
		if holder := heldName(t, store, name); holder != "" {
			t.Fatalf("%s still held by %q after the release", name, holder)
		}
	}
}

// A registration whose request is canceled after it reserved its names, and
// which therefore stores no record, gives the names back.
func TestRegisterFleetNode_CanceledRequestReleasesReservation(t *testing.T) {
	store := NewMemoryTaskKV()
	node := reserveTestNode("node-one", "shared.fleet.test")
	recordKey, err := fleetNodeKey(node.TenantID, node.ID)
	if err != nil {
		t.Fatalf("fleetNodeKey: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	registry := NewFleetRegistry(&ctxKV{KVStore: store, failKey: recordKey, cancel: cancel})

	if err := registry.RegisterFleetNode(ctx, node); err == nil {
		t.Fatal("RegisterFleetNode succeeded though its record write failed")
	}
	if ctx.Err() == nil {
		t.Fatal("the request context was not canceled")
	}
	for _, name := range []string{"node-one.principal.test", "shared.fleet.test"} {
		if holder := heldName(t, store, name); holder != "" {
			t.Fatalf("%s still held by %q after the canceled registration", name, holder)
		}
	}
}

// A fleet node record the reservation scan cannot read refuses the
// registration, and the refused registration stores nothing: no record and
// no reservation.
func TestRegisterFleetNode_UnreadableRecordRefuses(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryTaskKV()
	badKey, err := fleetNodeKey(reserveTestTenant, "node-bad")
	if err != nil {
		t.Fatalf("fleetNodeKey: %v", err)
	}
	if err := store.Put(ctx, badKey, []byte("{not json")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	registry := NewFleetRegistry(store)

	err = registry.RegisterFleetNode(ctx, reserveTestNode("node-one", "shared.fleet.test"))
	if !errors.Is(err, fleetregistry.ErrFleetRegistryMarshal) {
		t.Fatalf("err = %v, want ErrFleetRegistryMarshal", err)
	}
	recordKey, err := fleetNodeKey(reserveTestTenant, "node-one")
	if err != nil {
		t.Fatalf("fleetNodeKey: %v", err)
	}
	if record, _ := store.Get(ctx, recordKey); len(record) != 0 {
		t.Fatalf("refused registration stored its record: %s", record)
	}
	for _, name := range []string{"node-one.principal.test", "shared.fleet.test"} {
		if holder := heldName(t, store, name); holder != "" {
			t.Fatalf("%s held by %q after the refused registration", name, holder)
		}
	}
	if _, err := registry.(FleetNodeNameReserver).ReserveFleetNodeNames(ctx, reserveTestNode("node-one", "shared.fleet.test")); !errors.Is(err, fleetregistry.ErrFleetRegistryMarshal) {
		t.Fatalf("ReserveFleetNodeNames err = %v, want ErrFleetRegistryMarshal", err)
	}
}
