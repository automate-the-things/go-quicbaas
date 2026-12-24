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

package service

import (
	"context"
	stderrors "errors"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
)

// The service plane keeps a deployed service's credentials under the
// tenant's services/<name>/ (serviceplane/grants.SecretPrefix), and its
// secrets grant binds that prefix to the service's workload identity: the
// record at services/<name>/binding names the SPIFFE ID in its bound_to
// metadata. The secrets service enforces the binding on every verb, so the
// tenant's other principals, secrets:read or not, never reach a service's
// SVID or TLS key.
const (
	serviceSecretsPrefix = "services/"
	serviceBindingKey    = "binding"
	serviceBindingMeta   = "bound_to"
)

// servicePlaneKeys are the secrets the plane itself writes under a
// service's prefix; the bound workload reads them but never writes them.
var servicePlaneKeys = map[string]bool{serviceBindingKey: true, "svid": true, "tls": true}

// secretsWriteVerbs are the secrets verbs that change a secret.
var secretsWriteVerbs = map[string]bool{
	"StoreSecret": true, "EnsureSecret": true, "DeleteSecret": true, "RollbackSecret": true,
	"RotateSecret": true, "SetRotationPolicy": true, "UpdateSecretStatus": true,
}

// serviceSecretName splits a tenant-relative secret ID under services/ into
// the service name and the path below it.
func serviceSecretName(secretID string) (name, rel string, ok bool) {
	rest, under := strings.CutPrefix(strings.TrimLeft(secretID, "/"), serviceSecretsPrefix)
	if !under {
		return "", "", false
	}
	name, rel, _ = strings.Cut(rest, "/")
	return name, rel, name != ""
}

// serviceBindingScope names the tenant and tenant-relative ID a binding
// check runs against. A system-tenant caller addresses every tenant's
// secrets by their storage path, so tenant/<t>/services/<name>/... from it
// is checked as tenant <t>'s services/<name>/..., exactly as a caller of
// tenant <t> is.
func serviceBindingScope(tenantID, secretID string) (string, string) {
	if !qrdbsdk.IsSystemTenant(tenantID) {
		return tenantID, secretID
	}
	rest, under := strings.CutPrefix(strings.TrimLeft(secretID, "/"), secretsTenantPrefix)
	if !under {
		return tenantID, secretID
	}
	owner, id, ok := strings.Cut(rest, secretsTenantSeparator)
	if !ok || owner == "" {
		return tenantID, secretID
	}
	return owner, id
}

// enforceServiceBinding refuses a verb on a secret under services/<name>/
// unless the caller is the workload the service's binding names, or an
// in-process system call. A write of a key the plane manages (the binding,
// the SVID, the TLS certificate) is refused to the workload too.
//
// A prefix with no binding is ordinary tenant data: a tenant's own
// services/<name>/... secret, made before the plane deployed that name or
// left after an undeploy, stays readable and deletable under the normal
// secrets RBAC and tenant checks, so the plane being off never locks it out
// and a later deploy can find it vacant. Only the plane's own keys
// (servicePlaneKeys) stay refused there, read or write: the plane writes
// the binding before any credential and revokes it last, so an svid or tls
// under an unbound prefix was never the plane's, and a tenant must not plant
// one there for a later deploy or a workload to trust. secretID is
// tenant-relative.
func (s *secretsService) enforceServiceBinding(ctx context.Context, tenantID, secretID, operation string, write bool) error {
	tenantID, secretID = serviceBindingScope(tenantID, secretID)
	name, rel, ok := serviceSecretName(secretID)
	if !ok || auth.IsSystemContext(ctx) {
		return nil
	}
	op := "secrets." + operation
	bound, err := s.serviceBoundTo(ctx, tenantID, name)
	if err != nil {
		return err
	}
	if bound == "" {
		// rel is "" for the prefix itself (a listing): that is tenant data.
		if key, _, _ := strings.Cut(rel, "/"); servicePlaneKeys[key] {
			return NewError(errors.ErrForbidden, op, "services/"+name+"/"+key+" is reserved for the service plane")
		}
		return nil
	}
	if auth.PrincipalFromContext(ctx) != bound {
		return NewError(errors.ErrForbidden, op, "services/"+name+"/ is bound to the service's own workload")
	}
	if write && servicePlaneKeys[strings.TrimSuffix(rel, "/")] {
		return NewError(errors.ErrForbidden, op, "services/"+name+"/"+rel+" is written by the service plane only")
	}
	return nil
}

// serviceBoundTo returns the workload the binding of the tenant's service
// name names, or "" when it has none. A read failure other than absence
// is returned, so the check fails closed.
func (s *secretsService) serviceBoundTo(ctx context.Context, tenantID, name string) (string, error) {
	path := secretsTenantScopedID(tenantID, serviceSecretsPrefix+name+"/"+serviceBindingKey)
	_, meta, err := s.secretsManager.Get(ctx, path)
	if err != nil {
		if secretLookupCode(err) == errors.ErrNotFound {
			return "", nil
		}
		if sealRefusal(err) {
			// Without a seal the binding cannot be read, but its versions can
			// be listed. A service that never had one is unbound. Any version,
			// also a deleted one, keeps the refusal.
			versions, listErr := s.secretsManager.ListVersions(ctx, path)
			if stderrors.Is(listErr, secrets.ErrSecretNotFound) || (listErr == nil && len(versions) == 0) {
				return "", nil
			}
		}
		return "", &errors.QBError{Code: secretLookupCode(err), Op: "secrets.binding", Err: err}
	}
	return meta[serviceBindingMeta], nil
}

// serviceBindingVisible reports whether a listing may show the caller the
// tenant-scoped path: one under services/<name>/ only to its bound workload.
// err is set only when the binding could not be read (not for a refusal),
// so a watch can tell "hidden" from "unknown this tick".
func (s *secretsService) serviceBindingVisible(ctx context.Context, tenantID, scopedPath string) (bool, error) {
	err := s.enforceServiceBinding(ctx, tenantID, secretsTenantStripID(tenantID, scopedPath), "list", false)
	switch {
	case err == nil:
		return true, nil
	case errors.Code(err) == errors.ErrForbidden:
		return false, nil
	default:
		return false, err
	}
}

// serviceBindingListable reports whether a listing shows the path; a binding
// that could not be read hides it.
func (s *secretsService) serviceBindingListable(ctx context.Context, tenantID, scopedPath string) bool {
	visible, err := s.serviceBindingVisible(ctx, tenantID, scopedPath)
	return visible && err == nil
}
