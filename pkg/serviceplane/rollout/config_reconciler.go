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

package rollout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

var _ ServiceReader = (*serviceplane.Plane)(nil)

// ServiceReader reads a deployed service; *serviceplane.Plane is one.
type ServiceReader interface {
	Get(ctx context.Context, tenant, name string) (*serviceplane.Service, error)
}

// ConfigVersions answers the version now of the parameter at path, read in
// svc's tenant as svc's role. It never answers the value, and neither do
// its errors.
type ConfigVersions interface {
	Version(ctx context.Context, svc *serviceplane.Service, path string) (string, error)
}

// ConfigReconciler rolls a service again when a parameter it references
// with rollOnChange has changed since its active instance was launched. The
// roll is the signed release the service runs, unchanged, sent through the
// Controller: the inactive slot's launch reads the new value. A service
// never rolled out as a release has no signed release to roll and is left
// alone. A ConfigReconciler must not be copied after first use.
type ConfigReconciler struct {
	// Controller rolls the services, and its KV holds the slot records.
	Controller *Controller
	// Services reads the service a slot record is for.
	Services ServiceReader
	// Versions answers each referenced parameter's version now.
	Versions ConfigVersions

	// mu is held for a whole pass.
	mu sync.Mutex
	// tried is the fingerprint of the last roll that failed, by slot record
	// key: the same versions are not rolled again.
	tried map[string]string
}

// configRecord is a slot record whose service may be rolled again.
type configRecord struct {
	key   string
	slots Slots
}

func (r *ConfigReconciler) check() error {
	if r.Controller == nil || r.Services == nil || r.Versions == nil {
		return fmt.Errorf("%w: a config reconciler needs a controller, services and versions", ErrConfig)
	}
	if err := r.Controller.check(); err != nil {
		return err
	}
	return r.Controller.leader()
}

// Reconcile runs one pass over the services rolled out as a release and
// answers the slots of each it rolled again. A service that cannot be read,
// or whose roll fails, adds an error and the pass goes on; a roll that
// failed is not repeated until a version or the deployment changes. A
// controller that does not lead reads nothing and answers ErrNotLeader.
func (r *ConfigReconciler) Reconcile(ctx context.Context) ([]*Slots, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	records, seen, errs, err := r.scan(ctx)
	if err != nil {
		return nil, err
	}
	var out []*Slots
	for i := range records {
		if err := ctx.Err(); err != nil {
			return out, errors.Join(append(errs, err)...)
		}
		slots, err := r.reconcile(ctx, &records[i])
		if slots != nil {
			out = append(out, slots)
		}
		if err == nil {
			continue
		}
		errs = append(errs, err)
		if errors.Is(err, ErrNotLeader) && !rolledBack(err) {
			return out, errors.Join(errs...)
		}
	}
	for key := range r.tried {
		if !seen[key] {
			delete(r.tried, key)
		}
	}
	return out, errors.Join(errs...)
}

// scan answers, by key, the records of services that run a signed release
// with no rollout in flight, every key it saw, and an error for each record
// that does not decode. It only decodes: every read and roll runs after it.
func (r *ConfigReconciler) scan(ctx context.Context) (records []configRecord, seen map[string]bool, errs []error, err error) {
	seen = map[string]bool{}
	err = r.Controller.KV.Scan(ctx, keyPrefix, func(key string, value []byte) error {
		seen[key] = true
		var slots Slots
		if err := json.Unmarshal(value, &slots); err != nil {
			errs = append(errs, fmt.Errorf("%w: slot record %s: %w", ErrStore, key, err))
			return nil
		}
		if slots.Rollout == nil || !slots.Rollout.Phase.Terminal() {
			return nil
		}
		if cur := slots.Current(); cur == nil || cur.Signed == nil {
			return nil
		}
		records = append(records, configRecord{key: key, slots: slots})
		return nil
	})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	slices.SortFunc(records, func(a, b configRecord) int { return strings.Compare(a.key, b.key) })
	return records, seen, errs, nil
}

// reconcile rolls the record's service again when a parameter it follows
// has changed, and answers the slots it rolled, nil when it rolled none.
func (r *ConfigReconciler) reconcile(ctx context.Context, rec *configRecord) (*Slots, error) {
	tenant, service := rec.slots.Tenant, rec.slots.Service
	svc, err := r.Services.Get(ctx, tenant, service)
	if errors.Is(err, serviceplane.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s/%s: %w", tenant, service, err)
	}
	signed := rec.slots.Current().Signed
	if !runs(svc, &rec.slots, signed) {
		return nil, nil
	}
	changed, known, err := r.changes(ctx, svc)
	if len(changed) == 0 {
		if known {
			delete(r.tried, rec.key)
		}
		return nil, err
	}
	versions := fingerprint(svc.Generation, changed)
	if r.tried[rec.key] == versions {
		return nil, err
	}
	slots, rollErr := r.Controller.roll(ctx, tenant, signed, func(held *Slots) error {
		if cur := held.Current(); cur == nil || !sameRelease(cur.Signed, signed) {
			return fmt.Errorf("%w: %s/%s runs another release now", ErrBusy, tenant, service)
		}
		return nil
	})
	if rollErr == nil {
		return slots, err
	}
	switch {
	case rolledBack(rollErr):
		// A failed roll, whatever else the error matches.
	case errors.Is(rollErr, ErrNotLeader):
		return nil, errors.Join(err, rollErr)
	case errors.Is(rollErr, ErrBusy):
		return nil, err
	}
	if r.tried == nil {
		r.tried = map[string]string{}
	}
	r.tried[rec.key] = versions
	return nil, errors.Join(err, fmt.Errorf("%s/%s: %w", tenant, service, rollErr))
}

// changes answers each parameter svc follows whose version now is not the
// one its active instance was launched with, as path and version pairs in
// path order. A parameter with no version to compare has not changed; known
// reports whether every followed parameter was compared.
func (r *ConfigReconciler) changes(ctx context.Context, svc *serviceplane.Service) (changed []string, known bool, err error) {
	var errs []error
	known = true
	for _, path := range followedParameters(&svc.Manifest) {
		recorded := recordedVersions(svc, path)
		if len(recorded) == 0 || slices.Contains(recorded, "") {
			known = false
			continue
		}
		now, err := r.Versions.Version(ctx, svc, path)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s/%s: version of parameter %s: %w", svc.Tenant, svc.Name, path, err))
		}
		if err != nil || now == "" {
			known = false
			continue
		}
		if slices.ContainsFunc(recorded, func(v string) bool { return v != now }) {
			changed = append(changed, path, now)
		}
	}
	return changed, known, errors.Join(errs...)
}

// runs reports whether svc runs the signed release of slots' active slot,
// under the deployment the record's rollout was for.
func runs(svc *serviceplane.Service, slots *Slots, signed *serviceplane.SignedRelease) bool {
	return svc.State == serviceplane.StateRunning &&
		svc.Slot == string(slots.Active) &&
		svc.Generation == slots.Rollout.Generation &&
		svc.Release != nil && sameRelease(svc.Release.Signed, signed)
}

// sameRelease reports whether a and b sign the same release.
func sameRelease(a, b *serviceplane.SignedRelease) bool {
	return a != nil && b != nil && bytes.Equal(a.Payload, b.Payload)
}

// rolledBack reports whether err is a roll that ran and failed.
func rolledBack(err error) bool {
	return errors.Is(err, ErrRolledBack) || errors.Is(err, ErrRollback)
}

// followedParameters answers the distinct paths of m's parameter references
// with rollOnChange, sorted.
func followedParameters(m *serviceplane.Manifest) []string {
	var paths []string
	follow := func(ref *serviceplane.ParameterRef) {
		if ref != nil && ref.RollOnChange {
			paths = append(paths, ref.Path)
		}
	}
	for _, e := range m.Env {
		if e.ValueFrom != nil {
			follow(e.ValueFrom.ParameterRef)
		}
	}
	for _, v := range m.Volumes {
		follow(v.Parameters)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// recordedVersions answers the version of each reference to the parameter
// at path that svc's active instance was launched with.
func recordedVersions(svc *serviceplane.Service, path string) []string {
	var versions []string
	for _, c := range svc.Config {
		if c.Kind == orchestration.ConfigSourceParameter && c.Path == path {
			versions = append(versions, c.Version)
		}
	}
	return versions
}

// fingerprint names a roll by the deployment and the changed paths and
// versions; each part is quoted, so no two rolls share one.
func fingerprint(generation string, changed []string) string {
	parts := []string{strconv.Quote(generation)}
	for _, c := range changed {
		parts = append(parts, strconv.Quote(c))
	}
	return strings.Join(parts, " ")
}
