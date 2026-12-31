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

// Package tenantpolicy gives the orchestrator each tenant's sandbox, trust,
// sandbox-network, mount, lifecycle, communication and spend policy from the tenant's signed policy documents in its
// go-qrdb store, verified through the policy engine on every read. An override can only
// tighten the server's policy (orchestration.ResolveSandboxMode and
// ResolveTrustLevel decide that); a document that cannot be read or verified is
// an error, never a missing override.
package tenantpolicy

import (
	"context"
	"errors"
	"fmt"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/communication"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/lifecycle"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/mount"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/network"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/spend"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/trust"
)

// DocumentName names the one document per tenant of each kind this package
// reads.
const DocumentName = "default"

// ErrNoStore is New's answer for a nil store.
var ErrNoStore = errors.New("tenantpolicy: no policy store")

// ErrUnverifiable is the lookup error of an Unverified provider for a tenant
// that has a document stored: the node cannot verify it, so the spawn is
// refused rather than run under the server policy alone.
var ErrUnverifiable = errors.New("tenantpolicy: a signed policy document is stored, but this node has no KMS to verify it")

// Provider answers the orchestrator's tenant sandbox and trust overrides from
// the signed policy store.
type Provider struct {
	store *policy.Store
	// presence, set only on an Unverified provider, is read for whether a
	// document is stored; its contents are never trusted.
	presence qrdbsdk.TenantStoreResolver
}

// NewUnverified returns a Provider for a node that cannot verify documents
// (KMS disabled): a confirmed absence defers to the server policy, and a
// stored document, or a store that cannot be read, refuses the spawn.
func NewUnverified(stores qrdbsdk.TenantStoreResolver) (*Provider, error) {
	if stores == nil {
		return nil, ErrNoStore
	}
	return &Provider{presence: stores}, nil
}

var (
	_ orchestration.TenantPolicyProvider       = (*Provider)(nil)
	_ orchestration.TenantTrustPolicyProvider  = (*Provider)(nil)
	_ orchestration.TenantPolicyLookup         = (*Provider)(nil)
	_ orchestration.TenantSandboxNetworkLookup = (*Provider)(nil)
	_ orchestration.TenantMountLookup          = (*Provider)(nil)
	_ orchestration.TenantCommandLookup        = (*Provider)(nil)
	_ orchestration.TenantCommunicationLookup  = (*Provider)(nil)
	_ orchestration.TenantSpendLookup          = (*Provider)(nil)
)

// New returns a Provider reading from store.
func New(store *policy.Store) (*Provider, error) {
	if store == nil {
		return nil, ErrNoStore
	}
	return &Provider{store: store}, nil
}

// read returns the tenant's verified document of kind, or nil, nil when the
// tenant has none (or no tenant is named).
func (p *Provider) read(ctx context.Context, tenantID string, kind policy.Kind) (*policy.Loaded, error) {
	if tenantID == "" {
		return nil, nil
	}
	if p.store == nil {
		present, err := policy.Present(ctx, p.presence, tenantID, kind, DocumentName)
		if err != nil {
			return nil, err
		}
		if present {
			return nil, fmt.Errorf("%w: %s/%s", ErrUnverifiable, kind, DocumentName)
		}
		return nil, nil
	}
	l, err := p.store.Get(ctx, tenantID, kind, DocumentName)
	if errors.Is(err, policy.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return l, nil
}

// LookupSandboxPolicy returns the tenant's signed sandbox override, nil, nil
// when it has none, or the error that kept it from being read or verified.
func (p *Provider) LookupSandboxPolicy(ctx context.Context, tenantID string) (*orchestration.SandboxPolicy, error) {
	l, err := p.read(ctx, tenantID, policy.KindSandbox)
	if err != nil || l == nil {
		return nil, err
	}
	sp, err := sandbox.ParseSpec(l.Document().Spec)
	if err != nil {
		return nil, err
	}
	return &sp, nil
}

// LookupTrustPolicy returns the tenant's signed trust override, nil, nil when
// it has none, or the error that kept it from being read or verified.
func (p *Provider) LookupTrustPolicy(ctx context.Context, tenantID string) (*orchestration.TrustPolicy, error) {
	l, err := p.read(ctx, tenantID, policy.KindTrust)
	if err != nil || l == nil {
		return nil, err
	}
	tp, err := trust.ParseSpec(l.Document().Spec)
	if err != nil {
		return nil, err
	}
	return &tp, nil
}

// LookupSpendLimits returns the limits of the tenant's signed spend document,
// nil, nil when it has none, or the error that kept it from being read or
// verified.
func (p *Provider) LookupSpendLimits(ctx context.Context, tenantID string) (*orchestration.SpendLimits, error) {
	l, err := p.read(ctx, tenantID, policy.KindSpend)
	if err != nil || l == nil {
		return nil, err
	}
	limits, err := spend.ParseSpec(l.Document().Spec)
	if err != nil {
		return nil, err
	}
	return &limits, nil
}

// DecideSandboxNetwork decides effective, the network the operator resolved
// for a spawn, against the tenant's signed sandbox-network document through
// the engine's sandbox-network evaluator. It returns nil, nil when the tenant
// has no such document, and the error that kept a stored one from being read
// or verified otherwise.
func (p *Provider) DecideSandboxNetwork(ctx context.Context, tenantID string, effective orchestration.SandboxNetwork, requested string) (*orchestration.SandboxNetworkDecision, error) {
	if tenantID == "" {
		return nil, nil
	}
	if p.store == nil {
		// read answers presence for an Unverified provider: nil, nil for a
		// confirmed absence, ErrUnverifiable for a stored document.
		_, err := p.read(ctx, tenantID, policy.KindNetwork)
		return nil, err
	}
	d, err := p.store.Evaluate(ctx, tenantID, policy.KindNetwork, DocumentName, network.Request{Effective: effective, Requested: requested})
	if errors.Is(err, policy.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &orchestration.SandboxNetworkDecision{Allow: d.Allow, Reason: d.Reason}, nil
}

// DecideMounts decides the mounts of one spawn request field against the
// tenant's signed mount document through the engine's mount evaluator, which
// authorizes them under the daemon's policy narrowed to the roots the
// document keeps. It returns nil, nil when the tenant has no such document,
// and the error that kept a stored one from being read or verified otherwise.
func (p *Provider) DecideMounts(ctx context.Context, tenantID string, daemon *orchestration.MountPolicy, storageTenant, field string, mounts []orchestration.ContainerMount) (*orchestration.MountDecision, error) {
	if tenantID == "" {
		return nil, nil
	}
	if p.store == nil {
		_, err := p.read(ctx, tenantID, policy.KindMount)
		return nil, err
	}
	d, err := p.store.Evaluate(ctx, tenantID, policy.KindMount, DocumentName, mount.Request{
		Daemon: daemon, TenantID: storageTenant, Field: field, Mounts: mounts,
	})
	if errors.Is(err, policy.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &orchestration.MountDecision{Allow: d.Allow, Reason: d.Reason}, nil
}

// SandboxPolicy satisfies orchestration.TenantPolicyProvider. The orchestrator
// asks through TenantPolicyLookup; this exists only for the interface, and it
// fails closed: a document that cannot be read or verified gives the strictest
// policy.
func (p *Provider) SandboxPolicy(tenantID string) *orchestration.SandboxPolicy {
	sp, err := p.LookupSandboxPolicy(context.Background(), tenantID)
	if err != nil {
		strictest := orchestration.SandboxPolicyRequired
		return &strictest
	}
	return sp
}

// TrustPolicy satisfies orchestration.TenantTrustPolicyProvider. The
// orchestrator asks through TenantPolicyLookup; this exists only for the
// interface, and it fails closed: a document that cannot be read or verified
// gives the strictest policy.
func (p *Provider) TrustPolicy(tenantID string) *orchestration.TrustPolicy {
	tp, err := p.LookupTrustPolicy(context.Background(), tenantID)
	if err != nil {
		strictest := orchestration.TrustPolicyMeasured
		return &strictest
	}
	return tp
}

// DecideCommand decides a criterion command against the tenant's signed
// lifecycle document through the engine's lifecycle evaluator, which checks
// the daemon's allowlist and then the document's. It returns nil, nil when
// the tenant has no such document, and the error that kept a stored one from
// being read or verified otherwise.
func (p *Provider) DecideCommand(ctx context.Context, tenantID string, daemon orchestration.JobLifecyclePolicy, criterion, command string) (*orchestration.CommandDecision, error) {
	if tenantID == "" {
		return nil, nil
	}
	if p.store == nil {
		// read answers presence for an Unverified provider: nil, nil for a
		// confirmed absence, ErrUnverifiable for a stored document.
		_, err := p.read(ctx, tenantID, policy.KindLifecycle)
		return nil, err
	}
	d, err := p.store.Evaluate(ctx, tenantID, policy.KindLifecycle, DocumentName, lifecycle.Request{Daemon: daemon, Criterion: criterion, Command: command})
	if errors.Is(err, policy.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &orchestration.CommandDecision{Allow: d.Allow, Reason: d.Reason}, nil
}

// DecideCommunication decides an inter-agent message against the tenant's
// signed communication document through the engine's communication
// evaluator. It returns nil, nil when the tenant has no such document, and
// the error that kept a stored one from being read or verified otherwise.
func (p *Provider) DecideCommunication(ctx context.Context, tenantID, from, to, action string) (*orchestration.CommunicationDecision, error) {
	if tenantID == "" {
		return nil, nil
	}
	if p.store == nil {
		// read answers presence for an Unverified provider: nil, nil for a
		// confirmed absence, ErrUnverifiable for a stored document.
		_, err := p.read(ctx, tenantID, policy.KindCommunication)
		return nil, err
	}
	d, err := p.store.Evaluate(ctx, tenantID, policy.KindCommunication, DocumentName, communication.Request{From: from, To: to, Action: action})
	if errors.Is(err, policy.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &orchestration.CommunicationDecision{Allow: d.Allow, Reason: d.Reason}, nil
}
