// Package approval opens a plugin's ports on the host's listener from the
// signed list the system Admin approved, and from nothing else (SPEC row
// plugin-ingress, docs/plans/3842.md slice approved-list).
//
// The list is a policy document of kind workload-network, stored in the system
// tenant under a name of the package's own. The Gate reads it through the
// policy engine, which verifies it on every read. A port the document does not
// list, and every port of a document that is absent, does not verify or cannot
// be read, is refused with a typed error and an audit record, and is closed if
// it was open.
package approval

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginingress"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/workloadnetwork"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

var (
	// ErrNotApproved: the approved list does not open the endpoint. Every
	// RefusedError is one.
	ErrNotApproved = errors.New("pluginingress: port is not approved")
	// ErrInvalidGate: New was given an incomplete Config.
	ErrInvalidGate = errors.New("pluginingress: invalid approval gate")
)

// Documents decides an input against a tenant's stored policy document, which
// it verifies first. *policy.Store and *documents.Service do.
type Documents interface {
	Evaluate(ctx context.Context, tenant string, kind policy.Kind, name string, input any) (policy.Decision, error)
}

// Refusal is the audit record of one endpoint the Gate refused.
type Refusal struct {
	// Document is the name of the approved list in the system tenant.
	Document string
	Endpoint pluginingress.Endpoint
	Reason   string
}

// Auditor writes the audit record of a refusal.
type Auditor interface {
	RecordRefusal(ctx context.Context, r Refusal) error
}

// RefusedError is the refusal of one endpoint. It is ErrNotApproved, and also
// the policy engine's error when the list could not be used
// (policy.ErrNotFound, policy.ErrBadSignature and the rest).
type RefusedError struct {
	Refusal
	Err error
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("%v: %s by %s/%s: %s", ErrNotApproved, e.Endpoint, policy.KindWorkloadNetwork, e.Document, e.Reason)
}

// Unwrap answers ErrNotApproved and the engine's error, if any.
func (e *RefusedError) Unwrap() []error {
	if e.Err == nil {
		return []error{ErrNotApproved}
	}
	return []error{ErrNotApproved, e.Err}
}

// Config is what a Gate needs; every field but the unit's labels is required.
type Config struct {
	// Host holds the unit's listeners. The Gate decides all of its
	// endpoints, so a Host has one Gate and is not applied to directly.
	Host *pluginingress.Host
	Docs Documents
	// Auditor receives every refusal.
	Auditor Auditor
	// Document names the package's approved list in the system tenant.
	Document string
	// Unit is the unit the ports are for, stated as its instance record states
	// it, tenant included. The list selects units of the system tenant only, so
	// a unit of any other tenant, or of none, is refused every endpoint.
	Unit workloadnetwork.Unit
}

// Gate opens on one Host the endpoints one approved list holds.
type Gate struct {
	cfg Config
	// mu makes a decision and its effect on the Host one step, so that an
	// older decision never lands after a newer one.
	mu sync.Mutex
}

// New returns a Gate that has opened nothing.
func New(cfg Config) (*Gate, error) {
	switch {
	case cfg.Host == nil:
		return nil, fmt.Errorf("%w: no host", ErrInvalidGate)
	case cfg.Docs == nil:
		return nil, fmt.Errorf("%w: no policy documents", ErrInvalidGate)
	case cfg.Auditor == nil:
		return nil, fmt.Errorf("%w: no auditor", ErrInvalidGate)
	case cfg.Document == "":
		return nil, fmt.Errorf("%w: no document name", ErrInvalidGate)
	}
	return &Gate{cfg: cfg}, nil
}

// Apply makes the Host's open endpoints those of the list that the approved
// document holds now. Each endpoint is decided on its own: a refused one is
// closed if it was open, audited and returned as a RefusedError, and the
// approved ones are open all the same. An empty list closes every endpoint.
//
// Endpoints that are no longer listed or approved are closed first, so they are
// closed even when an approved endpoint then cannot be opened.
//
// Call it again when the document changes: an endpoint stays open until then.
func (g *Gate) Apply(ctx context.Context, list []pluginingress.Endpoint) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	var (
		approved []pluginingress.Endpoint
		errs     []error
	)
	allowed := make(map[pluginingress.Endpoint]struct{}, len(list))
	for _, ep := range list {
		ep.Addr = netip.AddrPortFrom(ep.Addr.Addr().Unmap(), ep.Addr.Port())
		if refused := g.decide(ctx, ep); refused != nil {
			errs = append(errs, refused)
			// The record is written even when the caller has gone.
			if err := g.cfg.Auditor.RecordRefusal(context.WithoutCancel(ctx), refused.Refusal); err != nil {
				errs = append(errs, fmt.Errorf("pluginingress: audit the refusal of %s: %w", ep, err))
			}
			continue
		}
		approved = append(approved, ep)
		allowed[ep] = struct{}{}
	}

	var keep []pluginingress.Endpoint
	for _, ep := range g.cfg.Host.Endpoints() {
		if _, ok := allowed[ep]; ok {
			keep = append(keep, ep)
		}
	}
	if err := g.cfg.Host.Apply(keep); err != nil {
		return errors.Join(append(errs, fmt.Errorf("pluginingress: close the endpoints not approved: %w", err))...)
	}
	if err := g.cfg.Host.Apply(approved); err != nil {
		errs = append(errs, fmt.Errorf("pluginingress: open the approved endpoints: %w", err))
	}
	return errors.Join(errs...)
}

// decide asks the engine for one endpoint; nil means the list opens it.
func (g *Gate) decide(ctx context.Context, ep pluginingress.Endpoint) *RefusedError {
	d, err := g.cfg.Docs.Evaluate(ctx, tenantctx.SystemTenantID, policy.KindWorkloadNetwork, g.cfg.Document, workloadnetwork.Listener{
		Unit:     g.cfg.Unit,
		Protocol: strings.ToUpper(string(ep.Protocol)),
		Port:     int(ep.Addr.Port()),
		IPv6:     ep.Addr.Addr().Is6(),
	})
	switch {
	case err != nil:
		return &RefusedError{Refusal: Refusal{Document: g.cfg.Document, Endpoint: ep, Reason: err.Error()}, Err: err}
	case !d.Allow:
		return &RefusedError{Refusal: Refusal{Document: g.cfg.Document, Endpoint: ep, Reason: d.Reason}}
	}
	return nil
}
