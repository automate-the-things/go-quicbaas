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

package transparency_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/transparency"
	"github.com/jeremyhahn/go-quicbaas/pkg/transparency/transparencytest"
)

var switched = transparency.SlotSwitch{
	Service: "web", Epoch: 2, From: "a", To: "b", Version: "2.0.0",
	Image: "sha256:" + strings.Repeat("ab", 32), KeyID: "release-key",
}

// trail keeps the events it takes, or fails each with err.
type trail struct {
	events []qrdbsdk.NodeAuditEvent
	err    error
}

func (r *trail) Emit(ctx context.Context, ev qrdbsdk.NodeAuditEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.err != nil {
		return r.err
	}
	r.events = append(r.events, ev)
	return nil
}

// answering is a log that answers one receipt whatever it is given.
type answering transparency.Receipt

func (a answering) Append(context.Context, string, transparency.Event, transparency.Record) (transparency.Receipt, error) {
	return transparency.Receipt(a), nil
}

// TestAudited_EventCarriesTheRecordAndItsReceipt pins that a reader of a
// tenant's audit trail has all that proves an entry: the record's bytes,
// their digest, and the log and index that hold it.
func TestAudited_EventCarriesTheRecordAndItsReceipt(t *testing.T) {
	log := &transparencytest.Log{}
	audit := qrdbsdk.NewAuditRingBuffer(8)
	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: "alice", Authenticated: true})
	audited := transparency.Audited(log, audit)
	for want := range uint64(2) {
		receipt, err := audited.Append(ctx, "acme", transparency.EventSlotSwitch, switched)
		if err != nil {
			t.Fatal(err)
		}
		if receipt != log.Entries()[want].Receipt || receipt.Index != want {
			t.Fatalf("receipt = %+v, want the log's own at index %d", receipt, want)
		}
	}
	page, err := audit.Query(ctx, qrdbsdk.NodeAuditFilter{TenantID: "acme"})
	if err != nil || len(page.Events) != 2 {
		t.Fatalf("the tenant's trail = %+v, %v, want 2 events", page, err)
	}
	indexes := map[any]bool{}
	for _, ev := range page.Events {
		if ev.Actor != "alice" || ev.Resource != transparency.AuditResource ||
			ev.Action != "transparency.slot-switch" || ev.Outcome != transparency.OutcomeRecorded {
			t.Errorf("event = %+v", ev)
		}
		data, ok := ev.Attributes[transparency.AttrRecord].(string)
		if !ok || data != string(log.Entries()[0].Data) {
			t.Errorf("record = %v, want the bytes the log took", ev.Attributes[transparency.AttrRecord])
		}
		if got := ev.Attributes[transparency.AttrDigest]; got != transparency.DigestOf([]byte(data)) {
			t.Errorf("digest = %v, want the digest of the record", got)
		}
		if got := ev.Attributes[transparency.AttrLog]; got != transparencytest.LogName {
			t.Errorf("log = %v, want %s", got, transparencytest.LogName)
		}
		indexes[ev.Attributes[transparency.AttrIndex]] = true
	}
	if !indexes["0"] || !indexes["1"] {
		t.Errorf("indexes = %v, want 0 and 1", indexes)
	}
}

// TestAudited_FailedAppendWritesNoSuccess pins that an append without a
// receipt leaves an event that says it failed and names no entry.
func TestAudited_FailedAppendWritesNoSuccess(t *testing.T) {
	down := errors.New("log unavailable")
	failing := &transparencytest.Log{}
	failing.Fail(down)
	for name, tc := range map[string]struct {
		log   transparency.Log
		cause error
	}{
		"the append fails":         {failing, down},
		"no log":                   {nil, nil},
		"an empty receipt":         {answering{}, nil},
		"another record's receipt": {answering{Log: "external", Digest: transparency.DigestOf(nil)}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			audit := &trail{}
			receipt, err := transparency.Audited(tc.log, audit).Append(context.Background(), "acme", transparency.EventSlotSwitch, switched)
			if !errors.Is(err, transparency.ErrNoReceipt) || receipt != (transparency.Receipt{}) {
				t.Fatalf("append = %+v, %v, want ErrNoReceipt", receipt, err)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Errorf("err = %v, want it to wrap %v", err, tc.cause)
			}
			if len(audit.events) != 1 {
				t.Fatalf("events = %+v, want one", audit.events)
			}
			ev := audit.events[0]
			if ev.Outcome != transparency.OutcomeNotRecorded || ev.TenantID != "acme" {
				t.Errorf("event = %+v, want a failure in the tenant's trail", ev)
			}
			for _, attr := range []string{transparency.AttrLog, transparency.AttrIndex} {
				if got, ok := ev.Attributes[attr]; ok {
					t.Errorf("%s = %v, want none without an entry", attr, got)
				}
			}
		})
	}
}

// TestAudited_FailedAuditIsNoReceipt pins that an entry whose record is not
// in the audit trail is no receipt: a digest alone proves nothing.
func TestAudited_FailedAuditIsNoReceipt(t *testing.T) {
	full := errors.New("disk full")
	log := &transparencytest.Log{}
	audited := transparency.Audited(log, &trail{err: full})
	receipt, err := audited.Append(context.Background(), "acme", transparency.EventSlotSwitch, switched)
	if !errors.Is(err, transparency.ErrNoReceipt) || !errors.Is(err, full) || receipt != (transparency.Receipt{}) {
		t.Fatalf("append = %+v, %v, want ErrNoReceipt wrapping the audit failure", receipt, err)
	}

	down := errors.New("log unavailable")
	log.Fail(down)
	_, err = audited.Append(context.Background(), "acme", transparency.EventSlotSwitch, switched)
	if !errors.Is(err, transparency.ErrNoReceipt) || !errors.Is(err, down) || !errors.Is(err, full) {
		t.Fatalf("append = %v, want both failures", err)
	}
}

func TestAudited_NoTrailAppendsNothing(t *testing.T) {
	log := &transparencytest.Log{}
	_, err := transparency.Audited(log, nil).Append(context.Background(), "acme", transparency.EventSlotSwitch, switched)
	if !errors.Is(err, transparency.ErrNoReceipt) || len(log.Entries()) != 0 {
		t.Fatalf("append = %v with %d entries, want ErrNoReceipt and none", err, len(log.Entries()))
	}
}

func TestAudited_ARefusedRecordReachesNeitherLogNorTrail(t *testing.T) {
	log, audit := &transparencytest.Log{}, &trail{}
	_, err := transparency.Audited(log, audit).Append(context.Background(), "acme", transparency.EventDeployment, switched)
	if !errors.Is(err, transparency.ErrNoReceipt) || !errors.Is(err, transparency.ErrRecord) {
		t.Fatalf("append = %v, want ErrNoReceipt wrapping ErrRecord", err)
	}
	if len(log.Entries()) != 0 || len(audit.events) != 0 {
		t.Fatalf("%d entries and %d events, want none", len(log.Entries()), len(audit.events))
	}
}

// departing is a log whose caller goes away once its append is made.
type departing struct {
	transparency.Log
	leave context.CancelFunc
}

func (d departing) Append(ctx context.Context, tenant string, event transparency.Event, record transparency.Record) (transparency.Receipt, error) {
	defer d.leave()
	return d.Log.Append(ctx, tenant, event, record)
}

func TestAudited_ACallerThatLeavesDoesNotLoseTheEvent(t *testing.T) {
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	audit := &trail{}
	log := departing{Log: &transparencytest.Log{}, leave: leave}
	if _, err := transparency.Audited(log, audit).Append(ctx, "acme", transparency.EventSlotSwitch, switched); err != nil {
		t.Fatal(err)
	}
	if len(audit.events) != 1 || audit.events[0].Outcome != transparency.OutcomeRecorded {
		t.Fatalf("events = %+v, want the append's", audit.events)
	}
}
