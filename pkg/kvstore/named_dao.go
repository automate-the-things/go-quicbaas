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
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// namedPageSize is the smallest page NamedDAO.List reads with.
const namedPageSize = 100

// listAttempts is how often NamedDAO.List counts again before it reports the
// records its count held and its read did not as unreadable: a record another
// process deletes between the two looks the same once, not every time.
const listAttempts = 3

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

// nameID maps a name to its entity ID: the first 64 bits of its SHA-256,
// never 0 (the DAO reads 0 as "not yet persisted"). Names can come from
// callers, so the hash is one for which a caller cannot compute a name that
// lands on another's record.
func nameID(name string) uint64 {
	sum := sha256.Sum256([]byte(name))
	if id := binary.BigEndian.Uint64(sum[:8]); id != 0 {
		return id
	}
	return 1
}

// Create stores entity only when its name has no record, sets the entity's ID
// and reports whether it stored it. The store decides, so of any number of
// concurrent creators, in any process, one succeeds. It refuses with
// ErrNameCollision when another name holds the slot.
func (d *NamedDAO[E]) Create(ctx context.Context, entity E) (bool, error) {
	name := entity.RecordName()
	entity.SetEntityID(nameID(name))
	created, err := d.dao.SaveIfAbsent(ctx, entity)
	if err != nil {
		return false, &OpError{Op: "create", Key: name, Cause: err}
	}
	if created {
		return true, nil
	}
	return false, d.checkHolder(ctx, "create", entity.EntityID(), name)
}

// checkHolder refuses when the record under id belongs to a name other than
// name or cannot be read. An absent record passes.
func (d *NamedDAO[E]) checkHolder(ctx context.Context, op string, id uint64, name string) error {
	held, err := d.dao.Get(ctx, id)
	if qrdbsdk.IsDAONotFound(err) {
		return nil
	}
	if err != nil {
		return &OpError{Op: op, Key: name, Cause: err}
	}
	if held.RecordName() != name {
		return &OpError{Op: op, Key: name, Cause: ErrNameCollision}
	}
	return nil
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
	if err := d.checkHolder(ctx, "put", entity.EntityID(), name); err != nil {
		return err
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
	// One page that holds every record is read, because a store may scan in a
	// different order each time and pages of it would repeat and miss records.
	size := namedPageSize
	for attempt := 1; ; {
		page, err := d.dao.Page(ctx, qrdbsdk.PageQuery{Page: 1, PageSize: size})
		if err != nil {
			return nil, &OpError{Op: "list", Key: d.dao.EntityType(), Cause: err}
		}
		if page.HasMore {
			size = max(size, page.Total) + namedPageSize
			continue
		}
		missing := page.Total - len(page.Entities)
		if missing <= 0 {
			return page.Entities, nil
		}
		if attempt == listAttempts {
			cause := fmt.Errorf("%w: %d of %d", ErrRecordsUnreadable, missing, page.Total)
			return page.Entities, &OpError{Op: "list", Key: d.dao.EntityType(), Cause: cause}
		}
		attempt++
	}
}
