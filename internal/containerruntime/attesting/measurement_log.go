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

package attesting

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// MeasurementLog is the node's append-only, hash-chained log of measured
// container launches. Every entry matches one HostTPM.ExtendPCR, so
// replaying the log reproduces the application PCR the node quotes.
type MeasurementLog struct {
	mu      sync.Mutex
	entries []container.MeasurementLogEntry
}

// NewMeasurementLog returns an empty node measurement log.
func NewMeasurementLog() *MeasurementLog {
	return &MeasurementLog{}
}

// record runs extend and, only if it succeeds, appends entry to the log.
// Both happen under the log's lock, so the log's order is the order of the
// extends and a failed extend leaves no entry. The first time the log uses
// entry's register, readBase supplies the register's current value: it
// must be the reset value (all zero), which is appended as an anchor ahead
// of the launch. A register that is not at reset, with no log that replays
// to it, refuses the launch with ErrMeasurementRegisterNotReset before any
// extend.
func (l *MeasurementLog) record(entry container.MeasurementLogEntry, readBase func() ([]byte, error), extend func() error) (container.MeasurementLogEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var anchor *container.MeasurementLogEntry
	if !l.usesRegister(entry.PCR, entry.Bank) {
		base, err := readBase()
		if err != nil {
			return container.MeasurementLogEntry{}, err
		}
		if !container.IsZeroDigest(base) {
			return container.MeasurementLogEntry{}, container.ErrMeasurementRegisterNotReset
		}
		anchor = &container.MeasurementLogEntry{
			Kind: container.MeasurementLogAnchor,
			Base: append([]byte(nil), base...),
			PCR:  entry.PCR,
			Bank: entry.Bank,
		}
	}
	if err := extend(); err != nil {
		return container.MeasurementLogEntry{}, err
	}
	if anchor != nil {
		l.appendLocked(*anchor)
	}
	entry.Kind = container.MeasurementLogLaunch
	entry.Measurement = append([]byte(nil), entry.Measurement...)
	return l.appendLocked(entry), nil
}

// usesRegister reports whether the log already holds an entry for a
// register. The caller holds l.mu.
func (l *MeasurementLog) usesRegister(pcr int, bank string) bool {
	for i := range l.entries {
		if l.entries[i].PCR == pcr && l.entries[i].Bank == bank {
			return true
		}
	}
	return false
}

// appendLocked numbers, timestamps and chains entry onto the log. The
// caller holds l.mu.
func (l *MeasurementLog) appendLocked(entry container.MeasurementLogEntry) container.MeasurementLogEntry {
	prev := make([]byte, sha256.Size)
	if n := len(l.entries); n > 0 {
		// Chains this log wrote are always hex.
		prev, _ = hex.DecodeString(l.entries[n-1].Chain)
	}
	entry.Sequence = uint64(len(l.entries))
	entry.RecordedAt = time.Now().UTC()
	entry.Chain = hex.EncodeToString(container.MeasurementChainDigest(prev, &entry))
	l.entries = append(l.entries, entry)
	return entry
}

// Entries returns a copy of the log's entries in order.
func (l *MeasurementLog) Entries() []container.MeasurementLogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.copyEntriesLocked()
}

// snapshot runs fn under the log's lock with a copy of the entries. record
// holds the same lock across a launch's register read, extend and append, so
// a TPM quote and PCR read taken inside fn see exactly the extends the copy
// records: no launch can land between them.
func (l *MeasurementLog) snapshot(fn func(entries []container.MeasurementLogEntry) error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return fn(l.copyEntriesLocked())
}

// copyEntriesLocked copies the entries; l.mu must be held.
func (l *MeasurementLog) copyEntriesLocked() []container.MeasurementLogEntry {
	out := make([]container.MeasurementLogEntry, len(l.entries))
	for i, e := range l.entries {
		e.Measurement = append([]byte(nil), e.Measurement...)
		e.Base = append([]byte(nil), e.Base...)
		out[i] = e
	}
	return out
}
