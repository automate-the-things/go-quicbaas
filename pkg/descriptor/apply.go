package descriptor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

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
	Set     string   `json:"set"`
	Changes []Change `json:"changes"`

	held   *setRecord // the set as the plan read it
	writes []*Object  // what apply commits
}

// Applier stores signed descriptor sets as tenants' desired state. Parse,
// validation, apply, diff and prune dispatch through Registry, so a
// registered kind takes the code path of a built-in one.
type Applier struct {
	Registry *Registry
	Store    *KVStore
	Verifier Verifier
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

// DefaultSet is the set of an apply that names none.
const DefaultSet = "default"

// Diff compares docs with what the tenant's set name holds and returns the
// plan apply would carry out; it writes nothing. With prune, the plan removes
// every object of class descriptor, of a registered kind, that this set
// declared before and docs does not. Another set's objects are never pruned.
func (a *Applier) Diff(ctx context.Context, tenant, name string, docs []*provenance.Envelope, prune bool) (*Plan, error) {
	if a.Registry == nil || a.Store == nil || a.Verifier == nil {
		return nil, errors.New("descriptor: an applier needs a registry, a store and a verifier")
	}
	if tenant == "" {
		return nil, ErrTenant
	}
	if name == "" {
		name = DefaultSet
	}
	if !dnsLabel.MatchString(name) {
		return nil, invalid("set", "%q is not a DNS label", name)
	}
	// The set's record is read before any object: an apply that commits after
	// this read fails the compare, so no object is judged on a stale value.
	held, err := a.Store.readSet(ctx, tenant, name)
	if err != nil {
		return nil, err
	}
	p := &Plan{Tenant: tenant, Set: name, held: held}
	declared, err := a.declare(ctx, p, docs)
	if err != nil {
		return nil, err
	}
	if prune {
		if err := a.prune(ctx, p, declared); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Apply verifies, validates and diffs docs, then commits the plan in one
// transaction: the whole set changes or nothing does. Pruned objects are
// marked deleting and stay. Another writer in between gives ErrConflict.
func (a *Applier) Apply(ctx context.Context, tenant, name string, docs []*provenance.Envelope, prune bool) (*Plan, error) {
	p, err := a.Diff(ctx, tenant, name, docs, prune)
	if err != nil || len(p.writes) == 0 {
		return p, err
	}
	if err := a.Store.commit(ctx, tenant, p.held, p.writes); err != nil {
		return nil, err
	}
	return p, nil
}

// declare adds the change each document makes to p and returns the keys of
// the objects declared.
func (a *Applier) declare(ctx context.Context, p *Plan, docs []*provenance.Envelope) (map[string]bool, error) {
	declared := map[string]bool{}
	for i, env := range docs {
		raw, err := a.Verifier.Verify(ctx, p.Tenant, env)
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
		next := &Object{Ref: ref, Writer: Writer{Class: ClassDescriptor}, Set: p.Set, Document: body, Envelope: env}
		op := OpCreate
		cur, err := a.Store.Get(ctx, p.Tenant, ref)
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return nil, err
		case cur.Writer.Class != ClassDescriptor:
			return nil, &WriterClassError{Ref: ref, Class: cur.Writer.Class, By: ClassDescriptor}
		case cur.Set != p.Set:
			return nil, &OtherSetError{Ref: ref, Set: cur.Set, By: p.Set}
		case bytes.Equal(cur.Document, body) && !cur.Deleting:
			op = OpUnchanged
		default:
			op, next.revision = OpUpdate, cur.revision
		}
		p.Changes = append(p.Changes, Change{Op: op, Ref: ref})
		if op != OpUnchanged {
			p.writes = append(p.writes, next)
		}
	}
	return declared, nil
}

// prune marks deleting each object of the set that is not declared.
func (a *Applier) prune(ctx context.Context, p *Plan, declared map[string]bool) error {
	stored, err := a.Store.List(ctx, p.Tenant)
	if err != nil {
		return err
	}
	for _, o := range stored {
		if declared[o.Ref.Key()] || o.Writer.Class != ClassDescriptor || o.Set != p.Set || o.Deleting {
			continue
		}
		if _, err := a.Registry.Lookup(o.Ref.APIVersion, o.Ref.Kind); err != nil {
			continue // a kind not registered now is not dispatched, so not pruned
		}
		o.Deleting = true
		p.Changes = append(p.Changes, Change{Op: OpPrune, Ref: o.Ref})
		p.writes = append(p.writes, o)
	}
	return nil
}
