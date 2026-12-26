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

package profile

import (
	"context"
	"hash/fnv"
	"slices"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// recordEntityType is the DAO entity type of the profile records.
const recordEntityType = "engine_profiles"

// recordPageSize is the page size the records are read with.
const recordPageSize = 100

// record says that the named engine profile has started on this store.
type record struct {
	ID   uint64 `json:"id"`
	Name string `json:"name"`
}

// EntityID implements the DAO entity contract.
func (r *record) EntityID() uint64 { return r.ID }

// SetEntityID implements the DAO entity contract.
func (r *record) SetEntityID(id uint64) { r.ID = id }

// recordID maps a profile name to its record's entity ID: FNV-1a 64, never 0
// (the DAO reads 0 as "not yet persisted").
func recordID(name string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	if id := h.Sum64(); id != 0 {
		return id
	}
	return 1
}

// Records is the engine profiles that have ever started on a platform store.
type Records struct {
	dao qrdbsdk.GenericDAO[*record]
}

// NewRecords opens the profile records of store.
func NewRecords(store qrdbsdk.KVStore) (*Records, error) {
	d, err := qrdbsdk.NewDAO(store, recordEntityType, func() *record { return &record{} })
	if err != nil {
		return nil, &RecordError{Op: "open", Cause: err}
	}
	return &Records{dao: d}, nil
}

// Add records that the named profile has started. Adding it again changes
// nothing. The node's own client has no atomic conditional write, and none is
// needed: every node adding a name writes the same record.
func (r *Records) Add(ctx context.Context, name string) error {
	if name == "" {
		return &NameRequiredError{}
	}
	held, err := r.dao.Get(ctx, recordID(name))
	switch {
	case err == nil && held.Name != name:
		return &RecordCollisionError{Profile: name, HeldBy: held.Name}
	case err == nil:
		return nil
	case !qrdbsdk.IsDAONotFound(err):
		return &RecordError{Op: "read", Profile: name, Cause: err}
	}
	if err := r.dao.Save(ctx, &record{ID: recordID(name), Name: name}); err != nil {
		return &RecordError{Op: "add", Profile: name, Cause: err}
	}
	return nil
}

// Names returns the recorded profiles, sorted. Records it cannot read are an
// error, never a shorter list.
func (r *Records) Names(ctx context.Context) ([]string, error) {
	var names []string
	total := 0
	q := qrdbsdk.PageQuery{Page: 1, PageSize: recordPageSize}
	err := r.dao.ForEachPage(ctx, q, func(page qrdbsdk.PageResult[*record]) error {
		for _, rec := range page.Entities {
			names = append(names, rec.Name)
		}
		total = max(total, page.Total)
		return nil
	})
	if err != nil {
		return nil, &RecordError{Op: "list", Cause: err}
	}
	if len(names) < total {
		return nil, &RecordError{Op: "list", Cause: &UnreadableRecordsError{Read: len(names), Total: total}}
	}
	slices.Sort(names)
	return names, nil
}

// CheckComposed refuses with *ProfileNotComposedError when a recorded profile
// is not among composed, and with the read's error when the records cannot be
// read.
func (r *Records) CheckComposed(ctx context.Context, composed []string) error {
	names, err := r.Names(ctx)
	if err != nil {
		return err
	}
	missing := slices.DeleteFunc(names, func(name string) bool { return slices.Contains(composed, name) })
	if len(missing) > 0 {
		return &ProfileNotComposedError{Profiles: missing}
	}
	return nil
}
