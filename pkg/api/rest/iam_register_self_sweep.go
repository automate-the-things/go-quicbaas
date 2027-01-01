//go:build rest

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

package rest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// SelfRegistrationTenantInUseError reports an unfinished self-registration
// whose tenant holds more than the registrant's pending account. The tenant is
// not discarded: what else it holds is not the registration's to delete.
type SelfRegistrationTenantInUseError struct {
	TenantID string
}

// Error implements the error interface.
func (e *SelfRegistrationTenantInUseError) Error() string {
	return "iam.self_registration: tenant " + e.TenantID +
		" holds more than its registrant's pending account; it is not discarded"
}

// registrationTimer is the part of *time.Timer the sweeper keeps, so a test
// can fire a timer instead of waiting for it.
type registrationTimer interface {
	Stop() bool
}

// registrationSweeper discards the self-registrations a restart left
// unfinished. A session begun by this process is reaped by its own timer; a
// restart loses that timer, and the broker's record on the tenant
// (iam.Tenant.SelfRegistration) is what survives it. The sweep at startup
// discards each such tenant already past its expiry and arms a timer for each
// that is not, so a registration still inside its expiry at the restart is
// discarded when it expires rather than at the next restart. stop, called on
// server shutdown, cancels every armed timer. A tenant that a session of this
// process still registers is that session's reaper's, and is left to it.
type registrationSweeper struct {
	tenants  iam.TenantManager
	store    *iam.IdentityStore
	sessions *registrationSessionStore
	logger   *logger.Logger

	now       func() time.Time
	afterFunc func(time.Duration, func()) registrationTimer

	// Both maps are keyed by the tenant ID for a discard, and by a recheckKey
	// for a recheck.
	timers   sync.Map // key -> registrationTimer
	failures sync.Map // key -> consecutive failures (int)
	stopped  atomic.Bool
}

const (
	// registrationRetryBase is the wait before the first retry of a failed
	// discard; each further failure doubles it up to registrationRetryMax.
	registrationRetryBase = 5 * time.Second
	registrationRetryMax  = 5 * time.Minute
)

// newRegistrationSweeper builds a sweeper over the resolved stores, on the
// wall clock.
func newRegistrationSweeper(tenants iam.TenantManager, store *iam.IdentityStore, log *logger.Logger) *registrationSweeper {
	return &registrationSweeper{
		tenants:  tenants,
		store:    store,
		sessions: globalRegSessionStore,
		logger:   log,
		now:      time.Now,
		afterFunc: func(d time.Duration, f func()) registrationTimer {
			return time.AfterFunc(d, f)
		},
	}
}

// sweep settles every tenant that records an unfinished registration. A
// failure in one tenant does not stop the rest, and every failure is returned.
func (s *registrationSweeper) sweep(ctx context.Context) error {
	if s.tenants == nil || s.store == nil {
		// A server without them provisioned no registration to sweep.
		return nil
	}
	list, err := s.tenants.ListTenants(ctx, iam.ListOptions{})
	if err != nil {
		return err
	}
	var errs []error
	for _, tenant := range list {
		if tenant.SelfRegistration == nil {
			continue
		}
		if err := s.settle(ctx, tenant); err != nil {
			errs = append(errs, err)
			s.retry(ctx, tenant.ID, err)
		}
	}
	return errors.Join(errs...)
}

// settle discards the tenant's registration once it has expired, and until
// then arms a timer that settles it again at its expiry.
func (s *registrationSweeper) settle(ctx context.Context, tenant *iam.Tenant) error {
	if s.sessions.holdsTenant(tenant.ID) {
		return nil
	}
	if wait := tenant.SelfRegistration.Expires.Sub(s.now()); wait > 0 {
		s.arm(ctx, tenant.ID, wait)
		return nil
	}
	// The discard is bound to the registration whose expiry was just read, so
	// a later registration that reused the tenant ID is never claimed.
	err := discardUnfinishedTenant(ctx, s.tenants, s.store, unfinishedRegistration{
		tenantID:       tenant.ID,
		registrationID: tenant.SelfRegistration.ID,
	})
	var held *SelfRegistrationClaimHeldError
	if errors.As(err, &held) {
		// A finish or cleanup elsewhere holds the registration. Settle it
		// again once that claim lapses: by then it has completed, or its
		// holder died and the registration is still to be discarded.
		wait := held.LeaseUntil.Sub(s.now())
		if wait < time.Second {
			wait = time.Second
		}
		s.arm(ctx, tenant.ID, wait)
		return nil
	}
	return err
}

// arm schedules the tenant to be settled again after wait, in place of its
// earlier timer.
func (s *registrationSweeper) arm(ctx context.Context, tenantID string, wait time.Duration) {
	s.schedule(tenantID, wait, func() {
		s.settled(ctx, tenantID, s.expire(ctx, tenantID))
	})
}

// settled records the outcome of an expired registration's discard: a failed
// one is retried.
func (s *registrationSweeper) settled(ctx context.Context, tenantID string, err error) {
	if err != nil {
		s.logger.WithError(err).Error("iam.self_registration: discarding an expired registration failed")
		s.retry(ctx, tenantID, err)
		return
	}
	s.failures.Delete(tenantID)
}

// schedule runs fire after wait, in place of the earlier timer under key.
// Nothing is armed once the sweeper has stopped; a timer armed while stop runs
// is cancelled here, so none outlives the server.
func (s *registrationSweeper) schedule(key any, wait time.Duration, fire func()) {
	if s.stopped.Load() {
		return
	}
	timer := s.afterFunc(wait, func() {
		s.timers.Delete(key)
		fire()
	})
	if previous, loaded := s.timers.Swap(key, timer); loaded {
		if prev, ok := previous.(registrationTimer); ok {
			prev.Stop()
		}
	}
	if s.stopped.Load() && s.timers.CompareAndDelete(key, timer) {
		timer.Stop()
	}
}

// recheckKey is the key of a recheck. It names the registration beside the
// tenant ID, so a recheck never replaces the timer of another registration of
// the same ID.
type recheckKey struct {
	tenantID, registrationID string
}

// recheck schedules a look after wait at the record that registration
// registrationID may have left under tenantID, for a failed create whose
// record could not be read. A record that is gone or that is not this
// registration's ends it, and this registration's own is settled as at its
// expiry. While the record cannot be read, the look is repeated with the
// backoff of a failed discard.
func (s *registrationSweeper) recheck(ctx context.Context, tenantID, registrationID string, wait time.Duration) {
	key := recheckKey{tenantID: tenantID, registrationID: registrationID}
	s.schedule(key, wait, func() {
		if s.stopped.Load() || s.tenants == nil {
			return
		}
		record, err := iam.TenantRecord(ctx, s.tenants, tenantID)
		if err != nil && !dberrors.IsNotFound(err) {
			s.logger.WithError(err).Error("iam.self_registration: reading the record of a failed registration failed")
			s.recheck(ctx, tenantID, registrationID, registrationRetryDelay(s.failed(key)))
			return
		}
		s.failures.Delete(key)
		if err != nil || !isRegistrationRecord(record, registrationID) {
			return
		}
		s.settled(ctx, tenantID, s.settle(ctx, record))
	})
}

// failed counts one more consecutive failure under key and returns the count.
func (s *registrationSweeper) failed(key any) int {
	attempt := 1
	if v, ok := s.failures.Load(key); ok {
		if n, isInt := v.(int); isInt {
			attempt = n + 1
		}
	}
	s.failures.Store(key, attempt)
	return attempt
}

// retry rearms the discard of tenantID after it failed with err, with a
// backoff that doubles per consecutive failure from registrationRetryBase up
// to registrationRetryMax, so a transient storage failure at expiry never
// leaves the pending account and its tenant behind. A tenant another account
// now uses is not retried: it is no longer an unfinished registration.
func (s *registrationSweeper) retry(ctx context.Context, tenantID string, err error) {
	var inUse *SelfRegistrationTenantInUseError
	if errors.As(err, &inUse) || s.stopped.Load() {
		s.failures.Delete(tenantID)
		return
	}
	s.arm(ctx, tenantID, registrationRetryDelay(s.failed(tenantID)))
}

// registrationRetryDelay is the wait before the attempt-th retry of a failed
// discard: registrationRetryBase doubled per earlier attempt, capped at
// registrationRetryMax.
func registrationRetryDelay(attempt int) time.Duration {
	delay := registrationRetryBase
	for i := 1; i < attempt && delay < registrationRetryMax; i++ {
		delay *= 2
	}
	if delay > registrationRetryMax {
		delay = registrationRetryMax
	}
	return delay
}

// expire settles the tenant when its timer fires. It re-reads the tenant
// first: one that is gone, or whose registration was finished meanwhile, is
// left alone.
func (s *registrationSweeper) expire(ctx context.Context, tenantID string) error {
	// A server without a tenant manager provisioned no registration to
	// discard, as in sweep.
	if s.stopped.Load() || s.tenants == nil {
		return nil
	}
	tenant, err := iam.TenantRecord(ctx, s.tenants, tenantID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if tenant.SelfRegistration == nil {
		return nil
	}
	return s.settle(ctx, tenant)
}

// stop cancels every armed timer, rechecks included, and arms no more. It is called on server
// shutdown.
func (s *registrationSweeper) stop() {
	s.stopped.Store(true)
	s.timers.Range(func(key, value any) bool {
		if timer, ok := value.(registrationTimer); ok {
			timer.Stop()
		}
		s.timers.Delete(key)
		return true
	})
}

// registrationClaimLease is how long a finish or cleanup holds its claim on a
// registration. It bounds one finish: the ceremony, the activation and the
// clearing of the registration record. A holder that dies loses the claim
// when the lease lapses, so it never pins the registration.
const registrationClaimLease = 5 * time.Minute

// registrationClaimHolderBytes is the size of a claim holder's random name.
const registrationClaimHolderBytes = 16

// SelfRegistrationClaimHeldError reports a registration that cleanup did not
// discard because a finish or another cleanup holds a live claim on it.
type SelfRegistrationClaimHeldError struct {
	TenantID   string
	LeaseUntil time.Time
}

// Error implements the error interface.
func (e *SelfRegistrationClaimHeldError) Error() string {
	return "iam.self_registration: tenant " + e.TenantID +
		" is claimed by a finish or cleanup until " + e.LeaseUntil.UTC().Format(time.RFC3339) + "; it is not discarded"
}

// newRegistrationClaimHolder names one finish or cleanup attempt. It is
// random, and never derived from the session ID, which is a bearer secret and
// must not be written to the tenant record.
func newRegistrationClaimHolder() string {
	b := make([]byte, registrationClaimHolderBytes)
	// crypto/rand.Read never returns an error; it aborts the program when
	// the system's randomness fails.
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// claimRegistration takes the claim on the tenant's unfinished registration
// through the tenant manager. A manager that cannot take it fails closed with
// an "unsupported" claim error.
func claimRegistration(ctx context.Context, tenants iam.TenantManager, tenantID, registrationID, state, holder string) (iam.SelfRegistrationFence, error) {
	claimer, ok := tenants.(iam.SelfRegistrationClaimer)
	if !ok {
		return iam.SelfRegistrationFence{}, &iam.SelfRegistrationClaimError{TenantID: tenantID, Reason: iam.SelfRegistrationClaimUnsupported}
	}
	tenant, err := claimer.ClaimSelfRegistration(context.WithoutCancel(ctx), tenantID, iam.SelfRegistrationClaim{
		State:          state,
		Holder:         holder,
		Lease:          registrationClaimLease,
		RegistrationID: registrationID,
	})
	if err != nil {
		return iam.SelfRegistrationFence{}, err
	}
	return iam.SelfRegistrationFenceOf(tenant), nil
}

// finishRegistration clears the tenant's registration record under the
// finish's claim. A finisher whose claim was taken over gets
// SelfRegistrationClaimLost and writes nothing.
func finishRegistration(ctx context.Context, tenants iam.TenantManager, sess *registrationSession) error {
	fencer, ok := tenants.(iam.SelfRegistrationFencer)
	if !ok {
		return &iam.SelfRegistrationClaimError{TenantID: sess.tenantID, Reason: iam.SelfRegistrationClaimUnsupported}
	}
	_, err := fencer.FinishSelfRegistration(context.WithoutCancel(ctx), sess.tenantID, sess.claimFence)
	return err
}

// discardRegistrationRecord marks the tenant's registration discarded and
// removes the tenant, under the discard claim's fence. A cleanup whose claim
// was taken over gets SelfRegistrationClaimLost and deletes nothing.
func discardRegistrationRecord(ctx context.Context, tenants iam.TenantManager, tenantID string, fence iam.SelfRegistrationFence) error {
	fencer, ok := tenants.(iam.SelfRegistrationFencer)
	if !ok {
		return &iam.SelfRegistrationClaimError{TenantID: tenantID, Reason: iam.SelfRegistrationClaimUnsupported}
	}
	return fencer.DiscardSelfRegistration(context.WithoutCancel(ctx), tenantID, fence)
}

// registrationClaimLost reports whether err says the caller's claim on the
// registration record was taken over by another holder.
func registrationClaimLost(err error) bool {
	var claimErr *iam.SelfRegistrationClaimError
	return errors.As(err, &claimErr) && claimErr.Reason == iam.SelfRegistrationClaimLost
}

// claimRegistrationForFinish claims the session's registration as finishing.
// refused is true when the claim was refused because cleanup holds it or the
// registration is already finished: the session is then spent, and there is
// nothing for this finish to discard. Any other error is a failure to claim.
func (h *IAMHandler) claimRegistrationForFinish(ctx context.Context, tenants iam.TenantManager, sess *registrationSession) (refused bool, err error) {
	sess.claimHolder = newRegistrationClaimHolder()
	sess.claimFence, err = claimRegistration(ctx, tenants, sess.tenantID, sess.registrationID, iam.SelfRegistrationFinishing, sess.claimHolder)
	var claimErr *iam.SelfRegistrationClaimError
	if errors.As(err, &claimErr) &&
		(claimErr.Reason == iam.SelfRegistrationClaimFinished || claimErr.Reason == iam.SelfRegistrationClaimHeld) {
		return true, err
	}
	return false, err
}

// unfinishedRegistration names the registration a cleanup removes.
type unfinishedRegistration struct {
	tenantID string
	// registrationID binds the cleanup to one registration; empty matches
	// whichever registration the record carries.
	registrationID string
	// registrantID is the account the caller's session created, used when
	// the record names none (begin failed before recording it); zero when
	// the caller has no session.
	registrantID uint64
	// holder names the cleanup's claim; empty takes a fresh one.
	holder string
}

// discardUnfinishedTenant deletes an expired registration's account and
// tenant, after verifying the tenant is the registration's own: the tenant's
// record says self-registration created it, and it holds no account but the
// registrant the record names, still pending. A tenant holding any other
// account, or any application, is reported and kept. A registrant that is
// already active means the finish activated it but did not clear the record:
// the record is cleared and nothing is deleted. A tenant whose creation or
// removal has not finished goes to the removal without that user check; the
// removal refuses a tenant that turns out to be finished and in use.
//
// It first claims the registration as discarding, under reg.holder (a fresh
// one when empty). The claim is a conditional write on the tenant record that
// a finish on any node also takes before its ceremony, and it is what makes
// the user check and the delete below one decision across nodes: a finish
// that holds the claim is not deleted from under it, and a finish that comes
// later is refused. A registration already finished, or replaced by another,
// is left alone; one held by a live claim elsewhere is reported with
// *SelfRegistrationClaimHeldError; and a store that cannot take the claim
// deletes nothing.
func discardUnfinishedTenant(ctx context.Context, tenants iam.TenantManager, store *iam.IdentityStore, reg unfinishedRegistration) error {
	tenantID, holder := reg.tenantID, reg.holder
	if holder == "" {
		holder = newRegistrationClaimHolder()
	}
	fence, err := claimRegistration(ctx, tenants, tenantID, reg.registrationID, iam.SelfRegistrationDiscarding, holder)
	if err != nil {
		var claimErr *iam.SelfRegistrationClaimError
		if errors.As(err, &claimErr) {
			switch claimErr.Reason {
			case iam.SelfRegistrationClaimFinished:
				return nil
			case iam.SelfRegistrationClaimHeld:
				return &SelfRegistrationClaimHeldError{TenantID: tenantID, LeaseUntil: claimErr.LeaseUntil}
			}
		}
		return err
	}
	registrant := fence.RegistrantID
	if registrant == 0 {
		registrant = reg.registrantID
	}
	sess := &registrationSession{tenantID: tenantID, registrationID: fence.RegistrationID}
	record, err := iam.TenantRecord(context.WithoutCancel(ctx), tenants, tenantID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	// The registrant's account is made after the creation finished, so a
	// tenant whose creation or removal has not finished has none to compare.
	// Its ID may be retired, and its users can then not be listed. The removal
	// itself checks what such a tenant holds. A server without an identity
	// store created no account to keep or remove; only the tenant is discarded.
	if store != nil && record.Provisioning == nil {
		// Two is enough to tell "only the registrant" from "more than that".
		users, err := store.ListUsers(ctx, tenantID, iam.ListOptions{Limit: 2})
		if err != nil {
			return err
		}
		switch {
		case len(users) > 1:
			return &SelfRegistrationTenantInUseError{TenantID: tenantID}
		case len(users) == 1:
			if registrant == 0 || users[0].ID != registrant {
				return &SelfRegistrationTenantInUseError{TenantID: tenantID}
			}
			if users[0].Lifecycle != iam.LifecyclePending {
				return reconcileFinishedRegistration(ctx, tenants, tenantID, fence.RegistrationID, holder)
			}
			sess.userID = users[0].ID
		}
	}
	err = removeRegistration(ctx, tenants, store, sess, fence)
	var holds *iam.SelfRegistrationTenantHoldsDataError
	if errors.As(err, &holds) {
		return &SelfRegistrationTenantInUseError{TenantID: tenantID}
	}
	return err
}

// reconcileFinishedRegistration clears the record of a registration whose
// registrant the store shows active: the finish activated it and failed
// before clearing the record. The cleanup's own claim is moved to finishing,
// so the clear is fenced like a finish's.
func reconcileFinishedRegistration(ctx context.Context, tenants iam.TenantManager, tenantID, registrationID, holder string) error {
	fence, err := claimRegistration(ctx, tenants, tenantID, registrationID, iam.SelfRegistrationFinishing, holder)
	if err != nil {
		return err
	}
	return finishRegistration(ctx, tenants, &registrationSession{tenantID: tenantID, registrationID: registrationID, claimFence: fence})
}
