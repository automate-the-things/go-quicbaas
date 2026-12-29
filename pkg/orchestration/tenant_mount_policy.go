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

package orchestration

import (
	"context"
	"fmt"

	mountpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/mount"
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// MountDecision is a tenant's signed mount policy's answer for the mounts of
// one spawn request field.
type MountDecision struct {
	// Allow reports whether every mount is inside a root the tenant keeps.
	Allow bool

	// Reason is the policy's explanation, for the denial message.
	Reason string
}

// TenantMountLookup decides a spawn's host mounts against the tenant's signed
// mount policy, which keeps a subset of the daemon's allowed roots. daemon is
// the operator's policy the document narrows, and storageTenant the tenant
// whose projects root the mounts are checked against. A nil decision with a
// nil error means the tenant has no mount policy and the daemon's policy
// stands; an error refuses the spawn, since a policy that cannot be read or
// verified is never treated as no policy.
type TenantMountLookup interface {
	DecideMounts(ctx context.Context, tenantID string, daemon *mountpolicy.MountPolicy, storageTenant, field string, mounts []container.ContainerMount) (*MountDecision, error)
}

// TenantMountDeniedError reports a spawn mount the operator's policy admits
// and the tenant's signed mount policy does not: the document keeps only some
// of the daemon's roots. A tenant policy only narrows; it never adds a root.
type TenantMountDeniedError struct {
	// Field is the request field that carried the mount.
	Field string

	// Reason is the tenant policy's explanation.
	Reason string
}

// Error implements the error interface.
func (e *TenantMountDeniedError) Error() string {
	return "mount on " + e.Field + " not permitted by the tenant's mount policy: " + e.Reason
}

// authorizeMounts authorizes the mounts of one spawn request field: the
// daemon's mount policy first, then, when the registered tenant policy
// provider can answer, the tenant's signed mount policy.
func (s *agentServiceImpl) authorizeMounts(ctx context.Context, storageTenant, field string, mounts []container.ContainerMount) error {
	if err := s.mountPolicy.Authorize(storageTenant, field, mounts); err != nil {
		return err
	}
	lookup, ok := s.tenantPolicies.(TenantMountLookup)
	if !ok {
		return nil
	}
	decision, err := lookup.DecideMounts(ctx, TenantFromContext(ctx), s.mountPolicy, storageTenant, field, mounts)
	if err != nil {
		return fmt.Errorf("orchestration: tenant mount policy: %w", err)
	}
	if decision == nil || decision.Allow {
		return nil
	}
	return &TenantMountDeniedError{Field: field, Reason: decision.Reason}
}
