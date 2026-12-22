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

// turnAdmissionHold is a turn's claim on its session's admission record
// (account_ledger_admission.go). It renews the record while the turn runs,
// and is released once the turn's consumption is visible to every node, or
// kept, marked unrecorded, while it is not.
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

	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

func newTurnAdmissionHold(ctx context.Context, store turnAdmissionStore, logger interfaces.Logger, tenantID, accountID, sessionID string, raw []byte) *turnAdmissionHold {
	hold := &turnAdmissionHold{
		store:     store,
		logger:    logger,
		tenantID:  tenantID,
		accountID: accountID,
		sessionID: sessionID,
		base:      context.WithoutCancel(ctx),
		raw:       raw,
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	go hold.renew()
	return hold
}

// renew moves the record's expiry forward every TTL/3 until stopped. A
// failed renewal is logged and retried on the next tick.
func (h *turnAdmissionHold) renew() {
	defer close(h.done)
	ticker := time.NewTicker(turnAdmissionTTL / 3)
	defer ticker.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-ticker.C:
		}
		h.mu.Lock()
		if h.raw != nil {
			rctx, cancel := recordingContext(h.base)
			next, err := h.store.RenewTurnAdmission(rctx, h.tenantID, h.accountID, h.sessionID, h.raw, time.Now().UTC())
			cancel()
			if err != nil {
				h.warnf("orchestration: turn admission not renewed; it expires unless a later renewal lands: session=%s account=%s err=%s",
					h.sessionID, h.accountID, err.Error())
			} else {
				h.raw = next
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

// stopRenewal ends the renewal goroutine and waits for it. Idempotent.
func (h *turnAdmissionHold) stopRenewal() {
	h.stopOnce.Do(func() { close(h.stop) })
	<-h.done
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
		raw, err := store.AcquireTurnAdmission(ctx, tenantID, accountID, sessionID, holder, time.Now().UTC())
		switch {
		case err == nil:
			hold := newTurnAdmissionHold(ctx, store, s.logger, tenantID, accountID, sessionID, raw)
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
