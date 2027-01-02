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
	"fmt"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

const (
	turnAdmissionFirstWait = 50 * time.Millisecond
	turnAdmissionMaxWait   = time.Second

	// turnAdmissionReleaseAttempts is how many deletes release makes inline
	// before it hands the record to the background retry.
	turnAdmissionReleaseAttempts = 4
)

// errTurnAdmissionUnrenewed is the cause of a turn stopped because its
// admission is about to expire without a successful renewal.
var errTurnAdmissionUnrenewed = errors.New("turn admission not renewed in time")

// turnAdmissionTiming is when a hold renews its record and when it gives the
// turn up.
type turnAdmissionTiming struct {
	ttl      time.Duration // how long one renewal keeps the record
	interval time.Duration // between two renewals
	// margin is how long before the record expires the turn is stopped, so
	// the agent has ended and the nodes' clocks may differ when another node
	// can decide about the record.
	margin time.Duration
}

// defaultTurnAdmissionTiming leaves room for two renewals before the turn is
// stopped.
func defaultTurnAdmissionTiming() turnAdmissionTiming {
	return turnAdmissionTiming{
		ttl:      turnAdmissionTTL,
		interval: turnAdmissionTTL / 3,
		margin:   turnAdmissionTTL / 6,
	}
}

// timedTurnAdmissionStore is an admission store whose records do not last
// turnAdmissionTTL.
type timedTurnAdmissionStore interface {
	turnAdmissionTiming() turnAdmissionTiming
}

func turnAdmissionTimingOf(store turnAdmissionStore) turnAdmissionTiming {
	if timed, ok := store.(timedTurnAdmissionStore); ok {
		return timed.turnAdmissionTiming()
	}
	return defaultTurnAdmissionTiming()
}

// TurnAdmissionLostError reports a turn that was stopped because it no longer
// holds its session's admission: an operator cleared the record, or the store
// did not renew it in time. Another node may admit the session's next turn.
type TurnAdmissionLostError struct {
	SessionID string
	AccountID string
	Cause     error
}

func (e *TurnAdmissionLostError) Error() string {
	return fmt.Sprintf("agent: turn stopped: session %s no longer holds its admission on account %s: %v",
		e.SessionID, e.AccountID, e.Cause)
}

func (e *TurnAdmissionLostError) Unwrap() error { return e.Cause }

// turnAdmissionLoss returns the lost admission that cancelled work, or nil.
func turnAdmissionLoss(work context.Context) error {
	var lost *TurnAdmissionLostError
	if errors.As(context.Cause(work), &lost) {
		return lost
	}
	return nil
}

// turnStopError is the error of work that failed with err: the lost admission
// when that is what cancelled it, err otherwise.
func turnStopError(work context.Context, err error) error {
	if lost := turnAdmissionLoss(work); lost != nil {
		return lost
	}
	return err
}

// turnAdmissionHold is a turn's claim on its session's admission record
// (account_ledger_admission.go). It renews the record while the turn runs,
// and is released once the turn's consumption is visible to every node, or
// kept, marked unrecorded, while it is not. A turn whose record is lost, or
// not renewed in time, is stopped through its workContext.
type turnAdmissionHold struct {
	store     turnAdmissionStore
	logger    interfaces.Logger
	tenantID  string
	accountID string
	sessionID string

	// base carries the admitting context's values, never its cancellation:
	// the record outlives the caller's request.
	base context.Context

	mu sync.Mutex
	// raw is the record as stored; nil once a delete of it succeeded.
	raw  []byte
	kept bool
	// releasing is set once release has begun: the record is being deleted,
	// so neither a second release nor a keep touches it again.
	releasing bool

	// retrier runs the background release retry when the inline retries
	// run out. Nil leaves the record to expire, as a refusal.
	retrier *pendingConsumption

	timing turnAdmissionTiming

	// lost is cancelled, with a *TurnAdmissionLostError as cause, when the
	// turn must stop. expiry does so when no renewal succeeds in time; it is
	// a timer of its own because a renewal call can hang.
	lost     context.Context
	loseFunc context.CancelCauseFunc
	expiry   *time.Timer

	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

// newTurnAdmissionHold holds the record raw. acquired is when the acquire call
// began, on the monotonic clock: the record expires no earlier than its TTL
// after that.
func newTurnAdmissionHold(ctx context.Context, store turnAdmissionStore, logger interfaces.Logger, tenantID, accountID, sessionID string, raw []byte, timing turnAdmissionTiming, acquired time.Time) *turnAdmissionHold {
	hold := &turnAdmissionHold{
		store:     store,
		logger:    logger,
		tenantID:  tenantID,
		accountID: accountID,
		sessionID: sessionID,
		base:      context.WithoutCancel(ctx),
		raw:       raw,
		timing:    timing,
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	hold.lost, hold.loseFunc = context.WithCancelCause(hold.base)
	hold.expiry = time.AfterFunc(hold.untilUnrenewed(acquired), func() { hold.lose(errTurnAdmissionUnrenewed) })
	go hold.renew()
	return hold
}

// untilUnrenewed is how long the turn may still run on a record whose last
// successful acquire or renew call began at since.
func (h *turnAdmissionHold) untilUnrenewed(since time.Time) time.Duration {
	return time.Until(since.Add(h.timing.ttl - h.timing.margin))
}

// lose stops the turn's work. The first cause is the one reported.
func (h *turnAdmissionHold) lose(cause error) {
	h.loseFunc(&TurnAdmissionLostError{SessionID: h.sessionID, AccountID: h.accountID, Cause: cause})
}

// workContext derives the context of the turn's work from ctx: it is
// cancelled when the admission is lost. What records the turn stays on ctx.
// The returned function ends the context. A nil hold adds nothing to ctx.
func (h *turnAdmissionHold) workContext(ctx context.Context) (context.Context, func()) {
	if h == nil {
		return ctx, func() {}
	}
	work, cancel := context.WithCancelCause(ctx)
	detach := context.AfterFunc(h.lost, func() { cancel(context.Cause(h.lost)) })
	return work, func() {
		detach()
		cancel(nil)
	}
}

// renew moves the record's expiry forward every interval until stopped. A
// renewal that finds the record gone or changed stops the turn. Any other
// failure is logged and retried on the next tick; the expiry timer stops the
// turn when none succeeds in time.
func (h *turnAdmissionHold) renew() {
	defer close(h.done)
	ticker := time.NewTicker(h.timing.interval)
	defer ticker.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-ticker.C:
		}
		h.mu.Lock()
		if h.raw != nil {
			started := time.Now()
			rctx, cancel := recordingContext(h.base)
			next, err := h.store.RenewTurnAdmission(rctx, h.tenantID, h.accountID, h.sessionID, h.raw, started.UTC())
			cancel()
			if errors.Is(err, errTurnAdmissionLost) {
				// raw stays: release compares before it deletes, so it
				// cannot remove another turn's record.
				h.warnf("orchestration: turn admission lost; the turn is stopped: session=%s account=%s", h.sessionID, h.accountID)
				h.lose(err)
				h.mu.Unlock()
				return
			}
			if err != nil {
				h.warnf("orchestration: turn admission not renewed; it expires unless a later renewal lands: session=%s account=%s err=%s",
					h.sessionID, h.accountID, err.Error())
			} else {
				h.raw = next
				h.expiry.Reset(h.untilUnrenewed(started))
			}
		}
		h.mu.Unlock()
	}
}

func (h *turnAdmissionHold) warnf(format string, args ...interface{}) {
	if h.logger != nil {
		h.logger.Warnf(format, args...)
	}
}

// stopRenewal ends the renewal goroutine, waits for it, and stops the expiry
// timer. Idempotent.
func (h *turnAdmissionHold) stopRenewal() {
	h.stopOnce.Do(func() { close(h.stop) })
	<-h.done
	h.expiry.Stop()
}

// release deletes the admission record. A nil hold, or one already released
// or releasing, is a no-op.
//
// The hold keeps the record as stored until a delete succeeds: a failed
// delete is retried with backoff, and when the retries here run out, one
// background goroutine (retryRelease) keeps retrying until the delete lands or
// the service shuts down. Dropping the record on a failed delete would leave
// it to expire, and an expired record refuses the account's turns on every
// node until reconciliation, which never clears a released turn.
func (h *turnAdmissionHold) release(_ context.Context) {
	if h == nil {
		return
	}
	h.stopRenewal()
	h.mu.Lock()
	if h.releasing || h.raw == nil {
		h.mu.Unlock()
		return
	}
	h.releasing = true
	h.mu.Unlock()

	wait := turnAdmissionFirstWait
	for attempt := 0; attempt < turnAdmissionReleaseAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(wait)
			wait = nextTurnAdmissionWait(wait)
		}
		if h.tryRelease() {
			return
		}
	}
	if h.retrier == nil || !h.retrier.goReleaseRetry(func(stop <-chan struct{}) { h.retryRelease(stop, wait) }) {
		h.warnf("orchestration: turn admission not released and no retry is left; the record expires and refuses the account until it is cleared: session=%s account=%s",
			h.sessionID, h.accountID)
	}
}

// tryRelease makes one delete of the record and reports whether the record is
// gone. A delete that finds the record changed is success: the store treats
// a lost compare-and-swap as nil.
func (h *turnAdmissionHold) tryRelease() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.raw == nil {
		return true
	}
	rctx, cancel := recordingContext(h.base)
	defer cancel()
	if err := h.store.ReleaseTurnAdmission(rctx, h.tenantID, h.accountID, h.sessionID, h.raw); err != nil {
		h.warnf("orchestration: turn admission not released; retrying: session=%s account=%s err=%s",
			h.sessionID, h.accountID, err.Error())
		return false
	}
	h.raw = nil
	return true
}

// retryRelease retries the delete in the background until it succeeds or
// stop closes (service shutdown). A record left at shutdown expires and
// refuses the account: the spend check stays closed.
func (h *turnAdmissionHold) retryRelease(stop <-chan struct{}, wait time.Duration) {
	for {
		timer := time.NewTimer(wait)
		select {
		case <-stop:
			timer.Stop()
			h.warnf("orchestration: turn admission release abandoned at shutdown; the record expires and refuses the account until it is cleared: session=%s account=%s",
				h.sessionID, h.accountID)
			return
		case <-timer.C:
		}
		if h.tryRelease() {
			return
		}
		wait = nextTurnAdmissionWait(wait)
	}
}

func nextTurnAdmissionWait(wait time.Duration) time.Duration {
	wait *= 2
	if wait > turnAdmissionMaxWait {
		wait = turnAdmissionMaxWait
	}
	return wait
}

// goReleaseRetry runs retry on a goroutine joined at shutdown with the
// pending drainer (shutdown.go's consumption phase), and passes it the stop
// channel stopDrainer closes. It reports false, running nothing, once the
// service is stopping.
func (p *pendingConsumption) goReleaseRetry(retry func(stop <-chan struct{})) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return false
	}
	p.initLocked()
	p.drainers.Add(1)
	stop := p.stop
	go func() {
		defer p.drainers.Done()
		retry(stop)
	}()
	return true
}

// keep stops renewing the record and marks it unrecorded: the turn's
// consumption is in neither the ledger nor the shared pending list, so every
// node refuses the account's turns until it is. If the mark fails the record
// still expires after the TTL, and an expired record refuses as well.
func (h *turnAdmissionHold) keep(ctx context.Context, entry ConsumptionEntry) {
	if h == nil {
		return
	}
	h.stopRenewal()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.releasing {
		// The turn was released and its record is being deleted: marking it
		// now would resurrect a record no turn holds.
		return
	}
	h.kept = true
	if h.raw == nil {
		return
	}
	rctx, cancel := recordingContext(ctx)
	defer cancel()
	next, err := h.store.KeepTurnAdmission(rctx, h.tenantID, h.accountID, h.sessionID, h.raw, entry)
	if err != nil {
		h.warnf("orchestration: turn admission not marked unrecorded; other nodes refuse the account once it expires: session=%s account=%s err=%s",
			h.sessionID, h.accountID, err.Error())
		return
	}
	h.raw = next
}

// releaseUnlessKept releases the record unless keep claimed it for an
// unrecorded consumption.
func (h *turnAdmissionHold) releaseUnlessKept(ctx context.Context) {
	if h == nil {
		return
	}
	h.mu.Lock()
	kept := h.kept
	h.mu.Unlock()
	if kept {
		return
	}
	h.release(ctx)
}

// admitTurn claims the session's admission record in the ledger's shared
// store, so a turn on any control-plane node over that store waits for this
// one to be recorded. The caller rechecks pending consumption after every
// acquisition: another node's turn may have released the record, with its
// consumption on the shared pending list, between the caller's first check
// and this acquisition.
//
// A ledger that keeps no admission records, or a session with no pooled
// account, admits without a hold. An unrecorded or expired record refuses
// the turn as pending consumption; a store fault refuses it as an
// unavailable spend check. Neither refusal is run or charged.
func (s *agentServiceImpl) admitTurn(ctx context.Context, sessionID, turnID string) (*turnAdmissionHold, error) {
	store, ok := s.ledger.(turnAdmissionStore)
	if !ok || sessionID == "" {
		return nil, nil
	}
	tenantID, accountID, err := s.turnSessionAccount(ctx, sessionID)
	if err != nil {
		return nil, spendCheckFault(ctx, sessionID, "", err)
	}
	if accountID == "" {
		return nil, nil
	}
	holder := admissionHolder(s.node, s.incarnation, turnID)
	wait := turnAdmissionFirstWait
	for {
		started := time.Now()
		raw, err := store.AcquireTurnAdmission(ctx, tenantID, accountID, sessionID, holder, started.UTC())
		switch {
		case err == nil:
			hold := newTurnAdmissionHold(ctx, store, s.logger, tenantID, accountID, sessionID, raw, turnAdmissionTimingOf(store), started)
			hold.retrier = &s.pendingLedger
			return hold, nil
		case errors.Is(err, errTurnAdmissionBusy):
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			wait *= 2
			if wait > turnAdmissionMaxWait {
				wait = turnAdmissionMaxWait
			}
		case errors.Is(err, errTurnAdmissionUnrecorded):
			return nil, &ConsumptionPendingError{SessionID: sessionID, AccountID: accountID, Pending: 1, Err: err}
		default:
			return nil, spendCheckFault(ctx, sessionID, accountID, err)
		}
	}
}
