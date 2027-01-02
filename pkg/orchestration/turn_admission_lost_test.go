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
	stderrors "errors"
	"sync/atomic"
	"testing"
	"time"
)

// shortAdmissionLedger is a ledger whose admissions are renewed within
// milliseconds. Its renewals hang on hang while it is set.
type shortAdmissionLedger struct {
	*kvConsumptionLedger
	timing   turnAdmissionTiming
	hang     chan struct{}
	renewals atomic.Int32
}

func (l *shortAdmissionLedger) turnAdmissionTiming() turnAdmissionTiming { return l.timing }

func (l *shortAdmissionLedger) RenewTurnAdmission(ctx context.Context, tenantID, accountID, sessionID string, held []byte, now time.Time) ([]byte, error) {
	l.renewals.Add(1)
	if l.hang != nil {
		<-l.hang
		return nil, stderrors.New("store did not answer")
	}
	return l.kvConsumptionLedger.RenewTurnAdmission(ctx, tenantID, accountID, sessionID, held, now)
}

// cancellableBackend runs each turn through run with the turn's context.
type cancellableBackend struct {
	*usageReportingBackend
	run   func(ctx context.Context) error
	turns atomic.Int32
}

func (b *cancellableBackend) Prompt(ctx context.Context, req *PromptRequest) (*PromptResponse, error) {
	b.turns.Add(1)
	if err := b.run(ctx); err != nil {
		return nil, err
	}
	return b.usageReportingBackend.Prompt(ctx, req)
}

// stoppedTurn is how a backend reports a turn its context ended, with the
// tokens it had spent and the provider's refusal as its text.
func stoppedTurn(ctx context.Context) error {
	return &PromptError{SessionID: "sess-work", Cause: &OneShotExecutionError{
		Command: "agent", Stderr: "You've hit your usage limit", Cause: ctx.Err(),
		TurnFailureEvidence: TurnFailureEvidence{
			Usage: &TokenUsage{InputTokens: 30, OutputTokens: 12}, Model: "opus",
		},
	}}
}

type admissionLossHarness struct {
	*turnSpendHarness
	ledger    *shortAdmissionLedger
	backend   *cancellableBackend
	sessionID string
}

func newAdmissionLossHarness(t *testing.T, timing turnAdmissionTiming, run func(ctx context.Context) error) *admissionLossHarness {
	t.Helper()
	spend := newTurnSpendHarness(t, true)
	ledger := &shortAdmissionLedger{kvConsumptionLedger: spend.ledger.(*kvConsumptionLedger), timing: timing}
	spend.service.SetConsumptionLedger(ledger)
	t.Cleanup(spend.service.pendingLedger.stopDrainer)
	h := &admissionLossHarness{
		turnSpendHarness: spend, ledger: ledger,
		sessionID: spend.spawn(t, ContextWithTenant(context.Background(), "tenant-a")),
	}
	h.backend = &cancellableBackend{usageReportingBackend: spend.usageHarness.backend, run: run}
	h.service.backends.Store("usage", AgentBackend(h.backend))
	return h
}

// requireStoppedTurn checks what a turn that lost its admission leaves: the
// typed error, one run of the backend, its consumption in the ledger, an
// account still in rotation and an idle session.
func (h *admissionLossHarness) requireStoppedTurn(t *testing.T, ctx context.Context, err, cause error) {
	t.Helper()
	var lost *TurnAdmissionLostError
	if !stderrors.As(err, &lost) || !stderrors.Is(err, cause) {
		t.Fatalf("stopped turn = %v, want a *TurnAdmissionLostError caused by %v", err, cause)
	}
	if lost.SessionID != h.sessionID || lost.AccountID != "acct-1" {
		t.Errorf("loss names session %q account %q, want %q and acct-1", lost.SessionID, lost.AccountID, h.sessionID)
	}
	var limited *TurnAccountLimitedError
	if stderrors.Is(err, context.Canceled) || stderrors.As(err, &limited) {
		t.Errorf("stopped turn = %v, want neither a bare cancellation nor an account limit", err)
	}
	if got := h.backend.turns.Load(); got != 1 {
		t.Errorf("backend ran %d turns, want 1: a stopped turn is not sent again", got)
	}
	var entries []ConsumptionEntry
	now := time.Now().UTC()
	if err := h.ledger.scanPlane(ctx, consumptionWindowKeyspace+"tenant-a/acct-1/", now.Add(-time.Minute), now.Add(time.Minute),
		func(entry ConsumptionEntry) { entries = append(entries, entry) }); err != nil {
		t.Fatalf("scan ledger: %v", err)
	}
	if len(entries) != 1 || entries[0].Outcome != ConsumptionOutcomeFailure ||
		entries[0].InputTokens != 30 || entries[0].OutputTokens != 12 {
		t.Errorf("ledger = %+v, want one failed turn of 30 and 12 tokens", entries)
	}
	account, err := h.service.accountStore.Get(ctx, "tenant-a", "acct-1")
	if err != nil {
		t.Fatalf("read account: %v", err)
	}
	if !account.AvailableAt.IsZero() {
		t.Errorf("account held until %v, want no hold", account.AvailableAt)
	}
}

// waitStopped waits for the turn's context to end and answers as an agent
// that was stopped; a context that does not end finishes the turn.
func waitStopped(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return stoppedTurn(ctx)
	case <-time.After(time.Second):
		return nil
	}
}

// A claim by another node in the middle of a turn takes the admission: the
// turn's agent is stopped, and the turn is recorded and reported as lost.
func TestPromptTurn_AnAdmissionClaimedByAnotherNodeStopsTheAgent(t *testing.T) {
	var h *admissionLossHarness
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	h = newAdmissionLossHarness(t, turnAdmissionTiming{ttl: time.Minute, interval: 10 * time.Millisecond, margin: time.Second},
		func(work context.Context) error {
			// The renewal swaps the record too: claim again when it won.
			for {
				held, found, err := h.ledger.ReadTurnAdmission(ctx, "tenant-a", "acct-1", h.sessionID)
				if err != nil || !found {
					t.Errorf("read admission: found %v err %v", found, err)
					return nil
				}
				_, err = h.ledger.ClaimTurnAdmission(ctx, "tenant-a", held, "operator-7")
				if err == nil {
					return waitStopped(work)
				}
				if !stderrors.Is(err, errTurnAdmissionLost) {
					t.Errorf("claim: %v", err)
					return nil
				}
			}
		})

	h.requireStoppedTurn(t, ctx, h.prompt(ctx, h.sessionID), errTurnAdmissionLost)
}

// A store that hangs never answers the renewal: the agent is stopped before
// the admission expires, while the call still hangs.
func TestPromptTurn_AStoreThatHangsStopsTheAgentBeforeTheAdmissionExpires(t *testing.T) {
	const ttl = 600 * time.Millisecond
	var h *admissionLossHarness
	hang := make(chan struct{})
	var ran time.Duration
	started := time.Now()
	h = newAdmissionLossHarness(t, turnAdmissionTiming{ttl: ttl, interval: 20 * time.Millisecond, margin: 400 * time.Millisecond},
		func(work context.Context) error {
			defer close(hang)
			err := waitStopped(work)
			ran = time.Since(started)
			if got := h.ledger.renewals.Load(); got != 1 {
				t.Errorf("renewals = %d, want the one that hangs", got)
			}
			return err
		})
	h.ledger.hang = hang
	ctx := ContextWithTenant(context.Background(), "tenant-a")

	started = time.Now()
	err := h.prompt(ctx, h.sessionID)
	h.requireStoppedTurn(t, ctx, err, errTurnAdmissionUnrenewed)
	if ran >= ttl {
		t.Errorf("agent stopped after %v, want before the admission expires at %v", ran, ttl)
	}
}

// Healthy renewals over several lifetimes of the record never stop a turn,
// and the turn's context ends with the turn.
func TestPromptTurn_HealthyRenewalsNeverStopTheAgent(t *testing.T) {
	const ttl = 200 * time.Millisecond
	var work context.Context
	h := newAdmissionLossHarness(t, turnAdmissionTiming{ttl: ttl, interval: 10 * time.Millisecond, margin: 20 * time.Millisecond},
		func(ctx context.Context) error {
			work = ctx
			select {
			case <-ctx.Done():
				return stoppedTurn(ctx)
			case <-time.After(4 * ttl):
				return nil
			}
		})
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	if err := h.prompt(ctx, h.sessionID); err != nil {
		t.Fatalf("turn with healthy renewals = %v, want it to finish", err)
	}
	if work.Err() == nil {
		t.Error("the work's context is still open after the turn")
	}
	if err := turnAdmissionLoss(work); err != nil {
		t.Errorf("finished turn reports %v, want no loss", err)
	}
	assertNoTurnAdmissions(t, ctx, h.ledger.kvConsumptionLedger)
}
