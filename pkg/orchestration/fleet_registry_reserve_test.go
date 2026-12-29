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

// fleet_registry_reserve_test.go covers the certificate name reservation:
// one create-if-absent per name in the shared store, owned by the node ID.

package orchestration

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

const reserveTestTenant = "tenant-a"

// reserveTestNode returns a registration whose certificate is issued to id
// and also names name.
func reserveTestNode(id, name string) *fleetregistry.FleetNode {
	return &fleetregistry.FleetNode{
		ID:       id,
		TenantID: reserveTestTenant,
		Name:     id,
		Host:     id + ".fleet.test:9091",
		NodeType: "claude-code",
		Metadata: map[string]string{
			fleetregistry.FleetNodePrincipalMetadataKey: id + ".principal.test",
			fleetregistry.FleetNodeCertNamesMetadataKey: name,
		},
	}
}

// TestRegisterFleetNode_ConcurrentSharedNameOneWins registers two nodes with
// different IDs and one shared certificate name at once, each through its own
// registry over one store, as two control-plane replicas would. Both reach
// the reservation together; exactly one holds the name.
func TestRegisterFleetNode_ConcurrentSharedNameOneWins(t *testing.T) {
	const shared = "Shared.Fleet.Test"

	ctx := context.Background()
	store := NewMemoryTaskKV()
	nameKey, err := fleetNodeNameKey(reserveTestTenant, shared)
	if err != nil {
		t.Fatalf("fleetNodeNameKey: %v", err)
	}
	barrier := newRegisterBarrierKV(store, nameKey, 2)

	ids := []string{"node-one", "node-two"}
	verdicts := make([]error, len(ids))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			registry := NewFleetRegistry(barrier)
			<-start
			verdicts[i] = registry.RegisterFleetNode(ctx, reserveTestNode(id, shared))
		}(i, id)
	}
	close(start)
	wg.Wait()

	winner, loser := -1, -1
	for i, err := range verdicts {
		switch {
		case err == nil:
			if winner != -1 {
				t.Fatalf("both registrations succeeded: %v", verdicts)
			}
			winner = i
		case errors.Is(err, fleetregistry.ErrFleetNodeNameTaken):
			loser = i
		default:
			t.Fatalf("registration %s: unexpected error %v", ids[i], err)
		}
	}
	if winner == -1 || loser == -1 {
		t.Fatalf("want one success and one ErrFleetNodeNameTaken, got %v", verdicts)
	}

	registry := NewFleetRegistry(store)
	if _, err := registry.GetFleetNode(ctx, reserveTestTenant, ids[loser]); err == nil {
		t.Fatalf("the refused node %s has a record", ids[loser])
	}
	holder, err := store.Get(ctx, nameKey)
	if err != nil || string(holder) != ids[winner] {
		t.Fatalf("reservation holder = %q, %v; want %q", holder, err, ids[winner])
	}

	// The winner re-registering keeps its name: the create reports the
	// existing record, never a taken name.
	err = registry.RegisterFleetNode(ctx, reserveTestNode(ids[winner], shared))
	var exists *fleetregistry.FleetNodeAlreadyExistsError
	if !errors.As(err, &exists) {
		t.Fatalf("re-registration of %s: err = %v, want *FleetNodeAlreadyExistsError", ids[winner], err)
	}
	if _, err := registry.(FleetNodeNameReserver).ReserveFleetNodeNames(ctx, reserveTestNode(ids[winner], shared)); err != nil {
		t.Fatalf("re-reservation of %s: %v", ids[winner], err)
	}

	// The loser is still refused while the winner holds the name.
	if err := registry.RegisterFleetNode(ctx, reserveTestNode(ids[loser], shared)); !errors.Is(err, fleetregistry.ErrFleetNodeNameTaken) {
		t.Fatalf("second attempt of %s: err = %v, want ErrFleetNodeNameTaken", ids[loser], err)
	}

	// Removing the winner releases the name, and the other node can take it.
	if err := registry.RemoveFleetNode(ctx, reserveTestTenant, ids[winner]); err != nil {
		t.Fatalf("RemoveFleetNode: %v", err)
	}
	if err := registry.RegisterFleetNode(ctx, reserveTestNode(ids[loser], shared)); err != nil {
		t.Fatalf("registration of %s after removal: %v", ids[loser], err)
	}
}

// TestReserveFleetNodeNames_RefusedReservationWritesNothing pins that a
// refused reservation leaves none of the refused node's names reserved.
func TestReserveFleetNodeNames_RefusedReservationWritesNothing(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryTaskKV()
	registry := NewFleetRegistry(store)

	if err := registry.RegisterFleetNode(ctx, reserveTestNode("node-one", "shared.fleet.test")); err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}
	// node-two's principal is reserved first and is free; its second name is taken.
	_, err := registry.(FleetNodeNameReserver).ReserveFleetNodeNames(ctx, reserveTestNode("node-two", "shared.fleet.test"))
	if !errors.Is(err, fleetregistry.ErrFleetNodeNameTaken) {
		t.Fatalf("err = %v, want ErrFleetNodeNameTaken", err)
	}
	principalKey, err := fleetNodeNameKey(reserveTestTenant, "node-two.principal.test")
	if err != nil {
		t.Fatalf("fleetNodeNameKey: %v", err)
	}
	if held, _ := store.Get(ctx, principalKey); len(held) != 0 {
		t.Fatalf("refused reservation left %q holding its principal", held)
	}
}

// TestReserveFleetNodeNames_ReleaseFreesTheNames pins that an enrolment
// failing after its reservation, which runs the release the reservation
// returned, leaves the names free for the next enrolment, and that the
// release frees only the names that reservation made.
func TestReserveFleetNodeNames_ReleaseFreesTheNames(t *testing.T) {
	ctx := context.Background()
	registry := NewFleetRegistry(NewMemoryTaskKV())
	reserver := registry.(FleetNodeNameReserver)

	release, err := reserver.ReserveFleetNodeNames(ctx, reserveTestNode("node-one", "shared.fleet.test"))
	if err != nil {
		t.Fatalf("reservation of node-one: %v", err)
	}
	if _, err := reserver.ReserveFleetNodeNames(ctx, reserveTestNode("node-two", "shared.fleet.test")); !errors.Is(err, fleetregistry.ErrFleetNodeNameTaken) {
		t.Fatalf("node-two while node-one holds the name: err = %v, want ErrFleetNodeNameTaken", err)
	}

	// node-one's enrolment fails after the reservation.
	if err := release(ctx); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := registry.RegisterFleetNode(ctx, reserveTestNode("node-two", "shared.fleet.test")); err != nil {
		t.Fatalf("registration of node-two after node-one released the name: %v", err)
	}

	// A reservation of names the node already holds releases none of them.
	again, err := reserver.ReserveFleetNodeNames(ctx, reserveTestNode("node-two", "shared.fleet.test"))
	if err != nil {
		t.Fatalf("re-reservation of node-two: %v", err)
	}
	if err := again(ctx); err != nil {
		t.Fatalf("release of the re-reservation: %v", err)
	}
	if _, err := reserver.ReserveFleetNodeNames(ctx, reserveTestNode("node-three", "shared.fleet.test")); !errors.Is(err, fleetregistry.ErrFleetNodeNameTaken) {
		t.Fatalf("node-three after node-two re-reserved: err = %v, want ErrFleetNodeNameTaken", err)
	}
}

// TestDeleteTenantFleetNodes_ReleasesNames pins that deleting a tenant's
// fleet releases the names its nodes held.
func TestDeleteTenantFleetNodes_ReleasesNames(t *testing.T) {
	ctx := context.Background()
	registry := NewFleetRegistry(NewMemoryTaskKV())

	if err := registry.RegisterFleetNode(ctx, reserveTestNode("node-one", "shared.fleet.test")); err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}
	if err := registry.DeleteTenantFleetNodes(ctx, reserveTestTenant); err != nil {
		t.Fatalf("DeleteTenantFleetNodes: %v", err)
	}
	if err := registry.RegisterFleetNode(ctx, reserveTestNode("node-two", "shared.fleet.test")); err != nil {
		t.Fatalf("registration after the tenant's fleet was deleted: %v", err)
	}
}
