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

package tenantagent

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// IdentityEnroller is the go-qrdb principal surface; *iam.IdentityStore satisfies it.
type IdentityEnroller interface {
	EnrollTenantAgentIdentity(ctx context.Context, tenantID string, cert *x509.Certificate) (*iam.User, error)
	RevokeTenantAgentIdentity(ctx context.Context, tenantID, username string) error
}

// Compile-time interface satisfaction check.
var _ IdentityEnroller = (*iam.IdentityStore)(nil)

// HashAlgorithm is the digest every Tenant Agent signature is made over.
const HashAlgorithm = xkmssign.HashAlgorithm

// SigningKeyFor returns the go-xkms key ID tenantID's Tenant Agent signs with.
func SigningKeyFor(tenantID string) string { return "tenant-agent-signing-" + tenantID }

var (
	// ErrNotConfigured reports a Service built without a required dependency.
	ErrNotConfigured = errors.New("tenantagent: service is not configured")

	// ErrTenantRequired reports a call that named no tenant.
	ErrTenantRequired = errors.New("tenantagent: tenant is required")

	// ErrWrongTenant reports a call whose context is scoped to a tenant other
	// than the one it names.
	ErrWrongTenant = errors.New("tenantagent: context is scoped to another tenant")

	// ErrNotLeadCapable reports an appointment of an Agent, or a pool member,
	// that does not declare the lead role.
	ErrNotLeadCapable = errors.New("tenantagent: agent does not declare the lead role")

	// ErrNotAppointed reports a tenant with no Tenant Agent.
	ErrNotAppointed = errors.New("tenantagent: no Tenant Agent is appointed")

	// ErrForeignKey reports a verification against a key that is not the
	// tenant's Tenant Agent key.
	ErrForeignKey = errors.New("tenantagent: key is not this tenant's Tenant Agent key")

	// ErrBadSignature reports a signature that does not verify.
	ErrBadSignature = errors.New("tenantagent: signature does not verify")
)

// Options are the Service's dependencies; every one is required.
type Options struct {
	Catalog  orchestration.AgentCatalogStore
	Store    orchestration.TenantAgentStore
	Identity IdentityEnroller
	Keys     xkmssign.KeyOps

	// Now is the service's clock; nil is time.Now.
	Now func() time.Time
}

// Service appoints, retires and signs as a tenant's Tenant Agent.
type Service struct {
	catalog  orchestration.AgentCatalogStore
	store    orchestration.TenantAgentStore
	identity IdentityEnroller
	keys     xkmssign.KeyOps
	now      func() time.Time
}

// New returns a Service, or an error wrapping ErrNotConfigured naming the
// first missing dependency.
func New(opts Options) (*Service, error) {
	switch {
	case opts.Catalog == nil:
		return nil, fmt.Errorf("%w: Catalog is nil", ErrNotConfigured)
	case opts.Store == nil:
		return nil, fmt.Errorf("%w: Store is nil", ErrNotConfigured)
	case opts.Identity == nil:
		return nil, fmt.Errorf("%w: Identity is nil", ErrNotConfigured)
	case opts.Keys == nil:
		return nil, fmt.Errorf("%w: Keys is nil", ErrNotConfigured)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Service{catalog: opts.Catalog, store: opts.Store, identity: opts.Identity, keys: opts.Keys, now: now}, nil
}

// scope names the one tenant a call acts on. It refuses an unnamed tenant and
// a context already scoped to another, and returns ctx scoped to the tenant
// for both the orchestration stores and go-qrdb.
func (s *Service) scope(ctx context.Context, tenantID string) (context.Context, string, error) {
	tenant := strings.TrimSpace(tenantID)
	if tenant == "" {
		return nil, "", ErrTenantRequired
	}
	if scoped := orchestration.TenantFromContext(ctx); scoped != "" && scoped != tenant {
		return nil, "", fmt.Errorf("%w: context names %q, call names %q", ErrWrongTenant, scoped, tenant)
	}
	if scoped, ok := tenantctx.Lookup(ctx); ok && scoped != "" && scoped != tenant {
		return nil, "", fmt.Errorf("%w: context names %q, call names %q", ErrWrongTenant, scoped, tenant)
	}
	ctx = orchestration.ContextWithTenant(ctx, tenant)
	ctx = tenantctx.WithTenant(ctx, tenant)
	return ctx, tenant, nil
}

// AppointRequest names what a Tenant Agent appointment binds: the catalog
// Agent or pool that runs it and the certificate its principal is named by.
type AppointRequest struct {
	Agent       orchestration.AgentRef
	Certificate *x509.Certificate
}

// Appoint makes the requested Agent or pool tenantID's Tenant Agent. It
// enrolls the certificate's go-qrdb principal with the Tenant Agent role and
// stores the appointment. A tenant has one Tenant Agent: appointing a second
// principal is refused (*orchestration.TenantAgentExistsError) before anything
// is enrolled, while re-appointing the standing principal converges it and
// rebinds the Agent ref. Re-appointment changes only the Agent ref, and only
// on the record it observed; it never writes the appointment's state, and a
// retiring appointment is refused.
//
// Appoint claims the tenant's one record first, through the store's guarded
// create, which decides between concurrent callers on any node, and enrolls
// only under that claim. A failed enrollment releases only the record this
// call wrote; Appoint never revokes a principal it did not exclusively
// create. Between the claim and the enrollment the record names a principal
// that is not yet enrolled.
func (s *Service) Appoint(ctx context.Context, tenantID string, req AppointRequest) (*orchestration.TenantAgent, error) {
	ctx, tenant, err := s.scope(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if err := orchestration.RequireAgentRef(req.Agent, "agent"); err != nil {
		return nil, err
	}
	if req.Certificate == nil {
		return nil, &orchestration.InputValidationError{Field: "certificate", Message: "required"}
	}
	if err := s.requireLead(ctx, tenant, req.Agent); err != nil {
		return nil, err
	}

	principal := strings.TrimSpace(req.Certificate.Subject.CommonName)
	for range maxAppointAttempts {
		claimID, err := newClaimID()
		if err != nil {
			return nil, err
		}
		// The record is written enrolling: it may not act, and retirement
		// leaves it alone, until this call has enrolled its identity and
		// activated it.
		record := &orchestration.TenantAgent{
			Agent:        req.Agent,
			Principal:    principal,
			SigningKeyID: SigningKeyFor(tenant),
			State:        orchestration.TenantAgentEnrolling,
			ClaimID:      claimID,
		}
		err = s.store.CreateTenantAgent(ctx, tenant, record)
		if err == nil {
			// This call owns the claim, so it alone may undo it.
			user, err := s.identity.EnrollTenantAgentIdentity(ctx, tenant, req.Certificate)
			if err != nil {
				return nil, errors.Join(err, s.store.ReleaseTenantAgent(ctx, tenant, record))
			}
			if user.Username != principal {
				mismatch := fmt.Errorf("tenant agent: enrolled principal %q is not the claimed principal %q", user.Username, principal)
				return nil, errors.Join(mismatch, s.store.ReleaseTenantAgent(ctx, tenant, record))
			}
			active, err := s.store.ActivateTenantAgent(ctx, tenant, claimID)
			if err != nil {
				return nil, s.abandonClaim(ctx, tenant, record, err)
			}
			return active, nil
		}
		if !errors.Is(err, orchestration.ErrTenantAgentExists) {
			// Nothing was enrolled, so nothing is revoked.
			return nil, err
		}

		held, err := s.store.GetTenantAgent(ctx, tenant)
		switch {
		case errors.Is(err, orchestration.ErrTenantAgentUnknown):
			// Released or retired since the create: claim again.
			continue
		case err != nil:
			return nil, err
		case held.Principal != principal, held.State == orchestration.TenantAgentRetiring:
			// A retiring appointment is being revoked; it is not re-appointed
			// until retirement has finished.
			return nil, &orchestration.TenantAgentExistsError{TenantID: tenant, Principal: held.Principal}
		}

		// Re-appointment of the standing principal. A failure leaves it as it
		// was, and nothing is revoked: the principal is not this call's own.
		if _, err := s.identity.EnrollTenantAgentIdentity(ctx, tenant, req.Certificate); err != nil {
			return nil, err
		}
		// Only the Agent ref changes, and only while the record is still the
		// one observed above: its state and claim are never written here, so
		// an enrollment in flight is still the one that activates it, and an
		// activation or retirement since the read is never undone. A changed
		// record is read again, and a retiring one is refused above.
		rebound, err := s.store.RebindTenantAgent(ctx, tenant, held, req.Agent)
		switch {
		case errors.Is(err, orchestration.ErrTenantAgentUnknown), errors.Is(err, orchestration.ErrTenantAgentClaimLost):
			continue
		case err != nil:
			return nil, err
		}
		return rebound, nil
	}
	// The appointment kept changing under the call.
	return nil, &orchestration.TenantAgentExistsError{TenantID: tenant}
}

// maxAppointAttempts bounds Appoint's claim loop: each further attempt
// follows an appointment that was released or retired under the call.
const maxAppointAttempts = 3

// enrollStaleAfter is how long an appointment may stay enrolling before
// retirement takes it over: an enrollment that has not finished by then
// is taken to have been abandoned.
const enrollStaleAfter = 5 * time.Minute

// newClaimID names one appointment attempt.
func newClaimID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("tenantagent: claim id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// requireLead refuses ref unless it names an Agent declaring the lead role,
// or a pool every member of which does: a pool fails over to any member, so
// any member may end up acting. Catalog errors are returned unchanged.
func (s *Service) requireLead(ctx context.Context, tenant string, ref orchestration.AgentRef) error {
	ids := []string{ref.AgentID}
	if ref.PoolID != "" {
		pool, err := s.catalog.GetPool(ctx, tenant, ref.PoolID)
		if err != nil {
			return err
		}
		ids = pool.Agents
	}
	for _, id := range ids {
		agent, err := s.catalog.GetAgent(ctx, tenant, id)
		if err != nil {
			return err
		}
		if !agent.HasRole(orchestration.AgentRoleLead) {
			return fmt.Errorf("%w: agent %q", ErrNotLeadCapable, id)
		}
	}
	return nil
}

// Get returns tenantID's Tenant Agent appointment.
func (s *Service) Get(ctx context.Context, tenantID string) (*orchestration.TenantAgent, error) {
	ctx, tenant, err := s.scope(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return s.store.GetTenantAgent(ctx, tenant)
}

// Retire revokes tenantID's Tenant Agent principal and removes the
// appointment. It is idempotent. The principal is revoked first, so a failure
// leaves the record in place and a retry finishes the job.
func (s *Service) Retire(ctx context.Context, tenantID string) error {
	ctx, tenant, err := s.scope(ctx, tenantID)
	if err != nil {
		return err
	}
	// The record moves to retiring first, so an enrollment in flight cannot
	// activate it once its identity is revoked. A fresh enrollment is
	// refused (retryable); an abandoned one is taken over.
	held, err := s.store.BeginRetireTenantAgent(ctx, tenant, s.now().Add(-enrollStaleAfter))
	if err != nil {
		if errors.Is(err, orchestration.ErrTenantAgentUnknown) {
			return nil
		}
		return err
	}
	// A failed revocation leaves the record retiring, so a retry finishes.
	if err := s.identity.RevokeTenantAgentIdentity(ctx, tenant, held.Principal); err != nil {
		return err
	}
	return s.store.FinishRetireTenantAgent(ctx, tenant, held)
}

// abandonClaim undoes an appointment attempt whose enrolled identity could
// not be activated: it revokes the principal unless another appointment
// now holds it, and releases the record if it is still the one the
// attempt wrote. It runs even if ctx is cancelled.
func (s *Service) abandonClaim(ctx context.Context, tenant string, record *orchestration.TenantAgent, cause error) error {
	cleanup := context.WithoutCancel(ctx)
	errs := []error{cause}
	current, err := s.store.GetTenantAgent(cleanup, tenant)
	shared := err == nil && current.Principal == record.Principal && current.ClaimID != record.ClaimID
	if !shared {
		errs = append(errs, s.identity.RevokeTenantAgentIdentity(cleanup, tenant, record.Principal))
	}
	errs = append(errs, s.store.ReleaseTenantAgent(cleanup, tenant, record))
	return errors.Join(errs...)
}

// Sign signs payload with tenantID's Tenant Agent key and returns the key ID
// with the signature.
func (s *Service) Sign(ctx context.Context, tenantID string, payload []byte) (keyID string, sig []byte, err error) {
	ctx, tenant, err := s.scope(ctx, tenantID)
	if err != nil {
		return "", nil, err
	}
	held, err := s.store.GetTenantAgent(ctx, tenant)
	if err != nil {
		if errors.Is(err, orchestration.ErrTenantAgentUnknown) {
			return "", nil, fmt.Errorf("%w: %w", ErrNotAppointed, err)
		}
		return "", nil, err
	}
	if !held.IsActive() {
		// Enrolling or retiring: the appointment may not act.
		return "", nil, fmt.Errorf("%w: appointment is %s", ErrNotAppointed, held.State)
	}
	sig, err = s.keys.Sign(ctx, held.SigningKeyID, payload, HashAlgorithm, false)
	if err != nil {
		return "", nil, fmt.Errorf("tenantagent: sign with %q: %w", held.SigningKeyID, err)
	}
	return held.SigningKeyID, sig, nil
}

// Verify checks that sig is tenantID's Tenant Agent signature over payload.
// A key other than the tenant's Tenant Agent key is refused before any key
// operation.
func (s *Service) Verify(ctx context.Context, tenantID, keyID string, payload, sig []byte) error {
	ctx, tenant, err := s.scope(ctx, tenantID)
	if err != nil {
		return err
	}
	if keyID != SigningKeyFor(tenant) {
		return fmt.Errorf("%w: %q", ErrForeignKey, keyID)
	}
	ok, err := s.keys.Verify(ctx, keyID, payload, sig, HashAlgorithm)
	if err != nil {
		return fmt.Errorf("tenantagent: verify with %q: %w", keyID, err)
	}
	if !ok {
		return ErrBadSignature
	}
	return nil
}
