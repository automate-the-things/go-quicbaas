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

package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// The first-boot claim serializes first boot across the cluster. Replicas
// start in parallel, and a node that re-enters first boot while another is
// still delivering the admin credential would issue a second certificate and
// revoke the first. The claim is a lease record written with the IAM store's
// guarded verbs, which go-qrdb decides at the committed raft log position, so
// exactly one node holds it at a time. Its holder renews it while it works and
// deletes it when it is done; a holder that died is taken over once its lease
// has expired. The holder stops one renewal interval before the lease it last
// wrote runs out, even while a renewal is stalled, and reads the claim again
// right before it delivers the credential or grants the administrator, so a
// holder that was paused past its lease never writes after a takeover.

// firstBootClaimStore is the store the claim is written through: a reader plus
// the guarded verbs. A store without guarded writes cannot arbitrate the claim
// and is refused, never emulated with read-then-write.
type firstBootClaimStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
	atomicStore
}

// firstBootClaimKey lives outside the iam/ prefix so no IAM prefix scan ever
// reads it.
const firstBootClaimKey = "quicbaas/first-boot/claim"

// firstBootClaimHolderBytes is the size of the random holder identity.
const firstBootClaimHolderBytes = 16

// firstBootClaimReleaseTimeout bounds the release write at the end of first
// boot.
const firstBootClaimReleaseTimeout = 10 * time.Second

// Package variables so tests can shorten them.
var (
	// firstBootClaimLease is how long a claim stays valid without a renewal.
	firstBootClaimLease = 2 * time.Minute
	// firstBootClaimRenewEvery is how often the holder renews its lease. The
	// lease is renewed rather than made very long because first boot can wait
	// on an operator's hardware enrollment ceremony.
	firstBootClaimRenewEvery = firstBootClaimLease / 4
	// firstBootClaimPoll is how often a waiting node re-reads a held claim.
	firstBootClaimPoll = 2 * time.Second
)

// firstBootClaimLogger is the logging a claim needs.
type firstBootClaimLogger interface {
	Infof(format string, args ...interface{})
	Warnf(format string, args ...interface{})
}

// firstBootClaimRecord is the stored value of the claim.
type firstBootClaimRecord struct {
	Holder    string    `json:"holder"`
	ExpiresAt time.Time `json:"expires_at"`
}

// firstBootClaim is a claim this node holds. value is the exact record it last
// wrote; renewals and the release compare against it.
type firstBootClaim struct {
	store  firstBootClaimStore
	holder string
	mu     sync.Mutex
	value  []byte
}

// FirstBootClaimError reports a store failure while taking, renewing or
// releasing the first-boot claim.
type FirstBootClaimError struct {
	Op    string
	Cause error
}

func (e *FirstBootClaimError) Error() string {
	msg := "server: first-boot claim: " + e.Op
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

func (e *FirstBootClaimError) Unwrap() error { return e.Cause }

// FirstBootClaimLostError reports that the first-boot claim no longer holds
// the value this node wrote: it expired or another node took it over, so this
// node stopped first boot to avoid superseding another node's credential.
type FirstBootClaimLostError struct{}

func (e *FirstBootClaimLostError) Error() string {
	return "server: first-boot claim was taken over or expired; this node stopped first boot " +
		"to avoid superseding the admin credential another node is delivering"
}

func newFirstBootClaimHolder() (string, error) {
	buf := make([]byte, firstBootClaimHolderBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func newFirstBootClaimValue(holder string) ([]byte, error) {
	return json.Marshal(firstBootClaimRecord{Holder: holder, ExpiresAt: time.Now().Add(firstBootClaimLease)})
}

// acquireFirstBootClaim takes the cluster-wide first-boot claim, waiting while
// another node holds an unexpired one and taking over one whose lease ran out.
// It returns ctx's error when ctx ends first, and a *FirstBootClaimError on a
// store failure.
func acquireFirstBootClaim(ctx context.Context, store firstBootClaimStore, logger firstBootClaimLogger) (*firstBootClaim, error) {
	if store == nil {
		return nil, ErrTenantStoreNotAtomic
	}
	holder, err := newFirstBootClaimHolder()
	if err != nil {
		return nil, &FirstBootClaimError{Op: "generate holder", Cause: err}
	}
	loggedWait := false
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		value, err := newFirstBootClaimValue(holder)
		if err != nil {
			return nil, &FirstBootClaimError{Op: "encode claim", Cause: err}
		}
		stored, err := store.PutIfAbsent(ctx, firstBootClaimKey, value)
		if err != nil {
			return nil, &FirstBootClaimError{Op: "put claim", Cause: err}
		}
		if stored {
			return &firstBootClaim{store: store, holder: holder, value: value}, nil
		}

		current, err := store.Get(ctx, firstBootClaimKey)
		if err != nil && !dberrors.IsNotFound(err) {
			return nil, &FirstBootClaimError{Op: "read claim", Cause: err}
		}
		if err != nil || current == nil {
			// Released between the two calls: try again at once.
			continue
		}

		var record firstBootClaimRecord
		if jsonErr := json.Unmarshal(current, &record); jsonErr != nil || record.ExpiresAt.Before(time.Now()) {
			swapped, err := store.CompareAndSwap(ctx, firstBootClaimKey, current, value)
			if err != nil {
				return nil, &FirstBootClaimError{Op: "take over expired claim", Cause: err}
			}
			if swapped {
				if logger != nil {
					logger.Warnf("first boot: took over the expired bootstrap claim of holder %q", record.Holder)
				}
				return &firstBootClaim{store: store, holder: holder, value: value}, nil
			}
			continue
		}

		if !loggedWait && logger != nil {
			logger.Infof("first boot: waiting for node holding the bootstrap claim")
			loggedWait = true
		}
		timer := time.NewTimer(firstBootClaimPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// hold keeps the claim alive while first boot runs. The returned context is
// cancelled with a *FirstBootClaimLostError when a renewal finds the claim no
// longer holds this node's value, and at the fence: one renewal interval
// before the lease this node last wrote runs out, even while a renewal is
// still in flight (each renewal runs under that deadline). The returned stop
// func ends the renewals and releases the
// claim; it returns a *FirstBootClaimLostError when the claim was no longer
// this node's to release.
func (c *firstBootClaim) hold(ctx context.Context) (context.Context, func() error) {
	held, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	stopped := make(chan struct{})

	// The fence: this node stops treating the claim as its own a renewal
	// interval before the lease it last wrote runs out, whether or not a
	// renewal is still in flight. A renewal that stalls in the store cannot
	// keep the work running past the point where another node may take over.
	c.mu.Lock()
	fenceAt := firstBootClaimFence(c.value, time.Now())
	c.mu.Unlock()
	fence := time.AfterFunc(time.Until(fenceAt), func() { cancel(&FirstBootClaimLostError{}) })

	go func() {
		defer close(stopped)
		defer fence.Stop()
		ticker := time.NewTicker(firstBootClaimRenewEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-held.Done():
				return
			case <-ticker.C:
			}
			renewedAt := time.Now()
			next, err := newFirstBootClaimValue(c.holder)
			if err != nil {
				cancel(&FirstBootClaimError{Op: "encode claim", Cause: err})
				return
			}
			renewCtx, renewCancel := context.WithDeadline(held, fenceAt)
			c.mu.Lock()
			swapped, err := c.store.CompareAndSwap(renewCtx, firstBootClaimKey, c.value, next)
			if err == nil && swapped {
				c.value = next
			}
			c.mu.Unlock()
			renewCancel()
			switch {
			case err != nil:
				// The fence timer ends the work once the lease can no longer be
				// trusted; until then a failed renewal is retried.
				if !time.Now().Before(fenceAt) {
					cancel(&FirstBootClaimLostError{})
					return
				}
			case !swapped:
				cancel(&FirstBootClaimLostError{})
				return
			default:
				fenceAt = firstBootClaimFence(next, renewedAt)
				if !fence.Stop() {
					// The fence fired while the renewal was in flight: the work
					// has already been cancelled.
					return
				}
				fence.Reset(time.Until(fenceAt))
			}
		}
	}()

	var once sync.Once
	var stopErr error
	stop := func() error {
		once.Do(func() {
			close(done)
			<-stopped
			cancel(nil)

			releaseCtx, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), firstBootClaimReleaseTimeout)
			defer releaseCancel()
			c.mu.Lock()
			value := bytes.Clone(c.value)
			c.mu.Unlock()
			deleted, err := c.store.CompareAndDelete(releaseCtx, firstBootClaimKey, value)
			switch {
			case err != nil:
				stopErr = &FirstBootClaimError{Op: "release claim", Cause: err}
			case !deleted:
				stopErr = &FirstBootClaimLostError{}
			}
		})
		return stopErr
	}
	return held, stop
}

// firstBootClaimFence is the time this node stops trusting a claim value it
// wrote: the value's expiry less one renewal interval. The expiry is capped at
// written plus the lease, so a value that does not decode is fenced as if it
// had just been written.
func firstBootClaimFence(value []byte, written time.Time) time.Time {
	expires := written.Add(firstBootClaimLease)
	var record firstBootClaimRecord
	if err := json.Unmarshal(value, &record); err == nil && record.ExpiresAt.Before(expires) {
		expires = record.ExpiresAt
	}
	return expires.Add(-firstBootClaimRenewEvery)
}

// verify reports whether this node still holds the claim. It returns a
// *FirstBootClaimLostError when ctx (the context hold returned) was cancelled
// because the claim was lost or fenced, and when the stored claim is no longer
// one this node wrote. First boot calls it right before each write another
// node's bootstrap would conflict with, so a holder that was paused past its
// lease never delivers a credential or a grant.
//
// The stored value is matched on its holder, the random identity only this
// claim writes, rather than on c.value: a renewal holds c.mu across its store
// write, and a check that waited on a stalled renewal would stall with it.
func (c *firstBootClaim) verify(ctx context.Context) error {
	current, err := c.store.Get(ctx, firstBootClaimKey)
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err != nil {
		if dberrors.IsNotFound(err) {
			return &FirstBootClaimLostError{}
		}
		return &FirstBootClaimError{Op: "verify claim", Cause: err}
	}
	var record firstBootClaimRecord
	if err := json.Unmarshal(current, &record); err != nil || record.Holder != c.holder || !time.Now().Before(record.ExpiresAt) {
		return &FirstBootClaimLostError{}
	}
	return nil
}
