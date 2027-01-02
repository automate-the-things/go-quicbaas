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

package orchestration

import (
	"context"
	"errors"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Sentinel errors for tenant guard operations.
var (
	// ErrTenantAccessDenied indicates cross-tenant access was blocked.
	ErrTenantAccessDenied = errors.New("orchestration: tenant access denied")

	// ErrTenantRequired indicates tenant ID is missing from context.
	ErrTenantRequired = errors.New("orchestration: tenant ID required")

	// ErrInvalidTenantPrefix indicates a key does not have a valid tenant prefix.
	ErrInvalidTenantPrefix = errors.New("orchestration: invalid tenant prefix")
)

// TenantAccessDeniedError indicates cross-tenant access was blocked.
type TenantAccessDeniedError struct {
	RequestingTenant string
	TargetTenant     string
}

// Error implements the error interface.
func (e *TenantAccessDeniedError) Error() string {
	return ErrTenantAccessDenied.Error() + ": requesting=" + e.RequestingTenant + " target=" + e.TargetTenant
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *TenantAccessDeniedError) Unwrap() error {
	return ErrTenantAccessDenied
}

// TenantRequiredError indicates tenant ID is missing from context.
type TenantRequiredError struct {
	Operation string
}

// Error implements the error interface.
func (e *TenantRequiredError) Error() string {
	return ErrTenantRequired.Error() + ": " + e.Operation
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *TenantRequiredError) Unwrap() error {
	return ErrTenantRequired
}

// InvalidTenantPrefixError indicates a key has an invalid or cross-tenant prefix.
type InvalidTenantPrefixError struct {
	Key      string
	TenantID string
}

// Error implements the error interface.
func (e *InvalidTenantPrefixError) Error() string {
	return ErrInvalidTenantPrefix.Error() + ": key=" + e.Key + " tenant=" + e.TenantID
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *InvalidTenantPrefixError) Unwrap() error {
	return ErrInvalidTenantPrefix
}

// TenantFromContext extracts the tenant ID from the orchestration context: the
// routing tenant core's tenant routing store reads (tenantctx.RoutingTenant).
// The key is core's, so a record this package files under a tenant lands in
// that tenant's store without core importing this package.
func TenantFromContext(ctx context.Context) string {
	return tenantctx.RoutingTenant(ctx)
}

// SystemTenantID is the reserved tenant a record is filed under when the
// caller supplied none. It mirrors qrdb's system tenant, which the REST, gRPC
// and MCP transports already substitute before a request reaches the
// orchestrator, so an untenanted in-process caller and an untenanted request
// file their records in the same scope rather than in two different ones.
//
// The value is duplicated as a literal (rather than imported from
// qrdbsdk.SystemTenantID) because this package is reachable from the
// dependency-light standalone agent binary (cmd/quicbaas fleet serve ->
// pkg/fleet -> pkg/orchestration), which deliberately imports neither
// go-qrdb/sdk/go nor pkg/iam. A drift between the two literals is caught by
// TestOrchestrationSystemTenantIDMatchesQRDB in tenant_guard_test.go.
const SystemTenantID = "system"

// StorageTenant returns the tenant a durable orchestration record belongs to.
//
// Every record key begins with its owning tenant, so an empty segment would
// collapse distinct tenants' keyspaces. Callers that reach the orchestrator
// without a tenant — in-process embedded use, and unit tests — are therefore
// resolved to the system tenant, the same identifier the transports already
// substitute for an untenanted request.
func StorageTenant(ctx context.Context) string {
	if tenantID := TenantFromContext(ctx); tenantID != "" {
		return tenantID
	}
	return SystemTenantID
}

// ContextWithTenant returns a new context with the tenant ID set for
// orchestration, bound as core's routing tenant (tenantctx.WithRoutingTenant).
func ContextWithTenant(ctx context.Context, tenantID string) context.Context {
	return tenantctx.WithRoutingTenant(ctx, tenantID)
}

// TenantGuard enforces strict tenant isolation for all orchestration operations.
// Unlike other QuicBaaS services, SuperAdmin CANNOT access LLM agent data
// across tenants. This is enforced at code level, not policy level.
type TenantGuard struct {
	logger interfaces.Logger
}

// NewTenantGuard creates a new TenantGuard.
func NewTenantGuard(logger interfaces.Logger) *TenantGuard {
	return &TenantGuard{logger: logger}
}

// ValidateTenantAccess checks that the requesting tenant matches the target resource's tenant.
// Returns an error if:
//   - Tenant ID is empty (unauthenticated)
//   - Target tenant differs from requesting tenant (cross-tenant access)
func (g *TenantGuard) ValidateTenantAccess(ctx context.Context, targetTenantID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	requestingTenant := TenantFromContext(ctx)
	if requestingTenant == "" {
		return &TenantRequiredError{Operation: "ValidateTenantAccess"}
	}

	if targetTenantID == "" {
		return &TenantRequiredError{Operation: "ValidateTenantAccess (target)"}
	}

	if requestingTenant != targetTenantID {
		g.logger.Warnf("cross-tenant access blocked: requesting=%s target=%s", requestingTenant, targetTenantID)
		return &TenantAccessDeniedError{
			RequestingTenant: requestingTenant,
			TargetTenant:     targetTenantID,
		}
	}

	return nil
}

// authorizeCallerTarget refuses a request naming a tenant other than the
// authenticated caller's own, with tenantctx.Target's typed forbidden error.
//
// The caller is the tenant go-qrdb's central key holds, which every transport
// binds from the authenticated identity, and the rule is tenantctx.Target's,
// the one the orchestrator transports already apply: the system tenant gets no
// cross-tenant lift. A context that carries the authenticated identity without
// that key is a caller too, of the identity's tenant, and so is one that carries
// only an authenticated subject, of the subject's tenant: a subject without a
// tenant is refused as such an identity is. The central key and the identity
// take precedence over the subject. A context with none of the three is an
// in-process caller that stamped only the orchestration key, such as a job's
// background loop; the tenant guard governs it.
//
// A caller's routing tenant (TenantFromContext) is held to the same rule: the
// store files a record under the routing tenant when one is set, whatever
// tenant the request names.
func authorizeCallerTarget(ctx context.Context, op, tenantID string) error {
	if _, bound := tenantctx.Lookup(ctx); !bound && qrdbsdk.IdentityFromContext(ctx) == nil {
		subject, ok := auth.SubjectFromContext(ctx)
		if !ok || !subject.Authenticated {
			return nil
		}
		ctx = tenantctx.WithTenant(ctx, subject.TenantID)
	}
	if _, err := tenantctx.Target(ctx, op, tenantID); err != nil {
		return err
	}
	// An empty routing tenant names none, which Target accepts.
	_, err := tenantctx.Target(ctx, op, TenantFromContext(ctx))
	return err
}

// EnforceTenantPrefix ensures a KV key is prefixed with the tenant ID.
// Prevents agents from accessing data outside their tenant namespace.
// If the key already has the correct tenant prefix, it is returned as-is.
// If the key has no tenant prefix, the tenant prefix is prepended.
// Keys are always guaranteed to start with "tenantID/" on success.
func (g *TenantGuard) EnforceTenantPrefix(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	tenantID := TenantFromContext(ctx)
	if tenantID == "" {
		return "", &TenantRequiredError{Operation: "EnforceTenantPrefix"}
	}

	if key == "" {
		return "", &InvalidTenantPrefixError{Key: key, TenantID: tenantID}
	}

	// Reject keys containing path traversal sequences
	if strings.Contains(key, "..") {
		return "", &InvalidTenantPrefixError{Key: key, TenantID: tenantID}
	}

	prefix := tenantID + "/"

	// Key already has the correct prefix; return as-is
	if strings.HasPrefix(key, prefix) {
		return key, nil
	}

	// Always prepend the tenant prefix to guarantee namespace isolation.
	// Any key not already prefixed gets the tenant prefix added, ensuring
	// all data is stored under the calling tenant's namespace.
	return prefix + key, nil
}
