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

// Package lease provides lease management for time-limited resources.
package lease

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/metrics"
	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// =============================================================================
// WHERE LEASE STATE LIVES
//
// In the embedded qrdb node, reached through interfaces.KVStore — the single
// storage contract every quicbaas component consumes (pkg/orchestration's
// stores, pkg/iam's backends and the scheduler's storage all sit on it). In
// BaaS mode that interface is satisfied by pkg/server's qrdb-SDK-backed store,
// so a lease is durable, replicated and barrier-encrypted at rest for free; in
// a unit test it is satisfied by kvstore.NewMemory(), which is qrdb's own
// in-memory engine through the SDK re-export.
//
// It is deliberately NOT pkg/storage.Storage. That interface describes a LOCAL
// engine — batches, snapshots, bidirectional iterators — and BaaS mode has no
// instance of one to hand a lease manager (pkg/server/lifecycle.go said so
// explicitly, which is why nothing ever constructed this type in production).
// Depending on the six-verb KV instead is what makes the wiring possible at
// all, and it costs nothing: a lease manager only ever does point reads, point
// writes and one prefix scan.
// =============================================================================

// LeaseManager manages the lifecycle of leases for dynamic secrets and credentials.
// It handles creation, renewal, revocation, and automatic expiration of leases.
type LeaseManager interface {
	// CreateLease creates a new lease for the specified path with the given TTL.
	CreateLease(ctx context.Context, path string, ttl time.Duration, opts *LeaseOptions) (*Lease, error)

	// RenewLease extends the expiration time of an existing lease.
	RenewLease(ctx context.Context, leaseID string, increment time.Duration) (*Lease, error)

	// GetLease retrieves a lease by its ID, whatever state it is in. Use
	// Validate to ask whether the grant behind it is still good.
	GetLease(ctx context.Context, leaseID string) (*Lease, error)

	// Validate returns the lease only while it is ACTIVE, and otherwise
	// reports exactly why it is not: LeaseNotFoundError, LeaseRevokedError or
	// LeaseExpiredError. It is the enforcement point every authorization
	// decision made on a lease ID must route through.
	Validate(ctx context.Context, leaseID string) (*Lease, error)

	// RevokeLease revokes a lease, making it immediately invalid. Revoking a
	// lease that is already revoked, or that no longer exists, is a no-op so a
	// retrying caller converges.
	RevokeLease(ctx context.Context, leaseID string) error

	// RevokePrefix revokes all leases matching the specified path prefix.
	RevokePrefix(ctx context.Context, prefix string) (int, error)

	// ListLeases returns all leases matching the specified path prefix,
	// including revoked tombstones that have not yet been purged.
	ListLeases(ctx context.Context, prefix string) ([]*Lease, error)

	// ReapExpired revokes every lease whose TTL has elapsed and purges every
	// tombstone older than the retention window, reporting how many of each.
	ReapExpired(ctx context.Context) (revoked int, purged int, err error)

	// StartExpirationLoop starts a background goroutine that periodically
	// calls ReapExpired.
	StartExpirationLoop(ctx context.Context) error

	// Close gracefully shuts down the lease manager and stops the expiration loop.
	Close() error
}

const (
	// LeasePrefix is the storage key prefix for all leases.
	LeasePrefix = "/_leases/"

	// DefaultExpirationCheckInterval is how often to check for expired leases.
	DefaultExpirationCheckInterval = 10 * time.Second

	// MinLeaseTTL is the minimum allowed lease TTL.
	MinLeaseTTL = 1 * time.Second

	// MaxLeaseTTL is the maximum allowed lease TTL.
	MaxLeaseTTL = 365 * 24 * time.Hour

	// DefaultTombstoneRetention is how long a revoked lease's record is kept
	// before it is purged.
	//
	// It is not zero because a tombstone is the evidence: an operator asking
	// "was this credential still leased when it was used?" gets "revoked at
	// 14:02" rather than "no such lease", and a caller presenting a revoked
	// lease is refused with a reason instead of a shrug. It is not unbounded
	// because every tombstone is a durable key; a day outlives any session the
	// platform runs and bounds the keyspace.
	DefaultTombstoneRetention = 24 * time.Hour
)

// Manager is the concrete implementation of LeaseManager.
type Manager struct {
	store              interfaces.KVStore
	logger             interfaces.Logger
	metrics            *leaseMetrics
	checkInterval      time.Duration
	tombstoneRetention time.Duration

	// Expiration loop control
	expirationCtx     context.Context
	expirationCancel  context.CancelFunc
	expirationRunning bool

	// State management
	mu        sync.RWMutex
	closed    bool
	closeOnce sync.Once

	// expireHook, guarded by mu, runs for each expired lease before the
	// reaper revokes it.
	expireHook ExpireHook

	// leaseMu serializes every read-modify-write of a stored lease (renew,
	// revoke, the reaper's expiry claim) within this process: the in-process
	// fast path. Across nodes, which share the store but not leaseMu, each
	// write is a compare-and-swap from the bytes it loaded (casStore; a store
	// without one is refused), so a write that lost a race to another node
	// fails and is re-decided rather than overwriting it. The reaper's claim
	// is durable (Lease.ExpiryClaimedAt), so another node's renewal sees it.
	leaseMu sync.Mutex
	// reapClaims, guarded by leaseMu, maps a lease ID to the claim the reaper
	// wrote when it claimed the lease's expiry. A claimed lease cannot be
	// renewed, and the reaper destroys it only while the stored lease still
	// holds that claim.
	reapClaims map[string]reapClaim
}

// reapClaim is the reaper's record of an expiry claim it wrote: the claimed
// lease's version and the exact bytes it stored, the expected value of the
// compare-and-swap that revokes it or takes the claim back off.
type reapClaim struct {
	version leaseVersion
	raw     []byte
}

// casStore is the compare-and-swap a lease store may offer (*kvstore.Store
// does). A nil expected means "absent"; a swap reports false when the stored
// value no longer equals expected.
type casStore interface {
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
}

// leaseWriteAttempts bounds how often RenewLease and revokeLocked reload and
// re-decide after losing a compare-and-swap to another node.
const leaseWriteAttempts = 8

// leaseVersion identifies one written state of a lease. Every renewal moves
// ExpiresAt and RenewCount and every revocation sets RevokedAt, so two reads
// with equal versions saw the same lease.
type leaseVersion struct {
	expiresAt  int64 // UnixNano: comparable across JSON round trips
	renewCount int
	revoked    bool
	claimedAt  int64 // UnixNano of ExpiryClaimedAt, 0 when unclaimed
}

func versionOf(l *Lease) leaseVersion {
	v := leaseVersion{expiresAt: l.ExpiresAt.UnixNano(), renewCount: l.RenewCount, revoked: l.RevokedAt != nil}
	if l.ExpiryClaimedAt != nil {
		v.claimedAt = l.ExpiryClaimedAt.UnixNano()
	}
	return v
}

// claimExpiry claims the expiry of the lease the reaper observed in its
// snapshot. It succeeds only if the stored lease still carries the observed
// version and is still expired and unrevoked: a lease renewed or revoked
// after the snapshot is left alone. The caller must releaseExpiryClaim.
func (m *Manager) claimExpiry(ctx context.Context, op string, observed *Lease) (bool, error) {
	m.leaseMu.Lock()
	defer m.leaseMu.Unlock()

	if _, held := m.reapClaims[observed.LeaseID]; held {
		return false, nil
	}
	current, raw, err := m.loadLeaseRaw(ctx, op, observed.LeaseID)
	if err != nil {
		if IsLeaseNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if current.RevokedAt != nil || current.State() != LeaseStateExpired ||
		versionOf(current) != versionOf(observed) {
		return false, nil
	}
	// Claimed by a reaper elsewhere: leave it, unless that claim is so old
	// its node is presumed gone and the lease would otherwise never be reaped.
	if current.ExpiryClaimedAt != nil && time.Since(*current.ExpiryClaimedAt) < expiryClaimStaleAfter {
		return false, nil
	}

	now := time.Now()
	current.ExpiryClaimedAt = &now
	if current.ExpiryObservedAt == nil {
		current.ExpiryObservedAt = &now
	}
	next, swapped, err := m.writeLease(ctx, op, raw, current)
	if err != nil || !swapped {
		// Lost the swap: renewed, revoked or claimed on another node.
		return false, err
	}
	if m.reapClaims == nil {
		m.reapClaims = make(map[string]reapClaim)
	}
	m.reapClaims[observed.LeaseID] = reapClaim{version: versionOf(current), raw: next}
	return true, nil
}

// expiryClaimStaleAfter is how long another node's expiry claim stands before
// a reaper may take it over: the claiming node is presumed gone.
const expiryClaimStaleAfter = 5 * time.Minute

// unclaimExpiry takes the reaper's durable claim back off the stored lease,
// through a compare-and-swap from the claimed bytes, so a lease whose expire
// hook failed can be reaped again. The lease's ExpiryObservedAt stays: the
// lease remains expired on every node, so no node can renew it, however its
// clock reads ExpiresAt.
func (m *Manager) unclaimExpiry(ctx context.Context, op, leaseID string) error {
	m.leaseMu.Lock()
	defer m.leaseMu.Unlock()

	claim, ok := m.reapClaims[leaseID]
	if !ok {
		return nil
	}
	current, raw, err := m.loadLeaseRaw(ctx, op, leaseID)
	if err != nil {
		if IsLeaseNotFound(err) {
			return nil
		}
		return err
	}
	if versionOf(current) != claim.version {
		return nil
	}
	current.ExpiryClaimedAt = nil
	_, _, err = m.writeLease(ctx, op, raw, current)
	return err
}

// releaseExpiryClaim drops the reaper's claim on a lease.
func (m *Manager) releaseExpiryClaim(leaseID string) {
	m.leaseMu.Lock()
	delete(m.reapClaims, leaseID)
	m.leaseMu.Unlock()
}

// revokeClaimed destroys a lease whose expiry the reaper claimed, re-checking
// under leaseMu that the stored lease still carries the claimed version and
// is still expired. It reports whether the lease was revoked.
func (m *Manager) revokeClaimed(ctx context.Context, op, leaseID string) (bool, error) {
	m.leaseMu.Lock()
	defer m.leaseMu.Unlock()

	claim, ok := m.reapClaims[leaseID]
	if !ok {
		return false, nil
	}
	current, err := m.loadLease(ctx, op, leaseID)
	if err != nil {
		if IsLeaseNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if versionOf(current) != claim.version || current.State() != LeaseStateExpired {
		return false, nil
	}
	// The version matched, so raw is the claimed state; the swap expects the
	// exact bytes the claim wrote, and loses to any write since.
	now := time.Now()
	current.RevokedAt = &now
	_, swapped, err := m.writeLease(ctx, op, claim.raw, current)
	if err != nil {
		m.metrics.leasesRevoked.With("error").Inc()
		return false, err
	}
	if !swapped {
		return false, nil
	}
	m.noteRevoked(leaseID, "expired")
	return true, nil
}

// reapExpiredLease reaps one lease the reaper's snapshot saw expired: it
// claims the expiry against the observed version, runs the expire hook, and
// destroys the lease only if it is still the claimed, expired version. It
// reports whether the lease was revoked.
func (m *Manager) reapExpiredLease(ctx context.Context, observed *Lease) bool {
	const op = "Manager.ReapExpired"
	fields := func(err error) map[string]interface{} {
		return map[string]interface{}{"lease_id": observed.LeaseID, "error": err}
	}

	claimed, err := m.claimExpiry(ctx, op, observed)
	if err != nil {
		m.logger.WithFields(fields(err)).Warn("Failed to claim expired lease")
		return false
	}
	if !claimed {
		// Renewed, revoked or removed after the snapshot.
		return false
	}
	defer m.releaseExpiryClaim(observed.LeaseID)

	m.mu.RLock()
	hook := m.expireHook
	m.mu.RUnlock()
	if hook != nil {
		if err := hook(ctx, observed); err != nil {
			m.logger.WithFields(fields(err)).Warn("Expire hook failed; lease kept for retry")
			if uerr := m.unclaimExpiry(ctx, op, observed.LeaseID); uerr != nil {
				m.logger.WithFields(fields(uerr)).Warn("Failed to release expiry claim")
			}
			return false
		}
	}

	revoked, err := m.revokeClaimed(ctx, op, observed.LeaseID)
	if err != nil {
		m.logger.WithFields(fields(err)).Warn("Failed to revoke expired lease")
		return false
	}
	return revoked
}

// ExpireHook runs for each expired lease before the reaper revokes it. It
// tears down what the lease governed. An error leaves the lease active, so
// the next pass retries it; a nil error lets the revoke proceed.
type ExpireHook func(ctx context.Context, l *Lease) error

// SetExpireHook sets the hook ReapExpired runs for each expired lease before
// revoking it. A nil hook clears it.
func (m *Manager) SetExpireHook(hook ExpireHook) {
	m.mu.Lock()
	m.expireHook = hook
	m.mu.Unlock()
}

// Compile-time interface satisfaction check.
var _ LeaseManager = (*Manager)(nil)

// leaseMetrics tracks lease operations.
type leaseMetrics struct {
	leasesCreated     *metrics.CounterVec
	leasesRenewed     *metrics.CounterVec
	leasesRevoked     *metrics.CounterVec
	leasesExpired     *metrics.Counter
	activeLeasesCount *metrics.Gauge
	leaseOpDuration   *metrics.HistogramVec
}

// ManagerConfig contains configuration for the lease manager.
type ManagerConfig struct {
	// Store is the durable key-value store lease state is persisted in. In
	// BaaS mode this is the embedded qrdb node's KV; in tests it is
	// kvstore.NewMemory().
	Store interfaces.KVStore

	// Logger for operation logging.
	Logger interfaces.Logger

	// ExpirationCheckInterval is how often to check for expired leases.
	// Defaults to DefaultExpirationCheckInterval.
	ExpirationCheckInterval time.Duration

	// TombstoneRetention is how long a revoked lease record is kept before it
	// is purged. Defaults to DefaultTombstoneRetention.
	TombstoneRetention time.Duration
}

// NewManager creates a new lease manager implementation.
func NewManager(config *ManagerConfig) (*Manager, error) {
	if config == nil {
		return nil, errors.InvalidInput("lease.NewManager", "config cannot be nil")
	}

	if config.Store == nil {
		return nil, errors.InvalidInput("lease.NewManager", "store cannot be nil")
	}

	if config.Logger == nil {
		return nil, errors.InvalidInput("lease.NewManager", "logger cannot be nil")
	}

	// Renewal, revocation and the expiry claim are all compare-and-swaps,
	// so a store without one could issue grants it can never revoke or reap.
	if _, ok := config.Store.(casStore); !ok {
		return nil, errors.InvalidInput("lease.NewManager", "store offers no compare-and-swap")
	}

	checkInterval := config.ExpirationCheckInterval
	if checkInterval <= 0 {
		checkInterval = DefaultExpirationCheckInterval
	}

	retention := config.TombstoneRetention
	if retention <= 0 {
		retention = DefaultTombstoneRetention
	}

	m := &Manager{
		store:              config.Store,
		logger:             config.Logger.WithField("component", "lease_manager"),
		checkInterval:      checkInterval,
		tombstoneRetention: retention,
	}

	m.initMetrics()

	m.logger.Info("Lease manager initialized")

	return m, nil
}

// initMetrics initializes Prometheus metrics for lease operations.
func (m *Manager) initMetrics() {
	m.metrics = &leaseMetrics{
		leasesCreated: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "lease",
			Name:      "leases_created_total",
			Help:      "Total number of leases created",
		}, []string{"status"}),

		leasesRenewed: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "lease",
			Name:      "leases_renewed_total",
			Help:      "Total number of lease renewals",
		}, []string{"status"}),

		leasesRevoked: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "lease",
			Name:      "leases_revoked_total",
			Help:      "Total number of leases revoked",
		}, []string{"type"}),

		leasesExpired: metrics.NewCounter(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "lease",
			Name:      "leases_expired_total",
			Help:      "Total number of leases expired",
		}),

		activeLeasesCount: metrics.NewGauge(metrics.GaugeOpts{
			Namespace: "quicbaas",
			Subsystem: "lease",
			Name:      "active_leases",
			Help:      "Current number of active leases",
		}),

		leaseOpDuration: metrics.NewHistogramVec(metrics.HistogramOpts{
			Namespace: "quicbaas",
			Subsystem: "lease",
			Name:      "operation_duration_seconds",
			Help:      "Duration of lease operations",
			Buckets:   []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1},
		}, []string{"operation"}),
	}
}

// CreateLease creates a new lease for the specified path with the given TTL.
func (m *Manager) CreateLease(ctx context.Context, path string, ttl time.Duration, opts *LeaseOptions) (*Lease, error) {
	start := time.Now()
	defer func() {
		m.metrics.leaseOpDuration.With("create").Observe(time.Since(start).Seconds())
	}()

	if err := m.operable("Manager.CreateLease"); err != nil {
		return nil, err
	}

	if path == "" {
		m.metrics.leasesCreated.With("error").Inc()
		return nil, errors.InvalidInput("Manager.CreateLease", "path cannot be empty")
	}

	if ttl < MinLeaseTTL {
		m.metrics.leasesCreated.With("error").Inc()
		return nil, errors.Newf(errors.ErrInvalidInput, "Manager.CreateLease", "TTL must be at least %v", MinLeaseTTL)
	}

	if ttl > MaxLeaseTTL {
		m.metrics.leasesCreated.With("error").Inc()
		return nil, errors.Newf(errors.ErrInvalidInput, "Manager.CreateLease", "TTL cannot exceed %v", MaxLeaseTTL)
	}

	if err := contextErr(ctx, "Manager.CreateLease"); err != nil {
		m.metrics.leasesCreated.With("error").Inc()
		return nil, err
	}

	if opts == nil {
		opts = DefaultLeaseOptions()
	}

	leaseID, err := generateLeaseID()
	if err != nil {
		m.metrics.leasesCreated.With("error").Inc()
		return nil, errors.Wrapf(err, errors.ErrInternal, "Manager.CreateLease", "failed to generate lease ID")
	}

	now := time.Now()
	lease := &Lease{
		LeaseID:     leaseID,
		SecretPath:  path,
		IssuedAt:    now,
		ExpiresAt:   now.Add(ttl),
		TTL:         ttl,
		RenewCount:  0,
		MaxRenewals: opts.MaxRenewals,
		Renewable:   opts.Renewable,
		MaxTTL:      opts.MaxTTL,
		Metadata:    opts.Metadata,
	}
	if opts.MaxTTL > 0 && ttl > opts.MaxTTL {
		// A first grant longer than the max TTL is clamped like a renewal.
		lease.ExpiresAt = now.Add(opts.MaxTTL)
		lease.TTL = opts.MaxTTL
	}

	// A grant is issued only on a store that can later renew, revoke and
	// reap it, and that is asked of the store the lease is written to, the
	// caller's tenant's: a compare-and-swap against the new lease's key,
	// which holds nothing yet, swaps nothing on a capable store and is an
	// error on one that cannot arbitrate.
	if err := m.probeCompareAndSwap(ctx, "Manager.CreateLease", leaseID); err != nil {
		m.metrics.leasesCreated.With("error").Inc()
		return nil, err
	}

	if err := m.storeLease(ctx, "Manager.CreateLease", lease); err != nil {
		m.metrics.leasesCreated.With("error").Inc()
		return nil, err
	}

	m.metrics.leasesCreated.With("success").Inc()
	m.metrics.activeLeasesCount.Inc()

	// THE LEASE ID, THE PATH AND THE TTL ARE NOT SECRETS. The material a lease
	// grants access to is never in scope here — a Manager never sees it — so no
	// log line this package writes can carry credential content.
	m.logger.WithFields(map[string]interface{}{
		"lease_id": leaseID,
		"path":     path,
		"ttl":      ttl.String(),
	}).Info("Lease created")

	return lease, nil
}

// RenewLease extends the expiration time of an existing lease.
func (m *Manager) RenewLease(ctx context.Context, leaseID string, increment time.Duration) (*Lease, error) {
	start := time.Now()
	defer func() {
		m.metrics.leaseOpDuration.With("renew").Observe(time.Since(start).Seconds())
	}()

	if err := m.operable("Manager.RenewLease"); err != nil {
		return nil, err
	}

	if leaseID == "" {
		m.metrics.leasesRenewed.With("error").Inc()
		return nil, errors.InvalidInput("Manager.RenewLease", "lease ID cannot be empty")
	}

	if err := contextErr(ctx, "Manager.RenewLease"); err != nil {
		m.metrics.leasesRenewed.With("error").Inc()
		return nil, err
	}

	// The load, the checks and the store run under leaseMu, so a renewal
	// cannot interleave with this process's reaper. Across nodes the store is
	// a compare-and-swap from the loaded bytes: a renewal that lost to another
	// node's write (a durable expiry claim, a revocation, a renewal) reloads
	// and re-runs its checks.
	m.leaseMu.Lock()
	defer m.leaseMu.Unlock()

	for attempt := 0; attempt < leaseWriteAttempts; attempt++ {
		lease, raw, err := m.loadLeaseRaw(ctx, "Manager.RenewLease", leaseID)
		if err != nil {
			m.metrics.leasesRenewed.With("error").Inc()
			return nil, err
		}

		// A reaper, here or on another node, has claimed this lease's
		// expiry: it is being destroyed, and a renewal must not resurrect it.
		_, claimed := m.reapClaims[leaseID]
		if (claimed || lease.ExpiryClaimedAt != nil || lease.ExpiryObservedAt != nil) && lease.RevokedAt == nil {
			m.metrics.leasesRenewed.With("error").Inc()
			return nil, NewLeaseExpiredError("Manager.RenewLease", leaseID, lease.ExpiresAt)
		}

		// A RENEWAL IS AN AUTHORIZATION DECISION, so it answers in the same
		// vocabulary Validate does rather than with one undifferentiated
		// refusal: a caller must be able to tell "revoked, stop asking" from
		// "expired, ask for a new grant" from "this grant was never renewable".
		if lease.RevokedAt != nil {
			m.metrics.leasesRenewed.With("error").Inc()
			return nil, NewLeaseRevokedError("Manager.RenewLease", leaseID, *lease.RevokedAt)
		}
		if lease.State() == LeaseStateExpired {
			m.metrics.leasesRenewed.With("error").Inc()
			return nil, NewLeaseExpiredError("Manager.RenewLease", leaseID, lease.ExpiresAt)
		}
		if !lease.CanRenew() {
			m.metrics.leasesRenewed.With("error").Inc()
			return nil, errors.Newf(errors.ErrNotAllowed, "Manager.RenewLease",
				"lease cannot be renewed (renewable: %v, renew_count: %d/%d)",
				lease.Renewable, lease.RenewCount, lease.MaxRenewals)
		}

		// Use original TTL if increment is 0
		step := increment
		if step == 0 {
			step = lease.TTL
		}

		next := time.Now().Add(step)
		if lease.MaxTTL > 0 {
			// The renewal is clamped to the max TTL the grant was issued
			// with, on every attempt of this loop.
			if limit := lease.IssuedAt.Add(lease.MaxTTL); next.After(limit) {
				next = limit
			}
		}
		lease.ExpiresAt = next
		lease.RenewCount++

		_, swapped, err := m.writeLease(ctx, "Manager.RenewLease", raw, lease)
		if err != nil {
			m.metrics.leasesRenewed.With("error").Inc()
			return nil, err
		}
		if !swapped {
			// Another node wrote the lease since the load: re-decide.
			continue
		}

		m.metrics.leasesRenewed.With("success").Inc()

		m.logger.WithFields(map[string]interface{}{
			"lease_id":    leaseID,
			"renew_count": lease.RenewCount,
			"expires_at":  lease.ExpiresAt,
		}).Info("Lease renewed")

		return lease, nil
	}
	m.metrics.leasesRenewed.With("error").Inc()
	return nil, errors.Newf(errors.ErrConflict, "Manager.RenewLease",
		"lease %s changed on another node during renewal; retry", leaseID)
}

// GetLease retrieves a lease by its ID, in whatever state it is in.
//
// It is the OBSERVABILITY verb: a revoked or expired lease is returned rather
// than refused, so an operator can read what became of it. Nothing may
// authorize on this result — see Validate.
func (m *Manager) GetLease(ctx context.Context, leaseID string) (*Lease, error) {
	start := time.Now()
	defer func() {
		m.metrics.leaseOpDuration.With("get").Observe(time.Since(start).Seconds())
	}()

	if err := m.operable("Manager.GetLease"); err != nil {
		return nil, err
	}

	if leaseID == "" {
		return nil, errors.InvalidInput("Manager.GetLease", "lease ID cannot be empty")
	}

	if err := contextErr(ctx, "Manager.GetLease"); err != nil {
		return nil, err
	}

	return m.loadLease(ctx, "Manager.GetLease", leaseID)
}

// Validate returns the lease only while it is ACTIVE.
//
// THIS IS THE ENFORCEMENT POINT. A revoked lease is refused from its tombstone
// and an expired one from its own ExpiresAt — neither answer waits for the
// expiration loop, so a TTL is a rule rather than a note. Every caller that
// makes an access decision on a lease ID calls this and nothing else.
func (m *Manager) Validate(ctx context.Context, leaseID string) (*Lease, error) {
	start := time.Now()
	defer func() {
		m.metrics.leaseOpDuration.With("validate").Observe(time.Since(start).Seconds())
	}()

	if err := m.operable("Manager.Validate"); err != nil {
		return nil, err
	}

	if leaseID == "" {
		return nil, errors.InvalidInput("Manager.Validate", "lease ID cannot be empty")
	}

	if err := contextErr(ctx, "Manager.Validate"); err != nil {
		return nil, err
	}

	lease, err := m.loadLease(ctx, "Manager.Validate", leaseID)
	if err != nil {
		return nil, err
	}

	switch lease.State() {
	case LeaseStateRevoked:
		return nil, NewLeaseRevokedError("Manager.Validate", leaseID, *lease.RevokedAt)
	case LeaseStateExpired:
		return nil, NewLeaseExpiredError("Manager.Validate", leaseID, lease.ExpiresAt)
	default:
		return lease, nil
	}
}

// RevokeLease revokes a lease, making it immediately invalid.
//
// THE RECORD IS TOMBSTONED, NOT DELETED. Deleting it made LeaseStateRevoked
// unreachable in production — a revoked lease was indistinguishable from one
// that never existed — and left nothing to audit. The tombstone is what lets
// Validate refuse with a reason; ReapExpired purges it once the retention
// window has passed.
//
// Idempotent in both directions: revoking an already-revoked lease keeps the
// original revocation time, and revoking a lease that is gone succeeds with
// nothing to do. A session conclusion that retries therefore converges instead
// of failing on its second attempt.
func (m *Manager) RevokeLease(ctx context.Context, leaseID string) error {
	start := time.Now()
	defer func() {
		m.metrics.leaseOpDuration.With("revoke").Observe(time.Since(start).Seconds())
	}()

	if err := m.operable("Manager.RevokeLease"); err != nil {
		return err
	}

	if leaseID == "" {
		return errors.InvalidInput("Manager.RevokeLease", "lease ID cannot be empty")
	}

	if err := contextErr(ctx, "Manager.RevokeLease"); err != nil {
		return err
	}

	return m.revoke(ctx, "Manager.RevokeLease", leaseID, "manual")
}

// revoke is the shared tombstone write behind RevokeLease, RevokePrefix and
// the expiration reaper, which differ only in what they call the revocation.
func (m *Manager) revoke(ctx context.Context, op, leaseID, kind string) error {
	m.leaseMu.Lock()
	defer m.leaseMu.Unlock()
	return m.revokeLocked(ctx, op, leaseID, kind)
}

// revokeLocked is revoke with leaseMu already held.
func (m *Manager) revokeLocked(ctx context.Context, op, leaseID, kind string) error {
	for attempt := 0; attempt < leaseWriteAttempts; attempt++ {
		lease, raw, err := m.loadLeaseRaw(ctx, op, leaseID)
		if err != nil {
			if IsLeaseNotFound(err) {
				// Nothing left to take away. A conclusion retried after the
				// tombstone was purged must not be told the revocation failed.
				return nil
			}
			m.metrics.leasesRevoked.With("error").Inc()
			return err
		}

		if lease.RevokedAt != nil {
			return nil
		}

		now := time.Now()
		lease.RevokedAt = &now

		_, swapped, err := m.writeLease(ctx, op, raw, lease)
		if err != nil {
			m.metrics.leasesRevoked.With("error").Inc()
			return err
		}
		if !swapped {
			// Another node wrote the lease since the load: re-decide.
			continue
		}

		m.noteRevoked(leaseID, kind)
		return nil
	}
	m.metrics.leasesRevoked.With("error").Inc()
	return errors.Newf(errors.ErrConflict, op,
		"lease %s changed on another node during revocation; retry", leaseID)
}

// noteRevoked records a revocation this manager wrote.
func (m *Manager) noteRevoked(leaseID, kind string) {
	m.metrics.leasesRevoked.With(kind).Inc()
	m.metrics.activeLeasesCount.Dec()

	m.logger.WithFields(map[string]interface{}{
		"lease_id": leaseID,
		"kind":     kind,
	}).Info("Lease revoked")
}

// RevokePrefix revokes all leases matching the specified path prefix.
func (m *Manager) RevokePrefix(ctx context.Context, prefix string) (int, error) {
	start := time.Now()
	defer func() {
		m.metrics.leaseOpDuration.With("revoke_prefix").Observe(time.Since(start).Seconds())
	}()

	if err := m.operable("Manager.RevokePrefix"); err != nil {
		return 0, err
	}

	if err := contextErr(ctx, "Manager.RevokePrefix"); err != nil {
		return 0, err
	}

	leases, err := m.ListLeases(ctx, prefix)
	if err != nil {
		return 0, err
	}

	revokedCount := 0
	for _, lease := range leases {
		if lease.RevokedAt != nil {
			continue
		}
		if err := m.revoke(ctx, "Manager.RevokePrefix", lease.LeaseID, "prefix"); err != nil {
			m.logger.WithFields(map[string]interface{}{
				"lease_id": lease.LeaseID,
				"error":    err,
			}).Warn("Failed to revoke lease")
			continue
		}
		revokedCount++
	}

	m.logger.WithFields(map[string]interface{}{
		"prefix":  prefix,
		"revoked": revokedCount,
	}).Info("Leases revoked by prefix")

	return revokedCount, nil
}

// ListLeases returns all leases matching the specified path prefix.
func (m *Manager) ListLeases(ctx context.Context, prefix string) ([]*Lease, error) {
	start := time.Now()
	defer func() {
		m.metrics.leaseOpDuration.With("list").Observe(time.Since(start).Seconds())
	}()

	if err := m.operable("Manager.ListLeases"); err != nil {
		return nil, err
	}

	if err := contextErr(ctx, "Manager.ListLeases"); err != nil {
		return nil, err
	}

	leases := make([]*Lease, 0)
	scanErr := m.store.Scan(ctx, LeasePrefix, func(key string, value []byte) error {
		lease := &Lease{}
		if err := json.Unmarshal(value, lease); err != nil {
			// One undecodable record must not hide every other lease from a
			// listing an operator is reading to decide what to revoke.
			m.logger.WithFields(map[string]interface{}{
				"key":   key,
				"error": err,
			}).Warn("Failed to unmarshal lease")
			return nil
		}
		if prefix != "" && !strings.HasPrefix(lease.SecretPath, prefix) {
			return nil
		}
		leases = append(leases, lease)
		return nil
	})
	if scanErr != nil {
		return nil, NewLeaseStoreError("Manager.ListLeases", "scan", "", scanErr)
	}

	return leases, nil
}

// ReapExpired revokes every lease whose TTL has elapsed and purges every
// tombstone past the retention window.
//
// It is exported and synchronous so the sweep is TESTABLE AS A FUNCTION rather
// than as a race against a ticker: a test drives one pass and asserts the
// outcome, with no sleeping and no timing assumption. StartExpirationLoop is a
// ticker around this and nothing else.
func (m *Manager) ReapExpired(ctx context.Context) (int, int, error) {
	start := time.Now()
	defer func() {
		m.metrics.leaseOpDuration.With("reap").Observe(time.Since(start).Seconds())
	}()

	if err := m.operable("Manager.ReapExpired"); err != nil {
		return 0, 0, err
	}

	leases, err := m.ListLeases(ctx, "")
	if err != nil {
		return 0, 0, err
	}

	now := time.Now()
	revoked, purged := 0, 0

	for _, lease := range leases {
		if lease.RevokedAt != nil {
			if now.Sub(*lease.RevokedAt) < m.tombstoneRetention {
				continue
			}
			if err := m.purgeLease(ctx, "Manager.ReapExpired", lease.LeaseID); err != nil {
				m.logger.WithFields(map[string]interface{}{
					"lease_id": lease.LeaseID,
					"error":    err,
				}).Warn("Failed to purge revoked lease")
				continue
			}
			purged++
			continue
		}

		if lease.State() != LeaseStateExpired {
			continue
		}
		if m.reapExpiredLease(ctx, lease) {
			revoked++
			m.metrics.leasesExpired.Inc()
		}
	}

	if revoked > 0 || purged > 0 {
		m.logger.WithFields(map[string]interface{}{
			"revoked": revoked,
			"purged":  purged,
		}).Info("Expired leases reaped")
	}

	return revoked, purged, nil
}

// StartExpirationLoop starts a background goroutine that periodically reaps.
func (m *Manager) StartExpirationLoop(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return errors.Unavailable("Manager.StartExpirationLoop", "manager is closed")
	}

	if m.expirationRunning {
		return errors.New(errors.ErrAlreadyExists, "Manager.StartExpirationLoop", "expiration loop is already running")
	}

	m.expirationCtx, m.expirationCancel = context.WithCancel(ctx) // #nosec G118 -- expirationCancel stored in Manager, called in Close()
	m.expirationRunning = true

	go m.expirationLoop(m.expirationCtx, m.checkInterval)

	m.logger.Info("Expiration loop started")

	return nil
}

// expirationLoop periodically reaps expired leases and aged-out tombstones.
func (m *Manager) expirationLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if _, _, err := m.ReapExpired(ctx); err != nil {
				m.logger.WithError(err).Warn("Lease expiration pass failed")
			}

		case <-ctx.Done():
			m.logger.Info("Expiration loop stopped")
			return
		}
	}
}

// Close gracefully shuts down the lease manager.
func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		cancel := m.expirationCancel
		m.mu.Unlock()

		if cancel != nil {
			cancel()
		}

		m.logger.Info("Lease manager closed")
	})

	return nil
}

// operable reports whether the manager may still serve requests.
func (m *Manager) operable(op string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return errors.Unavailable(op, "manager is closed")
	}
	return nil
}

// contextErr converts a cancelled or expired context into the coded timeout
// error every verb reports.
func contextErr(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return &errors.QBError{Code: errors.ErrTimeout, Op: op, Err: err}
	}
	return nil
}

// leaseKey renders the store key one lease is persisted under.
func leaseKey(leaseID string) string {
	return LeasePrefix + leaseID
}

// storeLease persists a lease.
func (m *Manager) storeLease(ctx context.Context, op string, lease *Lease) error {
	data, err := json.Marshal(lease)
	if err != nil {
		return errors.Wrapf(err, errors.ErrInternal, op, "failed to marshal lease")
	}

	if err := m.store.Put(ctx, leaseKey(lease.LeaseID), data); err != nil {
		return NewLeaseStoreError(op, "put", lease.LeaseID, err)
	}

	return nil
}

// loadLease retrieves a lease record, reporting a typed not-found for an absent
// one so callers can branch on the distinction.
func (m *Manager) loadLease(ctx context.Context, op, leaseID string) (*Lease, error) {
	lease, _, err := m.loadLeaseRaw(ctx, op, leaseID)
	return lease, err
}

// loadLeaseRaw is loadLease that also returns the stored bytes, the expected
// value of a later compare-and-swap.
func (m *Manager) loadLeaseRaw(ctx context.Context, op, leaseID string) (*Lease, []byte, error) {
	data, err := m.store.Get(ctx, leaseKey(leaseID))
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, nil, NewLeaseNotFoundError(op, leaseID)
		}
		return nil, nil, NewLeaseStoreError(op, "get", leaseID, err)
	}
	if len(data) == 0 {
		return nil, nil, NewLeaseNotFoundError(op, leaseID)
	}

	lease := &Lease{}
	if err := json.Unmarshal(data, lease); err != nil {
		return nil, nil, NewLeaseCorruptError(op, leaseID, err)
	}

	return lease, data, nil
}

// writeLease writes next over a stored lease the caller loaded as
// expectedRaw, always through swapLease's compare-and-swap, and reports
// false if another node wrote the lease since the load. A store without a
// compare-and-swap is refused: there is no unguarded Put fallback, since
// leaseMu serializes writes only within this process. It returns the bytes
// written.
func (m *Manager) writeLease(ctx context.Context, op string, expectedRaw []byte, next *Lease) ([]byte, bool, error) {
	return m.swapLease(ctx, op, expectedRaw, next)
}

// swapLease replaces the stored lease with next only while the store still
// holds expectedRaw, and reports whether it did. It returns the bytes written.
func (m *Manager) swapLease(ctx context.Context, op string, expectedRaw []byte, next *Lease) ([]byte, bool, error) {
	cas, ok := m.store.(casStore)
	if !ok {
		return nil, false, errors.Newf(errors.ErrInternal, op, "lease store offers no compare-and-swap")
	}
	data, err := json.Marshal(next)
	if err != nil {
		return nil, false, errors.Wrapf(err, errors.ErrInternal, op, "failed to marshal lease")
	}
	swapped, err := cas.CompareAndSwap(ctx, leaseKey(next.LeaseID), expectedRaw, data)
	if err != nil {
		return nil, false, NewLeaseStoreError(op, "compare-and-swap", next.LeaseID, err)
	}
	return data, swapped, nil
}

// probeCompareAndSwap asks the store that would hold leaseID's record for a
// compare-and-swap on its key before the lease is written. The key holds
// nothing, so a capable store swaps nothing; a store that cannot arbitrate,
// such as a tenant store without the capability behind a tenant-routed
// store, answers with an error and the grant is refused.
func (m *Manager) probeCompareAndSwap(ctx context.Context, op, leaseID string) error {
	cas, ok := m.store.(casStore)
	if !ok {
		return errors.Newf(errors.ErrInternal, op, "lease store offers no compare-and-swap")
	}
	probe := []byte("lease-cas-probe")
	if _, err := cas.CompareAndSwap(ctx, leaseKey(leaseID), probe, probe); err != nil {
		return NewLeaseStoreError(op, "compare-and-swap", leaseID, err)
	}
	return nil
}

// purgeLease removes a lease record outright. Only the reaper calls it, and
// only for a tombstone that has outlived the retention window.
func (m *Manager) purgeLease(ctx context.Context, op, leaseID string) error {
	if err := m.store.Delete(ctx, leaseKey(leaseID)); err != nil {
		return NewLeaseStoreError(op, "delete", leaseID, err)
	}
	return nil
}

// generateLeaseID generates a cryptographically secure random lease ID.
func generateLeaseID() (string, error) {
	bytes, err := xkms.Rand(16)
	if err != nil {
		return "", err
	}
	return "lease_" + hex.EncodeToString(bytes), nil
}
