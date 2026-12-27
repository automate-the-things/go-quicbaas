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

package transparency

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
)

const (
	// AuditResource is the resource of the audit event of an append.
	AuditResource = "transparency-log"
	// AuditActionPrefix is what an audit event's action has before the
	// record's event, as in "transparency.deployment".
	AuditActionPrefix = "transparency."

	// OutcomeRecorded is the outcome of an append that has a receipt.
	OutcomeRecorded = "success"
	// OutcomeNotRecorded is the outcome of an append that has none.
	OutcomeNotRecorded = "failure:no-receipt"

	// AttrRecord holds the record's JSON bytes, exactly as digested.
	AttrRecord = "record"
	// AttrDigest holds the digest of those bytes.
	AttrDigest = "record_digest"
	// AttrLog holds the name of the log that has the entry.
	AttrLog = "log"
	// AttrIndex holds the entry's index in decimal, as a string: a JSON
	// number does not carry every index.
	AttrIndex = "index"
)

// Trail is the audit trail an append is written to. The node's go-qrdb
// audit logger is one. A nil error from Emit means the event is recorded.
type Trail interface {
	Emit(ctx context.Context, ev qrdbsdk.NodeAuditEvent) error
}

// Audited answers a Log that appends through log and then writes the audit
// event of the append to trail, under the record's tenant. The event holds
// the record itself, of which the log has the digest only, and where the
// log holds it. With no receipt from log, or with an event that trail does
// not take, the append is an ErrNoReceipt. A failed append leaves an event
// that says so and names no entry.
func Audited(log Log, trail Trail) Log {
	return &audited{log: log, trail: trail}
}

type audited struct {
	log   Log
	trail Trail
}

// Append implements Log.
func (a *audited) Append(ctx context.Context, tenant string, event Event, record Record) (Receipt, error) {
	// Checked first: an entry whose audit event cannot be written is one no
	// reader can match with a record.
	if a.trail == nil {
		return Receipt{}, fmt.Errorf("%w: no audit trail is configured", ErrNoReceipt)
	}
	data, digest, err := Encode(tenant, event, record)
	if err != nil {
		return Receipt{}, noReceipt(event, err)
	}
	ev := qrdbsdk.NodeAuditEvent{
		Actor:    auth.PrincipalFromContext(ctx),
		TenantID: tenant,
		Resource: AuditResource,
		Action:   AuditActionPrefix + string(event),
		Outcome:  OutcomeRecorded,
		Attributes: map[string]any{
			AttrRecord: string(data),
			AttrDigest: digest,
		},
	}
	receipt, err := Append(ctx, a.log, tenant, event, record)
	// The append is made or refused by now, so a caller that has gone away
	// does not stop its event.
	auditCtx := context.WithoutCancel(ctx)
	if err != nil {
		ev.Outcome = OutcomeNotRecorded
		if auditErr := a.trail.Emit(auditCtx, ev); auditErr != nil {
			err = errors.Join(err, fmt.Errorf("audit the failed append: %w", auditErr))
		}
		return Receipt{}, err
	}
	ev.Attributes[AttrLog] = receipt.Log
	ev.Attributes[AttrIndex] = strconv.FormatUint(receipt.Index, 10)
	if err := a.trail.Emit(auditCtx, ev); err != nil {
		return Receipt{}, fmt.Errorf("%w: audit the %s record: %w", ErrNoReceipt, event, err)
	}
	return receipt, nil
}
