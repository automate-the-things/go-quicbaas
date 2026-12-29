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

package reap

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/recordlog"
)

// reaperClock is the fixed "now" every reaper test judges ages against.
var reaperClock = time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)

// fakeOwnedRuntime is an OwnedContainerLister over an in-memory host.
type fakeOwnedRuntime struct {
	mu         sync.Mutex
	containers []container.OwnedContainer
	listErr    error
	// removeErrs fails Remove for the named containers.
	removeErrs map[string]error
	removed    []string
}

func (f *fakeOwnedRuntime) ListOwned(_ context.Context, _ string) ([]container.OwnedContainer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]container.OwnedContainer(nil), f.containers...), nil
}

func (f *fakeOwnedRuntime) Remove(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.removeErrs[id]; err != nil {
		return err
	}
	f.removed = append(f.removed, id)
	return nil
}

func (f *fakeOwnedRuntime) removedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.removed...)
	sort.Strings(out)
	return out
}

func newTestReaper(t *testing.T, rt container.OwnedContainerLister, live ...string) (*ContainerReaper, *recordlog.Logger) {
	t.Helper()
	held := make(map[string]bool, len(live))
	for _, id := range live {
		held[id] = true
	}
	logger := recordlog.New()
	reaper, err := NewContainerReaper(ContainerReaperConfig{
		Runtime: rt,
		Owner:   "/var/lib/quicbaas-agent",
		Live:    func(id string) bool { return held[id] },
		Grace:   15 * time.Minute,
		Now:     func() time.Time { return reaperClock },
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("NewContainerReaper: %v", err)
	}
	return reaper, logger
}

// TestContainerReaper_RemovesOnlyUnheldContainersPastGrace is the reaper's
// whole contract: a container a live session holds is never touched, a young
// container may still be registering, and everything else is an orphan.
func TestContainerReaper_RemovesOnlyUnheldContainersPastGrace(t *testing.T) {
	old := reaperClock.Add(-3 * time.Hour)
	rt := &fakeOwnedRuntime{containers: []container.OwnedContainer{
		{ID: "live", Name: "quicbaas-acp-live", CreatedAt: old, SessionID: "ses-live", JobID: "job-1"},
		{ID: "closed", Name: "quicbaas-acp-closed", CreatedAt: old, SessionID: "ses-closed", JobID: "job-2", TenantID: "acme"},
		{ID: "young", Name: "quicbaas-acp-young", CreatedAt: reaperClock.Add(-time.Minute), SessionID: "ses-registering"},
		{ID: "unlabelled", Name: "quicbaas-acp-legacy", CreatedAt: old},
		{ID: "undated", Name: "quicbaas-acp-undated", SessionID: "ses-gone"},
	}}
	reaper, logger := newTestReaper(t, rt, "ses-live")

	sweep, err := reaper.Reap(t.Context())
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if got := strings.Join(rt.removedIDs(), ","); got != "closed,unlabelled" {
		t.Fatalf("removed %s, want exactly the two unheld containers past grace", got)
	}
	if len(sweep.Removals) != 2 {
		t.Fatalf("audit records = %d, want 2", len(sweep.Removals))
	}
	for _, removal := range sweep.Removals {
		if removal.Reason == "" {
			t.Errorf("removal of %s carries no reason", removal.Container.ID)
		}
	}
	audit := logger.AtLevel("WARN")
	for _, want := range []string{"session=ses-closed", "job=job-2", "tenant=acme", "names no session"} {
		if !strings.Contains(audit, want) {
			t.Errorf("audit log lacks %q:\n%s", want, audit)
		}
	}
}

// TestContainerReaper_KeepsGoingPastARemovalThatFails: one stuck container
// must not shelter every other orphan, and the stuck one is still reported.
func TestContainerReaper_KeepsGoingPastARemovalThatFails(t *testing.T) {
	old := reaperClock.Add(-time.Hour)
	rt := &fakeOwnedRuntime{
		containers: []container.OwnedContainer{
			{ID: "stuck", CreatedAt: old, SessionID: "a"},
			{ID: "gone", CreatedAt: old, SessionID: "b"},
			{ID: "fine", CreatedAt: old, SessionID: "c"},
		},
		removeErrs: map[string]error{
			"stuck": &container.ContainerStopError{ContainerID: "stuck", Cause: errors.New("busy")},
			"gone":  &container.ContainerNotFoundError{ContainerID: "gone"},
		},
	}
	reaper, _ := newTestReaper(t, rt)

	sweep, err := reaper.Reap(t.Context())
	var sweepErr *container.ContainerSweepError
	if !errors.As(err, &sweepErr) || sweepErr.ContainerID != "stuck" {
		t.Fatalf("err = %v, want a container.ContainerSweepError naming the stuck container", err)
	}
	// A container already gone is the outcome asked for.
	got := append([]string(nil), sweep.Removed...)
	sort.Strings(got)
	if strings.Join(got, ",") != "fine,gone" {
		t.Fatalf("removed = %v, want the two that went", got)
	}
}

// TestContainerReaper_ReportsAnEnumerationFailure: a runtime that will not
// list is a pass that did not run, not a pass that found nothing.
func TestContainerReaper_ReportsAnEnumerationFailure(t *testing.T) {
	listErr := &container.ContainerSweepError{Owner: "x", Cause: errors.New("daemon down")}
	reaper, _ := newTestReaper(t, &fakeOwnedRuntime{listErr: listErr})
	if _, err := reaper.Reap(t.Context()); !errors.Is(err, container.ErrContainerSweep) {
		t.Fatalf("err = %v, want container.ErrContainerSweep", err)
	}
}

// TestNewContainerReaper_RefusesAnIncompleteConfiguration covers every
// required field: each one missing would make the reaper reap the wrong thing
// or reap silently.
func TestNewContainerReaper_RefusesAnIncompleteConfiguration(t *testing.T) {
	valid := ContainerReaperConfig{
		Runtime: &fakeOwnedRuntime{},
		Owner:   "/var/lib/quicbaas-agent",
		Live:    func(string) bool { return false },
		Logger:  recordlog.New(),
	}
	cases := map[string]func(*ContainerReaperConfig){
		"no owner":       func(c *ContainerReaperConfig) { c.Owner = "  " },
		"no runtime":     func(c *ContainerReaperConfig) { c.Runtime = nil },
		"no live check":  func(c *ContainerReaperConfig) { c.Live = nil },
		"no logger":      func(c *ContainerReaperConfig) { c.Logger = nil },
		"negative grace": func(c *ContainerReaperConfig) { c.Grace = -time.Second },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			mutate(&cfg)
			if _, err := NewContainerReaper(cfg); err == nil {
				t.Fatal("NewContainerReaper accepted an incomplete configuration")
			}
		})
	}
	reaper, err := NewContainerReaper(valid)
	if err != nil {
		t.Fatalf("NewContainerReaper(valid): %v", err)
	}
	if reaper.grace != DefaultContainerReapGrace {
		t.Errorf("grace = %s, want the default", reaper.grace)
	}
}

// TestContainerReaper_RunReapsOnEveryTickUntilCancelled drives the loop with a
// tick channel the test owns, so nothing sleeps.
func TestContainerReaper_RunReapsOnEveryTickUntilCancelled(t *testing.T) {
	rt := &fakeOwnedRuntime{containers: []container.OwnedContainer{
		{ID: "orphan", CreatedAt: reaperClock.Add(-time.Hour), SessionID: "ses-gone"},
	}}
	reaper, _ := newTestReaper(t, rt)

	ctx, cancel := context.WithCancel(t.Context())
	ticks := make(chan time.Time)
	reports := make(chan container.ContainerSweep)
	done := make(chan struct{})
	go func() {
		defer close(done)
		reaper.Run(ctx, ticks, func(sweep container.ContainerSweep, err error) {
			if err != nil {
				t.Errorf("pass failed: %v", err)
			}
			reports <- sweep
		})
	}()

	ticks <- reaperClock
	if sweep := <-reports; len(sweep.Removed) != 1 {
		t.Fatalf("first pass removed %v, want the orphan", sweep.Removed)
	}
	cancel()
	<-done
}
