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

// Package transparency is the one path by which go-quicbaas appends what it
// decides and changes to a tenant's transparency log. Each event has one
// fixed record (record.go), an append answers a receipt, and an act whose
// record has no receipt is refused with ErrNoReceipt. The log itself, its
// tree, its proofs and its heads are go-xkms's: there is none of that here.
package transparency

import (
	"context"
	"errors"
	"fmt"
)

// ErrNoReceipt marks an act refused because its record has no receipt: no
// log is configured, the append or its audit event failed, or the log
// answered with something that is no receipt for the record.
var ErrNoReceipt = errors.New("transparency: no receipt")

// Event names what a record is of.
type Event string

const (
	// EventAdmission is a manifest, release or job admitted or refused.
	EventAdmission Event = "admission"
	// EventDeployment is a manifest, release or job deployed.
	EventDeployment Event = "deployment"
	// EventSlotSwitch is a service's name moved to another slot.
	EventSlotSwitch Event = "slot-switch"
	// EventPolicyChange is a policy document written.
	EventPolicyChange Event = "policy-change"
	// EventClusterManifest is a tenant's signed release list replaced.
	EventClusterManifest Event = "cluster-manifest"
)

// Receipt says where a log holds a record.
type Receipt struct {
	// Log names the log that holds the entry.
	Log string
	// Index is the entry's position in the log; the first entry has 0.
	Index uint64
	// Digest is the digest of the record's JSON bytes, as Encode answers it.
	Digest string
}

// Log appends a record to the tenant's log and answers its receipt.
// Implementations are safe for concurrent use.
type Log interface {
	Append(ctx context.Context, tenant string, event Event, record Record) (Receipt, error)
}

// Append appends the record through log and answers its receipt. It is how
// an act records itself before it takes effect: every error it answers is
// an ErrNoReceipt, and the act must not go ahead on one. A nil log, and a
// receipt that names no log or another record, are errors too.
func Append(ctx context.Context, log Log, tenant string, event Event, record Record) (Receipt, error) {
	if log == nil {
		return Receipt{}, fmt.Errorf("%w: no transparency log is configured", ErrNoReceipt)
	}
	_, digest, err := Encode(tenant, event, record)
	if err != nil {
		return Receipt{}, noReceipt(event, err)
	}
	receipt, err := log.Append(ctx, tenant, event, record)
	if err != nil {
		return Receipt{}, noReceipt(event, err)
	}
	if receipt.Log == "" {
		return Receipt{}, fmt.Errorf("%w: append %s record returned an empty receipt", ErrNoReceipt, event)
	}
	if receipt.Digest != digest {
		return Receipt{}, fmt.Errorf("%w: append %s record returned the receipt of another record", ErrNoReceipt, event)
	}
	return receipt, nil
}

// noReceipt is err as the reason a record of event has no receipt.
func noReceipt(event Event, err error) error {
	if errors.Is(err, ErrNoReceipt) {
		return err
	}
	return fmt.Errorf("%w: append %s record: %w", ErrNoReceipt, event, err)
}
