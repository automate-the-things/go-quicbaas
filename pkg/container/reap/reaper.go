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

// Package reap removes the sandbox containers of one daemon that no live
// session of that daemon holds, over any runtime that lists owned containers.
package reap

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// Reaper defaults. The grace period must exceed the longest spawn: the image
// pull, the container start and the stream-json handshake bounds
// (streamJSONInitTimeout + streamJSONDrainTimeout), because a session is
// registered only once its handshake is done.
const (
	// DefaultContainerReapInterval is how often a running daemon reaps.
	DefaultContainerReapInterval = 5 * time.Minute

	// DefaultContainerReapGrace is how old an unheld container must be
	// before it is reaped.
	DefaultContainerReapGrace = 15 * time.Minute
)

// ContainerReaperConfig configures a ContainerReaper.
type ContainerReaperConfig struct {
	// Runtime enumerates and removes containers. Required.
	Runtime container.OwnedContainerLister

	// Owner is the ContainerOwnerLabel value the reaper claims containers
	// by. Required: an unowned reaper could only reap everything.
	Owner string

	// Live reports whether a session ID is held by one of the daemon's
	// backends. Required.
	Live func(sessionID string) bool

	// Grace is how old an unheld container must be before it is reaped.
	// Zero means DefaultContainerReapGrace; negative is refused.
	Grace time.Duration

	// Now is the clock. Nil means time.Now.
	Now func() time.Time

	// Logger receives one audit line per removal. Required: a removal
	// nobody can read about is not audited.
	Logger interfaces.Logger
}

// ContainerReaper removes the sandbox containers of one daemon that no live
// session of that daemon holds. See the package comment.
type ContainerReaper struct {
	runtime container.OwnedContainerLister
	owner   string
	live    func(sessionID string) bool
	grace   time.Duration
	now     func() time.Time
	logger  interfaces.Logger
}

// NewContainerReaper validates cfg and returns a reaper.
func NewContainerReaper(cfg ContainerReaperConfig) (*ContainerReaper, error) {
	owner := strings.TrimSpace(cfg.Owner)
	switch {
	case owner == "":
		return nil, &container.ContainerSweepRefusedError{
			Reason: "the reaper claims containers by owner label and was given no owner; " +
				"an unowned reaper could only reap everything",
		}
	case cfg.Runtime == nil:
		return nil, &container.InputValidationError{Field: "runtime", Message: "cannot be nil"}
	case cfg.Live == nil:
		return nil, &container.InputValidationError{Field: "live", Message: "cannot be nil"}
	case cfg.Logger == nil:
		return nil, &container.InputValidationError{Field: "logger", Message: "cannot be nil"}
	case cfg.Grace < 0:
		return nil, &container.InputValidationError{Field: "grace", Message: "cannot be negative"}
	}
	grace := cfg.Grace
	if grace == 0 {
		grace = DefaultContainerReapGrace
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &ContainerReaper{
		runtime: cfg.Runtime,
		owner:   owner,
		live:    cfg.Live,
		grace:   grace,
		now:     now,
		logger:  cfg.Logger,
	}, nil
}

// Reap removes every owned container no live session holds and that is past
// the grace period, and reports what it removed.
//
// A removal that fails does not stop the pass: every other orphan is still
// removed, and the first failure is returned alongside the report.
func (r *ContainerReaper) Reap(ctx context.Context) (container.ContainerSweep, error) {
	sweep := container.ContainerSweep{Owner: r.owner}
	containers, err := r.runtime.ListOwned(ctx, r.owner)
	if err != nil {
		return sweep, err
	}
	now := r.now()
	var firstErr error
	for _, c := range containers {
		reason, reap := r.verdict(c, now)
		if !reap {
			continue
		}
		if removeErr := r.runtime.Remove(ctx, c.ID); removeErr != nil {
			var notFound *container.ContainerNotFoundError
			if !errors.As(removeErr, &notFound) {
				if firstErr == nil {
					firstErr = &container.ContainerSweepError{Owner: r.owner, ContainerID: c.ID, Cause: removeErr}
				}
				continue
			}
		}
		sweep.Removed = append(sweep.Removed, c.ID)
		sweep.Removals = append(sweep.Removals, container.ContainerRemoval{Container: c, Reason: reason})
		r.logger.Warnf("container reaper: removed %s (name=%s session=%s job=%s tenant=%s age=%s): %s",
			container.TruncateID(c.ID), c.Name, c.SessionID, c.JobID, c.TenantID,
			now.Sub(c.CreatedAt).Round(time.Second), reason)
	}
	return sweep, firstErr
}

// verdict decides one container: the reason it is reaped, or false to keep it.
func (r *ContainerReaper) verdict(c container.OwnedContainer, now time.Time) (string, bool) {
	session := strings.TrimSpace(c.SessionID)
	if session != "" && r.live(session) {
		return "", false
	}
	// An unreadable creation time cannot be proven past the grace period.
	if c.CreatedAt.IsZero() || now.Sub(c.CreatedAt) < r.grace {
		return "", false
	}
	if session == "" {
		return "the container names no session", true
	}
	return "session " + session + " is not held by this daemon", true
}

// Run reaps on every tick until ctx ends. report, when non-nil, receives every
// pass's outcome; it is how the caller logs and how a test observes a pass.
func (r *ContainerReaper) Run(ctx context.Context, ticks <-chan time.Time, report func(container.ContainerSweep, error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			sweep, err := r.Reap(ctx)
			if report != nil {
				report(sweep, err)
			}
		}
	}
}
