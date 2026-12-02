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

package prompts

import (
	"context"
	"errors"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// SeedAuthor authors every copy a tenant is seeded with.
const SeedAuthor = "seed"

const (
	seedNote      = "copied from the system set"
	reconcileNote = "the embedded default changed"
	firstBootNote = "the embedded default"
)

// SeedReport lists the records one seeding or reconcile pass wrote.
type SeedReport struct {
	TenantID string
	Created  []Ref
	Updated  []Ref
}

// Changed reports whether the pass wrote anything.
func (r *SeedReport) Changed() bool {
	return len(r.Created) > 0 || len(r.Updated) > 0
}

// Seeder puts the system prompt set in place and copies it into tenants.
//
// The system set is the embedded defaults, written under the system tenant
// as records that follow the build: when a build ships a new default, the
// boot reconcile writes it as a new revision. A tenant's copy is made when
// the tenant is created, and on boot for any tenant that predates the store;
// every copy follows its parent, so resolution reads through it until
// somebody edits it. A record somebody edited never follows, and nothing
// here touches it.
type Seeder struct {
	store  *Store
	author string
}

// NewSeeder builds a seeder over store. build names the binary — its commit —
// and authors every system revision the reconcile writes.
func NewSeeder(store *Store, build string) (*Seeder, error) {
	if store == nil {
		return nil, &InvalidInputError{Field: "store", Message: "the seeder writes through the prompt store and cannot run without one"}
	}
	if build == "" {
		return nil, &InvalidInputError{Field: "build", Message: "system revisions name the build that wrote them"}
	}
	return &Seeder{store: store, author: "build " + build}, nil
}

// SeedTenant copies the system set into a newly created tenant. It is
// idempotent — a prompt the tenant already holds is left as it is — and on
// failure it deletes every record it wrote, so a rolled-back tenant creation
// leaves nothing behind. The system tenant is skipped: the boot reconcile
// owns it.
func (s *Seeder) SeedTenant(ctx context.Context, tenantID string) error {
	_, err := s.seedTenant(ctx, tenantID)
	return err
}

// UnseedTenant is the undo of a SeedTenant that succeeded inside a tenant
// creation that then failed: it deletes the tenant-wide copy of every
// registered prompt. The tenant is being refused, so its copies go whether
// edited or not. Every ref is attempted; the failures are returned joined.
// The system tenant is skipped, and an absent record is not an error.
func (s *Seeder) UnseedTenant(ctx context.Context, tenantID string) error {
	if tenantID == "" || tenantID == qrdbsdk.SystemTenantID {
		return nil
	}
	var errs []error
	for _, ref := range s.refs(tenantID) {
		if err := s.store.Delete(ctx, ref); err != nil {
			errs = append(errs, &SeedError{TenantID: tenantID, Set: ref.Set, Prompt: ref.Name, Cause: err})
		}
	}
	return errors.Join(errs...)
}

// Reconcile converges one tenant at boot: the system tenant onto this
// build's defaults, any other tenant by seeding the prompts it lacks.
func (s *Seeder) Reconcile(ctx context.Context, tenantID string) (*SeedReport, error) {
	if tenantID == qrdbsdk.SystemTenantID {
		return s.reconcileSystem(ctx)
	}
	return s.seedTenant(ctx, tenantID)
}

// seedTenant copies every prompt the tenant lacks from the system set.
func (s *Seeder) seedTenant(ctx context.Context, tenantID string) (*SeedReport, error) {
	report := &SeedReport{TenantID: tenantID}
	if tenantID == "" || tenantID == qrdbsdk.SystemTenantID {
		return report, nil
	}
	refs := s.refs(tenantID)
	// Seeding one prompt is several sequential store round trips (the system
	// body, the conditional write, its audit event), so the prompts are seeded
	// a few at a time: provisioning a tenant must not take the prompt count
	// times the store latency.
	created := make([]bool, len(refs))
	failures := make([]error, len(refs))
	var (
		mu     sync.Mutex
		failed bool
		next   int
		wg     sync.WaitGroup
	)
	take := func() (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if failed || next >= len(refs) {
			return 0, false
		}
		i := next
		next++
		return i, true
	}
	workers := min(seedConcurrency, len(refs))
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i, ok := take()
				if !ok {
					return
				}
				switch err := s.seedOne(ctx, refs[i]); {
				case errors.Is(err, ErrVersionConflict):
					// The tenant already holds this prompt.
				case err != nil:
					failures[i] = err
					mu.Lock()
					failed = true
					mu.Unlock()
				default:
					created[i] = true
				}
			}
		}()
	}
	wg.Wait()
	for i, ref := range refs {
		if created[i] {
			report.Created = append(report.Created, ref)
		}
	}
	for i, err := range failures {
		if err != nil {
			ref := refs[i]
			return nil, s.undo(ctx, report.Created, &SeedError{TenantID: tenantID, Set: ref.Set, Prompt: ref.Name, Cause: err})
		}
	}
	return report, nil
}

// seedConcurrency bounds how many prompts a tenant seed writes at once.
const seedConcurrency = 8

// seedOne writes one prompt's system body into the tenant, following its
// parent.
func (s *Seeder) seedOne(ctx context.Context, ref Ref) error {
	content, err := s.systemBody(ctx, ref)
	if err != nil {
		return err
	}
	_, err = s.store.Save(ctx, ref, Change{
		Stamp:        Stamp{Author: SeedAuthor, Note: seedNote},
		Content:      content,
		FollowParent: true,
	})
	return err
}

// systemBody is the body a tenant's copy starts from: the system record's,
// or the embedded default before the system set was ever written.
func (s *Seeder) systemBody(ctx context.Context, ref Ref) (string, error) {
	record, err := s.store.Get(ctx, Ref{TenantID: qrdbsdk.SystemTenantID, Set: ref.Set, Name: ref.Name})
	if errors.Is(err, ErrNotFound) {
		spec, specErr := s.store.spec(ref)
		return spec.Default, specErr
	}
	if err != nil {
		return "", err
	}
	return record.Content, nil
}

// undo deletes what a failed seed wrote. A record that will not delete is
// joined onto the cause rather than hidden, so the operator learns the
// tenant was left partly seeded.
func (s *Seeder) undo(ctx context.Context, created []Ref, failure *SeedError) error {
	for _, ref := range created {
		if err := s.store.Delete(ctx, ref); err != nil {
			failure.Cause = errors.Join(failure.Cause, err)
		}
	}
	return failure
}

// reconcileSystem writes the embedded default into every system record that
// is missing or follows an older build. A record somebody edited is left
// alone. A failure stops the pass; what was written is already correct and
// the next boot finishes the rest.
func (s *Seeder) reconcileSystem(ctx context.Context) (*SeedReport, error) {
	report := &SeedReport{TenantID: qrdbsdk.SystemTenantID}
	for _, ref := range s.refs(qrdbsdk.SystemTenantID) {
		spec, err := s.store.spec(ref)
		if err != nil {
			return nil, &SeedError{TenantID: ref.TenantID, Set: ref.Set, Prompt: ref.Name, Cause: err}
		}
		record, err := s.store.Get(ctx, ref)
		change := Change{Stamp: Stamp{Author: s.author, Note: firstBootNote}, Content: spec.Default, FollowParent: true}
		switch {
		case errors.Is(err, ErrNotFound):
			report.Created = append(report.Created, ref)
		case err != nil:
			return nil, &SeedError{TenantID: ref.TenantID, Set: ref.Set, Prompt: ref.Name, Cause: err}
		case !record.FollowParent, record.ContentHash == Hash(spec.Default):
			continue
		default:
			change.ExpectedVersion = record.Version
			change.Note = reconcileNote
			report.Updated = append(report.Updated, ref)
		}
		if _, err := s.store.Save(ctx, ref, change); err != nil {
			return nil, &SeedError{TenantID: ref.TenantID, Set: ref.Set, Prompt: ref.Name, Cause: err}
		}
	}
	return report, nil
}

// refs lists the tenant-wide ref of every registered prompt.
func (s *Seeder) refs(tenantID string) []Ref {
	var refs []Ref
	for _, set := range s.store.registry.All() {
		for _, name := range set.Names() {
			refs = append(refs, Ref{TenantID: tenantID, Set: set.Kind(), Name: name})
		}
	}
	return refs
}
