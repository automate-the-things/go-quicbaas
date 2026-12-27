// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// relocationKeyspace holds the tenant-scoped relocation orders, one per
// session. It is a sibling of the other placement keyspaces, not a child.
const relocationKeyspace = "orch/placement-relocation/"

const (
	// DefaultRelocationClaimWait is how long an order waits for the job that
	// holds the session to take it before it is withdrawn.
	DefaultRelocationClaimWait = 30 * time.Second
	// DefaultRelocationSettleWait is how long a taken order may run: a
	// close, a spawn and a checkout.
	DefaultRelocationSettleWait = 10 * time.Minute
	// defaultRelocationPoll is how often a waiting relocator reads the order.
	defaultRelocationPoll = time.Second
	// relocationWithdrawTimeout bounds the withdrawal of an order whose
	// caller's context has already ended.
	relocationWithdrawTimeout = 10 * time.Second
)

// Errors a relocation returns, matched with errors.Is.
var (
	// ErrRelocationNotTaken: no job took the order in time. The session was
	// mid-turn, or the job holding it does not move sessions.
	ErrRelocationNotTaken = errors.New("placement relocation: order not taken")
	// ErrRelocationFailed: the job took the order and could not move.
	ErrRelocationFailed = errors.New("placement relocation: move failed")
	// ErrRelocationUnsettled: the job took the order and never reported.
	ErrRelocationUnsettled = errors.New("placement relocation: taken order never settled")
	// ErrRelocationPending: another live order for the session exists.
	ErrRelocationPending = errors.New("placement relocation: session already has an order")
	// ErrRelocationIncoherent: a stored order does not describe its key.
	ErrRelocationIncoherent = errors.New("placement relocation: stored order does not match its key")
)

// RelocationState is how far an order has come.
type RelocationState string

const (
	// RelocationOrdered: placed, and free to be taken or withdrawn.
	RelocationOrdered RelocationState = "ordered"
	// RelocationTaken: the job holding the session is moving it.
	RelocationTaken RelocationState = "taken"
	// RelocationMoved: the session was closed and re-spawned on ToHost.
	RelocationMoved RelocationState = "moved"
	// RelocationFailed: the job could not move it.
	RelocationFailed RelocationState = "failed"
)

// RelocationOrder asks the job that holds session Move.WorkID to close it and
// re-spawn it on Move.ToHost. The scheduler leader places it and the job's
// own node takes it, so it is a durable record and not a call.
type RelocationOrder struct {
	Move  PlacementMove   `json:"move"`
	State RelocationState `json:"state"`
	// ExpiresAt bounds the present state: an ordered record is not taken
	// after it, and any record past it may be replaced.
	ExpiresAt time.Time `json:"expires_at"`

	// raw is the stored value, which every guarded write names.
	raw []byte
}

// RelocationStore keeps relocation orders. Every write is guarded, so an
// order is either taken or withdrawn and never both.
type RelocationStore struct {
	kv      interfaces.KVStore
	creator guardedCreator
	swapper guardedSwapper
	deleter guardedDeleter
	now     func() time.Time
}

// NewRelocationStore returns a store over kv, which must offer PutIfAbsent,
// CompareAndSwap and CompareAndDelete; one that does not is refused with
// *PlacementStoreUnguardedError.
func NewRelocationStore(kv interfaces.KVStore) (*RelocationStore, error) {
	if kv == nil {
		return nil, &PlacementStoreUnguardedError{Missing: "a store"}
	}
	creator, ok := kv.(guardedCreator)
	if !ok {
		return nil, &PlacementStoreUnguardedError{Missing: "PutIfAbsent"}
	}
	swapper, ok := kv.(guardedSwapper)
	if !ok {
		return nil, &PlacementStoreUnguardedError{Missing: "CompareAndSwap"}
	}
	deleter, ok := kv.(guardedDeleter)
	if !ok {
		return nil, &PlacementStoreUnguardedError{Missing: "CompareAndDelete"}
	}
	return &RelocationStore{
		kv: kv, creator: creator, swapper: swapper, deleter: deleter,
		now: func() time.Time { return time.Now().UTC() },
	}, nil
}

func relocationKey(move PlacementMove) (string, error) {
	return entityKey(relocationKeyspace, move.TenantID, "work_id", move.WorkID)
}

// Place stores an order for move that may be taken until wait has passed. An
// expired order left by a leader or a job that died is replaced; a live one
// is ErrRelocationPending.
func (s *RelocationStore) Place(ctx context.Context, move PlacementMove, wait time.Duration) (*RelocationOrder, error) {
	if move.FromHost == "" || move.ToHost == "" {
		return nil, fmt.Errorf("placement relocation %s: a move names both hosts", move)
	}
	key, err := relocationKey(move)
	if err != nil {
		return nil, err
	}
	ctx = fleetTenantContext(ctx, move.TenantID)
	order := &RelocationOrder{Move: move, State: RelocationOrdered, ExpiresAt: s.now().Add(wait)}
	if order.raw, err = json.Marshal(order); err != nil {
		return nil, fmt.Errorf("placement relocation %s: encode: %w", move, err)
	}
	stored, err := s.creator.PutIfAbsent(ctx, key, order.raw)
	if err != nil {
		return nil, fmt.Errorf("placement relocation %s: create: %w", move, err)
	}
	if stored {
		return order, nil
	}
	existing, err := s.get(ctx, move.TenantID, move.WorkID)
	if err != nil {
		return nil, err
	}
	if existing == nil || s.now().Before(existing.ExpiresAt) {
		return nil, fmt.Errorf("%w: %s", ErrRelocationPending, move)
	}
	swapped, err := s.swapper.CompareAndSwap(ctx, key, existing.raw, order.raw)
	if err != nil {
		return nil, fmt.Errorf("placement relocation %s: replace expired order: %w", move, err)
	}
	if !swapped {
		return nil, fmt.Errorf("%w: %s", ErrRelocationPending, move)
	}
	return order, nil
}

// Take claims the order placed on a session, or returns nil when there is
// none to carry out. Only the job that holds the session calls it, and only
// between turns. The claim holds for DefaultRelocationSettleWait.
func (s *RelocationStore) Take(ctx context.Context, tenantID, sessionID string) (*RelocationOrder, error) {
	ctx = fleetTenantContext(ctx, tenantID)
	order, err := s.get(ctx, tenantID, sessionID)
	if err != nil || order == nil {
		return nil, err
	}
	if order.State != RelocationOrdered || !s.now().Before(order.ExpiresAt) {
		return nil, nil
	}
	taken, err := s.advance(ctx, order, RelocationTaken, DefaultRelocationSettleWait)
	if errors.Is(err, errRelocationLost) {
		return nil, nil // withdrawn between the read and the claim
	}
	return taken, err
}

// Settle reports what became of a taken order: moved when moveErr is nil,
// failed otherwise. The cause stays with the job, which logs it.
func (s *RelocationStore) Settle(ctx context.Context, order *RelocationOrder, moveErr error) error {
	if order == nil || order.State != RelocationTaken {
		return errors.New("placement relocation: only a taken order can be settled")
	}
	state := RelocationMoved
	if moveErr != nil {
		state = RelocationFailed
	}
	_, err := s.advance(fleetTenantContext(ctx, order.Move.TenantID), order, state, DefaultRelocationClaimWait)
	return err
}

// errRelocationLost: a guarded write found another value than it named.
var errRelocationLost = errors.New("placement relocation: order changed underneath")

// advance swaps order for a copy in state, valid for hold.
func (s *RelocationStore) advance(ctx context.Context, order *RelocationOrder, state RelocationState, hold time.Duration) (*RelocationOrder, error) {
	key, err := relocationKey(order.Move)
	if err != nil {
		return nil, err
	}
	next := &RelocationOrder{Move: order.Move, State: state, ExpiresAt: s.now().Add(hold)}
	if next.raw, err = json.Marshal(next); err != nil {
		return nil, fmt.Errorf("placement relocation %s: encode: %w", order.Move, err)
	}
	swapped, err := s.swapper.CompareAndSwap(ctx, key, order.raw, next.raw)
	if err != nil {
		return nil, fmt.Errorf("placement relocation %s: mark %s: %w", order.Move, state, err)
	}
	if !swapped {
		return nil, fmt.Errorf("%w: %s", errRelocationLost, order.Move)
	}
	return next, nil
}

// remove deletes order if it is still the stored value, and reports whether
// it did.
func (s *RelocationStore) remove(ctx context.Context, order *RelocationOrder) (bool, error) {
	key, err := relocationKey(order.Move)
	if err != nil {
		return false, err
	}
	deleted, err := s.deleter.CompareAndDelete(fleetTenantContext(ctx, order.Move.TenantID), key, order.raw)
	if err != nil {
		return false, fmt.Errorf("placement relocation %s: remove: %w", order.Move, err)
	}
	return deleted, nil
}

// get reads a session's order, nil when it has none.
func (s *RelocationStore) get(ctx context.Context, tenantID, sessionID string) (*RelocationOrder, error) {
	key, err := entityKey(relocationKeyspace, tenantID, "work_id", sessionID)
	if err != nil {
		return nil, err
	}
	raw, err := s.kv.Get(fleetTenantContext(ctx, tenantID), key)
	if err != nil {
		if qerrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("placement relocation of %q: read: %w", sessionID, err)
	}
	if raw == nil {
		return nil, nil
	}
	var order RelocationOrder
	if err := json.Unmarshal(raw, &order); err != nil {
		return nil, fmt.Errorf("placement relocation of %q: decode: %w", sessionID, err)
	}
	if order.Move.TenantID != tenantID || order.Move.WorkID != sessionID {
		return nil, fmt.Errorf("%w: %q", ErrRelocationIncoherent, sessionID)
	}
	order.raw = bytes.Clone(raw)
	return &order, nil
}

// OrderRelocator is the Relocator: it places an order on the session and
// waits for the job holding it to close and re-spawn it. A session whose job
// is mid-turn, or does not move sessions, never takes the order; it is then
// withdrawn and the session stays where it is.
type OrderRelocator struct {
	orders     *RelocationStore
	claimWait  time.Duration
	settleWait time.Duration
	poll       time.Duration
}

var _ Relocator = (*OrderRelocator)(nil)

// NewOrderRelocator returns a relocator over orders with the default waits.
func NewOrderRelocator(orders *RelocationStore) (*OrderRelocator, error) {
	if orders == nil {
		return nil, errors.New("placement relocator: nil relocation store")
	}
	return &OrderRelocator{
		orders: orders, claimWait: DefaultRelocationClaimWait,
		settleWait: DefaultRelocationSettleWait, poll: defaultRelocationPoll,
	}, nil
}

// Relocate implements Relocator. It returns nil only once the job reports
// the session running on move.ToHost.
func (r *OrderRelocator) Relocate(ctx context.Context, move PlacementMove) error {
	order, err := r.orders.Place(ctx, move, r.claimWait)
	if err != nil {
		return err
	}
	order, err = r.await(ctx, order, r.claimWait)
	if err != nil && order == nil {
		return err
	}
	if order.State == RelocationOrdered {
		withdrawn, withdrawErr := r.withdraw(ctx, order)
		if withdrawErr != nil {
			return errors.Join(err, withdrawErr)
		}
		if withdrawn {
			return errors.Join(fmt.Errorf("%w: %s", ErrRelocationNotTaken, move), err)
		}
		// The job took it between the last read and the withdrawal.
		order.State = RelocationTaken
	}
	if order.State == RelocationTaken && ctx.Err() == nil {
		if order, err = r.await(ctx, order, r.settleWait); err != nil && order == nil {
			return err
		}
	}
	switch order.State {
	case RelocationMoved, RelocationFailed:
		// A settled order has been read; one that cannot be removed expires.
		_, removeErr := r.withdraw(ctx, order)
		if order.State == RelocationFailed {
			return errors.Join(fmt.Errorf("%w: %s", ErrRelocationFailed, move), removeErr)
		}
		return nil
	default:
		return errors.Join(fmt.Errorf("%w: %s", ErrRelocationUnsettled, move), err)
	}
}

// await polls until the order leaves the state it was handed in, wait passes
// or ctx ends, and returns the order as last read. A nil order comes with an
// error: the record is gone or unreadable.
func (r *OrderRelocator) await(ctx context.Context, order *RelocationOrder, wait time.Duration) (*RelocationOrder, error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(r.poll)
	defer tick.Stop()
	from := order.State
	for {
		select {
		case <-ctx.Done():
			return order, ctx.Err()
		case <-deadline.C:
			return order, nil
		case <-tick.C:
		}
		read, err := r.orders.get(ctx, order.Move.TenantID, order.Move.WorkID)
		if err != nil {
			// A failed read says nothing about the order; the deadline
			// bounds the retries.
			if errors.Is(err, ErrRelocationIncoherent) {
				return nil, err
			}
			continue
		}
		if read == nil || read.Move != order.Move {
			return nil, fmt.Errorf("%w: %s: the order was removed or replaced", ErrRelocationUnsettled, order.Move)
		}
		order = read
		if order.State != from {
			return order, nil
		}
	}
}

// withdraw removes the order even when ctx has ended, so a leader that stops
// leaves no order behind.
func (r *OrderRelocator) withdraw(ctx context.Context, order *RelocationOrder) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), relocationWithdrawTimeout)
	defer cancel()
	return r.orders.remove(ctx, order)
}
