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

// Package transparencytest has a transparency log in memory, for tests of
// what appends to one.
package transparencytest

import (
	"context"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/transparency"
)

// LogName is the name the receipts of a Log carry.
const LogName = "memory"

// Entry is one append a Log accepted.
type Entry struct {
	Tenant string
	Event  transparency.Event
	Record transparency.Record
	// Data is the record's JSON bytes.
	Data    []byte
	Receipt transparency.Receipt
}

// Log is a transparency.Log in memory. Each tenant's entries have indexes of
// their own from 0. The zero value is an empty log that accepts appends.
type Log struct {
	mu      sync.Mutex
	entries []Entry
	next    map[string]uint64
	fail    error
}

var _ transparency.Log = (*Log)(nil)

// Append implements transparency.Log.
func (l *Log) Append(_ context.Context, tenant string, event transparency.Event, record transparency.Record) (transparency.Receipt, error) {
	data, digest, err := transparency.Encode(tenant, event, record)
	if err != nil {
		return transparency.Receipt{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return transparency.Receipt{}, l.fail
	}
	receipt := transparency.Receipt{Log: LogName, Index: l.next[tenant], Digest: digest}
	if l.next == nil {
		l.next = map[string]uint64{}
	}
	l.next[tenant]++
	l.entries = append(l.entries, Entry{Tenant: tenant, Event: event, Record: record, Data: data, Receipt: receipt})
	return receipt, nil
}

// Fail makes every append from here on fail with err; nil ends it.
func (l *Log) Fail(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail = err
}

// Entries answers every entry in the order of the appends.
func (l *Log) Entries() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Entry(nil), l.entries...)
}
