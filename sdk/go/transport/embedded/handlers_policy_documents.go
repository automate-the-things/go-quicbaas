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

package embedded

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// SupportsPolicyDocuments declares the policy documents service on the
// embedded transport.
func (t *Transport) SupportsPolicyDocuments() bool { return true }

var _ policydocuments.CapableTransport = (*Transport)(nil)

// PolicyDocumentsProvider is the optional facade interface that exposes the
// policy documents service. A facade without it, or one answering a nil
// Servicer, leaves the service Unavailable.
type PolicyDocumentsProvider interface {
	PolicyDocuments() documents.Servicer
}

// policyDocumentFaults maps the documents service's sentinels to SDK codes,
// in order: the first match wins.
var policyDocumentFaults = []struct {
	err  error
	code errors.ErrorCode
}{
	{documents.ErrUnavailable, errors.CodeUnavailable},
	{policy.ErrNotFound, errors.CodeNotFound},
	{policy.ErrStaleVersion, errors.CodePreconditionFailed},
	{policy.ErrWrongTenant, errors.CodeForbidden},
	{policy.ErrOwnedKind, errors.CodeForbidden},
	{policy.ErrSystemKind, errors.CodeForbidden},
	{policy.ErrTenantRequired, errors.CodeInvalidInput},
	{policy.ErrUnknownKind, errors.CodeInvalidInput},
	{policy.ErrIAMKind, errors.CodeInvalidInput},
	{policy.ErrInvalidSpec, errors.CodeInvalidInput},
	{policy.ErrInvalidDoc, errors.CodeInvalidInput},
	{policy.ErrEmptyKind, errors.CodeInvalidInput},
}

// policyDocumentError codes a documents service error; one it does not
// classify is a fault of the server.
func policyDocumentError(method string, err error) error {
	code := errors.CodeInternal
	for _, fault := range policyDocumentFaults {
		if stderrors.Is(err, fault.err) {
			code = fault.code
			break
		}
	}
	return errors.Wrap(err, code, "embedded."+policydocuments.ServiceName+"."+method, "policy documents request failed")
}

// policyDocumentsOf resolves the facade's documents service or answers
// Unavailable.
func policyDocumentsOf(svc service.QuicBaaS, method string) (documents.Servicer, error) {
	provider, ok := svc.(PolicyDocumentsProvider)
	if !ok || provider == nil {
		return nil, policyDocumentError(method, documents.ErrUnavailable)
	}
	servicer := provider.PolicyDocuments()
	if servicer == nil {
		return nil, policyDocumentError(method, documents.ErrUnavailable)
	}
	return servicer, nil
}

// policyDocumentTenant resolves the tenant a call acts in: the tenant the
// call is bound to. An omitted tenant is the bound one; a named tenant that
// differs from it is refused before the documents service is reached.
func policyDocumentTenant(ctx context.Context, method, requested string) (string, error) {
	return tenantctx.Target(ctx, "embedded."+policydocuments.ServiceName+"."+method, requested)
}

// requirePolicyDocumentPermission checks the route-equivalent permission
// (policies:read or policies:write, as the REST routes do)
// for a subject-bound call before the documents service is reached. A call
// with no bound subject is the host's own and is not checked.
func requirePolicyDocumentPermission(ctx context.Context, svc service.QuicBaaS, method string, perm qrdbsdk.Permission) error {
	resource, action, ok := strings.Cut(string(perm), ":")
	if !ok {
		return NewPermissionDeniedError(policydocuments.ServiceName, method, "malformed permission "+string(perm))
	}
	return requireSubjectPermission(ctx, svc, policydocuments.ServiceName, method, resource, action)
}

func handlePolicyDocumentPut(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*policydocuments.PutRequest)
	if !ok || r == nil {
		return nil, NewInvalidRequestTypeError(policydocuments.ServiceName, "Put", "*policydocuments.PutRequest", fmt.Sprintf("%T", req))
	}
	servicer, err := policyDocumentsOf(svc, "Put")
	if err != nil {
		return nil, err
	}
	tenantID, err := policyDocumentTenant(ctx, "Put", r.TenantID)
	if err != nil {
		return nil, err
	}
	if err := requirePolicyDocumentPermission(ctx, svc, "Put", permission.PolicyDocumentsWrite); err != nil {
		return nil, err
	}
	signed, err := servicer.Put(ctx, tenantID, policy.Document{
		Kind: policy.Kind(r.Kind), Name: r.Name, Version: r.Version, Spec: r.Spec,
	})
	if err != nil {
		return nil, policyDocumentError("Put", err)
	}
	out := policyDocumentFromDomain(signed.Document)
	out.KeyID = signed.KeyID
	return out, nil
}

func handlePolicyDocumentGet(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*policydocuments.GetRequest)
	if !ok || r == nil {
		return nil, NewInvalidRequestTypeError(policydocuments.ServiceName, "Get", "*policydocuments.GetRequest", fmt.Sprintf("%T", req))
	}
	servicer, err := policyDocumentsOf(svc, "Get")
	if err != nil {
		return nil, err
	}
	tenantID, err := policyDocumentTenant(ctx, "Get", r.TenantID)
	if err != nil {
		return nil, err
	}
	if err := requirePolicyDocumentPermission(ctx, svc, "Get", permission.PolicyDocumentsRead); err != nil {
		return nil, err
	}
	doc, err := servicer.Get(ctx, tenantID, policy.Kind(r.Kind), r.Name)
	if err != nil {
		return nil, policyDocumentError("Get", err)
	}
	return policyDocumentFromDomain(doc), nil
}

func policyDocumentFromDomain(d policy.Document) *policydocuments.Document {
	return &policydocuments.Document{
		Tenant: d.Tenant, Kind: string(d.Kind), Name: d.Name, Version: d.Version, Spec: d.Spec,
	}
}
