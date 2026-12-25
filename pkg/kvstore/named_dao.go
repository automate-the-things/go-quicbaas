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

package kvstore

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// namedPageSize is the page size NamedDAO.List reads with.
const namedPageSize = 100

// ErrNameCollision reports that a name's record slot is held by another name
// that maps to the same entity ID.
var ErrNameCollision = errors.New("another name holds this record's ID")

// ErrRecordsUnreadable reports that a listing left out records it could not
// decode.
var ErrRecordsUnreadable = errors.New("records unreadable")

// NamedEntity is an entity found by a string name instead of a generated ID.
type NamedEntity interface {
	qrdbsdk.Entity
	// RecordName is the name the entity is stored under.
	RecordName() string
}

// NamedDAO reads and writes entities by name through a go-qrdb GenericDAO. The
// entity ID is a hash of the name, and each operation checks that the record
// it found carries the name it was asked for. The check and the write that
// follows it are one step within the process only: the pinned DAO's single
// guarded write is SaveIfAbsent.
type NamedDAO[E NamedEntity] struct {
	dao qrdbsdk.GenericDAO[E]
	mu  sync.Mutex
}

// NewNamedDAO opens the records of entityType in store.
func NewNamedDAO[E NamedEntity](store qrdbsdk.KVStore, entityType string, newEntity func() E) (*NamedDAO[E], error) {
	d, err := qrdbsdk.NewDAO(store, entityType, newEntity)
	if err != nil {
		return nil, &OpError{Op: "open-dao", Key: entityType, Cause: err}
	}
	return &NamedDAO[E]{dao: d}, nil
}

// nameID maps a name to its entity ID: FNV-1a 64, never 0 (the DAO reads 0 as
// "not yet persisted").
func nameID(name string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	if id := h.Sum64(); id != 0 {
		return id
	}
	return 1
}

// Put creates or replaces the record of entity's name and sets the entity's
// ID. It refuses with ErrNameCollision when another name holds the slot.
func (d *NamedDAO[E]) Put(ctx context.Context, entity E) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	name := entity.RecordName()
	entity.SetEntityID(nameID(name))
	created, err := d.dao.SaveIfAbsent(ctx, entity)
	if err != nil {
		return &OpError{Op: "put", Key: name, Cause: err}
	}
	if created {
		return nil
	}
	held, err := d.dao.Get(ctx, entity.EntityID())
	if err != nil && !qrdbsdk.IsDAONotFound(err) {
		return &OpError{Op: "put", Key: name, Cause: err}
	}
	if err == nil && held.RecordName() != name {
		return &OpError{Op: "put", Key: name, Cause: ErrNameCollision}
	}
	if err := d.dao.Save(ctx, entity); err != nil {
		return &OpError{Op: "put", Key: name, Cause: err}
	}
	return nil
}

// Get returns the record of name and whether there is one.
func (d *NamedDAO[E]) Get(ctx context.Context, name string) (E, bool, error) {
	var none E
	held, err := d.dao.Get(ctx, nameID(name))
	if qrdbsdk.IsDAONotFound(err) {
		return none, false, nil
	}
	if err != nil {
		return none, false, &OpError{Op: "get", Key: name, Cause: err}
	}
	if held.RecordName() != name {
		return none, false, nil
	}
	return held, true, nil
}

// Delete removes the record of name. A name with none is not an error.
func (d *NamedDAO[E]) Delete(ctx context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	held, found, err := d.Get(ctx, name)
	if err != nil || !found {
		return err
	}
	if err := d.dao.Delete(ctx, held); err != nil {
		return &OpError{Op: "delete", Key: name, Cause: err}
	}
	return nil
}

// List returns every record. When some cannot be decoded it returns the
// readable ones with an error that matches ErrRecordsUnreadable.
func (d *NamedDAO[E]) List(ctx context.Context) ([]E, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []E
	seen := make(map[uint64]bool)
	total := 0
	err := d.dao.ForEachPage(ctx, qrdbsdk.PageQuery{Page: 1, PageSize: namedPageSize}, func(page qrdbsdk.PageResult[E]) error {
		// An undecodable record shifts the next page's offset, so a page can
		// repeat a record; it is kept once.
		for _, entity := range page.Entities {
			if id := entity.EntityID(); !seen[id] {
				seen[id] = true
				out = append(out, entity)
			}
		}
		total = max(total, page.Total)
		return nil
	})
	if err != nil {
		return out, &OpError{Op: "list", Key: d.dao.EntityType(), Cause: err}
	}
	if missing := total - len(out); missing > 0 {
		cause := fmt.Errorf("%w: %d of %d", ErrRecordsUnreadable, missing, total)
		return out, &OpError{Op: "list", Key: d.dao.EntityType(), Cause: cause}
	}
	return out, nil
}
