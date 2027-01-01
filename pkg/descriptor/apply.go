package descriptor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
)

// Op is what apply does to one object.
type Op string

// The operations of a plan.
const (
	OpCreate    Op = "create"
	OpUpdate    Op = "update"
	OpUnchanged Op = "unchanged"
	OpPrune     Op = "prune"
)

// Change is one line of a diff.
type Change struct {
	Op  Op  `json:"op"`
	Ref Ref `json:"ref"`
}

// Plan is the diff of a descriptor set against a tenant's stored state, in
// the set's order, then the pruned objects in key order.
type Plan struct {
	Tenant  string   `json:"tenant"`
	Changes []Change `json:"changes"`

	puts    []*Object
	deletes []*Object
}

// Applier stores signed descriptor sets as tenants' desired state. Parse,
// validation, apply, diff and prune dispatch through Registry, so a
// registered kind takes the code path of a built-in one.
type Applier struct {
	Registry *Registry
	Store    Store
	Verifier Verifier

	mu    sync.Mutex             // guards locks
	locks map[string]*sync.Mutex // tenant -> its lock, made on first use
}

func (a *Applier) lock(tenant string) func() {
	a.mu.Lock()
	if a.locks == nil {
		a.locks = map[string]*sync.Mutex{}
	}
	mu, ok := a.locks[tenant]
	if !ok {
		mu = &sync.Mutex{}
		a.locks[tenant] = mu
	}
	a.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// canonical returns doc as compact JSON with sorted object keys, so that two
// documents that mean the same compare equal.
func canonical(doc *Document) (json.RawMessage, error) {
	var spec any
	if err := json.Unmarshal(doc.Spec, &spec); err != nil {
		return nil, fmt.Errorf("canonical spec of %s: %w", doc.Ref(), err)
	}
	b, err := json.Marshal(struct {
		APIVersion string   `json:"apiVersion"`
		Kind       string   `json:"kind"`
		Metadata   Metadata `json:"metadata"`
		Spec       any      `json:"spec"`
	}{doc.APIVersion, doc.Kind, doc.Metadata, spec})
	if err != nil {
		return nil, fmt.Errorf("canonical form of %s: %w", doc.Ref(), err)
	}
	return b, nil
}

// Diff compares set with the tenant's stored state and returns the plan
// apply would carry out; it writes nothing. With prune, the plan removes
// every stored object of class descriptor, of a registered kind, that the
// set does not declare.
func (a *Applier) Diff(ctx context.Context, tenant string, set []*provenance.Envelope, prune bool) (*Plan, error) {
	if tenant == "" {
		return nil, ErrTenant
	}
	unlock := a.lock(tenant)
	defer unlock()
	return a.plan(ctx, tenant, set, prune)
}

// Apply verifies, validates and diffs set, then writes the plan. Every
// document is verified and validated before anything is written: a set
// with one refused document changes nothing.
func (a *Applier) Apply(ctx context.Context, tenant string, set []*provenance.Envelope, prune bool) (*Plan, error) {
	if tenant == "" {
		return nil, ErrTenant
	}
	unlock := a.lock(tenant)
	defer unlock()
	p, err := a.plan(ctx, tenant, set, prune)
	if err != nil {
		return nil, err
	}
	for _, o := range p.puts {
		if err := a.Store.Put(ctx, tenant, o); err != nil {
			return nil, fmt.Errorf("%w: store %s of tenant %q: %w", ErrStore, o.Ref, tenant, err)
		}
	}
	for _, o := range p.deletes {
		if err := a.Store.Delete(ctx, tenant, o); err != nil && !errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("%w: prune %s of tenant %q: %w", ErrStore, o.Ref, tenant, err)
		}
	}
	return p, nil
}

func (a *Applier) plan(ctx context.Context, tenant string, set []*provenance.Envelope, prune bool) (*Plan, error) {
	if a.Registry == nil || a.Store == nil || a.Verifier == nil {
		return nil, errors.New("descriptor: an applier needs a registry, a store and a verifier")
	}
	p := &Plan{Tenant: tenant}
	declared := map[string]bool{}
	for i, env := range set {
		raw, err := a.Verifier.Verify(ctx, tenant, env)
		if err != nil {
			return nil, fmt.Errorf("document %d of the set: %w", i, err)
		}
		doc, kind, err := a.Registry.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("document %d of the set: %w", i, err)
		}
		ref := doc.Ref()
		if kind.Class() != ClassDescriptor {
			return nil, &WriterClassError{Ref: ref, Class: kind.Class(), By: ClassDescriptor}
		}
		if declared[ref.Key()] {
			return nil, fmt.Errorf("%w: %s", ErrDuplicate, ref)
		}
		declared[ref.Key()] = true
		body, err := canonical(doc)
		if err != nil {
			return nil, err
		}
		op := OpCreate
		cur, err := a.Store.Get(ctx, tenant, ref)
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return nil, fmt.Errorf("%w: read %s of tenant %q: %w", ErrStore, ref, tenant, err)
		case cur.Writer.Class != ClassDescriptor:
			return nil, &WriterClassError{Ref: ref, Class: cur.Writer.Class, By: ClassDescriptor}
		case bytes.Equal(cur.Document, body):
			op = OpUnchanged
		default:
			op = OpUpdate
		}
		p.Changes = append(p.Changes, Change{Op: op, Ref: ref})
		if op != OpUnchanged {
			next := &Object{Ref: ref, Writer: Writer{Class: ClassDescriptor}, Document: body, Envelope: env}
			if cur != nil {
				next.revision = cur.revision
			}
			p.puts = append(p.puts, next)
		}
	}
	if !prune {
		return p, nil
	}
	stored, err := a.Store.List(ctx, tenant)
	if err != nil {
		return nil, fmt.Errorf("%w: list the state of tenant %q: %w", ErrStore, tenant, err)
	}
	for _, o := range stored {
		if declared[o.Ref.Key()] || o.Writer.Class != ClassDescriptor {
			continue
		}
		if _, err := a.Registry.Lookup(o.Ref.APIVersion, o.Ref.Kind); err != nil {
			continue // a kind not registered now is not dispatched, so not pruned
		}
		p.Changes = append(p.Changes, Change{Op: OpPrune, Ref: o.Ref})
		p.deletes = append(p.deletes, o)
	}
	return p, nil
}
