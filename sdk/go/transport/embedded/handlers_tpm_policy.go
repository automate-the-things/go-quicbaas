package embedded

import (
	"context"
	"fmt"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// tpmPolicyServiceName is the SDK service name of the go-xkms
// TPMPolicyService verbs (Security().TPMPolicy()).
const tpmPolicyServiceName = "quicbaas.TPMPolicy"

// tpmPolicyService returns the go-xkms TPM-policy service the node composes:
// the process-global go-xkms service (the one pkg/service hands the PIV
// service), or nil while it is not initialized. A package variable so a
// test can inject a fake service.
var tpmPolicyService = func() xkmstransport.TPMPolicyService {
	svc, err := xkmssdk.Get()
	if err != nil || svc == nil {
		return nil
	}
	return svc
}

func tpmPolicyOp(method string) string { return "embedded.tpmPolicy." + method }

// tpmPolicyAs asserts the request to the verb's request type.
func tpmPolicyAs[T any](method string, req interface{}) (*T, error) {
	r, ok := req.(*T)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(tpmPolicyOp(method),
			fmt.Sprintf("invalid request type, expected %T", (*T)(nil)))
	}
	return r, nil
}

// tpmPolicyTenant reads the tenant ID the tenant-scoped verbs take.
func tpmPolicyTenant(method string, req interface{}) (string, error) {
	id, ok := req.(string)
	if !ok || id == "" {
		return "", errors.NewInvalidInput(tpmPolicyOp(method), "tenant ID is required")
	}
	return id, nil
}

// tpmPolicyResult returns a typed response, or nil on error, so a nil
// pointer never reaches the caller as a non-nil interface.
func tpmPolicyResult[T any](resp *T, err error) (interface{}, error) {
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// tpmPolicyHandler answers a TPM-policy verb in process by calling the
// go-xkms TPMPolicyService, as the gRPC handler does over the wire. The
// transport classifies the service's error.
func tpmPolicyHandler(method string) handlerFunc {
	return func(ctx context.Context, _ service.QuicBaaS, req interface{}) (interface{}, error) {
		svc := tpmPolicyService()
		if svc == nil {
			return nil, errors.NewUnavailable(tpmPolicyOp(method), "the go-xkms service is not initialized")
		}
		callerCtx, err := tpmPolicyCaller(ctx, method, req)
		if err != nil {
			return nil, err
		}
		return routeTPMPolicy(callerCtx, svc, method, req)
	}
}

// tpmPolicyCaller returns the context the TPM-policy verbs pass to go-xkms.
// go-xkms reads the caller only from the go-qrdb identity
// (qrdbsdk.IdentityFromContext), never from the tenantctx tenant the
// embedded transport binds, and treats a context with no identity as
// platform scope (or dereferences it). So an existing go-qrdb identity is
// kept; otherwise the in-process caller is bound as an identity of the
// tenantctx tenant, so go-xkms scopes it to that tenant; and a context with
// neither is refused as unauthenticated, never sent to go-xkms.
// tpmPolicyCaller returns the context the TPM-policy verbs pass to go-xkms.
// go-xkms reads the caller only from the go-qrdb identity
// (qrdbsdk.IdentityFromContext), never from the tenantctx tenant the
// embedded transport binds, and treats a context with no identity as
// platform scope (or dereferences it). So an existing go-qrdb identity is
// kept; otherwise the in-process caller is bound as an identity of the
// tenantctx tenant, so go-xkms scopes it to that tenant; and a context with
// neither is refused as unauthenticated, never sent to go-xkms.
//
// The in-process system caller is not bound to a tenant. go-xkms binds every
// policy verb to the caller's own tenant, the system tenant's included
// (auth.OwnTenant), so a system caller whose policy request names a tenant
// is bound as an identity of that tenant: it acts in the tenant it named,
// as tenantctx.AdminTarget lets the system caller do, and as the in-process
// caller already could by naming the tenant with transport.ContextWithTenant.
// The tenant TPM-mode and vTPM verbs name no policy tenant and keep the
// system identity go-xkms requires of them. A tenant caller is never lifted:
// it stays bound to its own tenant, and go-xkms refuses another.
func tpmPolicyCaller(ctx context.Context, method string, req interface{}) (context.Context, error) {
	if qrdbsdk.IdentityFromContext(ctx) != nil {
		return ctx, nil
	}
	tenantID, ok := tenantctx.Lookup(ctx)
	if !ok || tenantID == "" {
		return nil, errors.NewUnauthorized(tpmPolicyOp(method), "the caller has no authenticated identity")
	}
	if target := tpmPolicyTargetTenant(req); tenantctx.IsSystem(tenantID) && !tenantctx.IsSystem(target) {
		tenantID = target
	}
	return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: inProcessPrincipalID, TenantID: tenantID}), nil
}

// tpmPolicyTargetTenant returns the tenant a TPM-policy request names, or ""
// for a request that names none (the tenant TPM-mode and vTPM verbs, which
// act from the system scope, and a request of the wrong type, which the
// router refuses).
func tpmPolicyTargetTenant(req interface{}) string {
	switch r := req.(type) {
	case *xkmstransport.TPMPolicyCreateRequest:
		if r != nil {
			return r.TenantID
		}
	case *xkmstransport.TPMPolicyRequest:
		if r != nil {
			return r.TenantID
		}
	case *xkmstransport.TPMPolicyListRequest:
		if r != nil {
			return r.TenantID
		}
	case *xkmstransport.TPMPolicyDeleteRequest:
		if r != nil {
			return r.TenantID
		}
	case *xkmstransport.TPMPolicyAutoUnsealRequest:
		if r != nil {
			return r.TenantID
		}
	case *xkmstransport.TPMPolicyDescriptionRequest:
		if r != nil {
			return r.TenantID
		}
	case *xkmstransport.TPMObjectPolicyRequest:
		if r != nil {
			return r.TenantID
		}
	case *xkmstransport.TPMAuthorityRotateRequest:
		if r != nil {
			return r.TenantID
		}
	}
	return ""
}

func routeTPMPolicy(ctx context.Context, svc xkmstransport.TPMPolicyService, method string, req interface{}) (interface{}, error) {
	switch method {
	case "TPMPolicyCreate":
		r, err := tpmPolicyAs[xkmstransport.TPMPolicyCreateRequest](method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.TPMPolicyCreate(ctx, r))
	case "TPMPolicyGet", "TPMPolicyUpdate", "TPMPolicyRevoke":
		r, err := tpmPolicyAs[xkmstransport.TPMPolicyRequest](method, req)
		if err != nil {
			return nil, err
		}
		switch method {
		case "TPMPolicyGet":
			return tpmPolicyResult(svc.TPMPolicyGet(ctx, r))
		case "TPMPolicyUpdate":
			// The SDK's update names a policy and re-captures every branch;
			// the branch update from signed reference values is not offered.
			return tpmPolicyResult(svc.TPMPolicyUpdate(ctx, &xkmstransport.TPMPolicyUpdateRequest{TenantID: r.TenantID, Name: r.Name}))
		default:
			return tpmPolicyResult(svc.TPMPolicyRevoke(ctx, r))
		}
	case "TPMPolicyList":
		r, err := tpmPolicyAs[xkmstransport.TPMPolicyListRequest](method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.TPMPolicyList(ctx, r))
	case "TPMPolicyVerify":
		r, err := tpmPolicyAs[xkmstransport.TPMPolicyRequest](method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.TPMPolicyVerify(ctx, r))
	case "TPMPolicyDelete":
		r, err := tpmPolicyAs[xkmstransport.TPMPolicyDeleteRequest](method, req)
		if err != nil {
			return nil, err
		}
		return nil, svc.TPMPolicyDelete(ctx, r)
	case "TPMPolicyObjects":
		r, err := tpmPolicyAs[xkmstransport.TPMPolicyRequest](method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.TPMPolicyObjects(ctx, r))
	case "TPMPolicySetAutoUnseal":
		r, err := tpmPolicyAs[xkmstransport.TPMPolicyAutoUnsealRequest](method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.TPMPolicySetAutoUnseal(ctx, r))
	case "TPMPolicySetDescription":
		r, err := tpmPolicyAs[xkmstransport.TPMPolicyDescriptionRequest](method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.TPMPolicySetDescription(ctx, r))
	case "TPMObjectPolicy":
		r, err := tpmPolicyAs[xkmstransport.TPMObjectPolicyRequest](method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.TPMObjectPolicy(ctx, r))
	case "TPMPolicyRotateAuthority":
		r, err := tpmPolicyAs[xkmstransport.TPMAuthorityRotateRequest](method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.TPMPolicyRotateAuthority(ctx, r))
	case "SetTenantTPMMode":
		r, err := tpmPolicyAs[xkmstransport.SetTenantTPMModeRequest](method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.SetTenantTPMMode(ctx, r))
	case "GetTenantTPMMode":
		id, err := tpmPolicyTenant(method, req)
		if err != nil {
			return nil, err
		}
		return tpmPolicyResult(svc.GetTenantTPMMode(ctx, id))
	case "TenantVTPMStatus", "TenantVTPMStart", "TenantVTPMStop":
		id, err := tpmPolicyTenant(method, req)
		if err != nil {
			return nil, err
		}
		switch method {
		case "TenantVTPMStatus":
			return tpmPolicyResult(svc.TenantVTPMStatus(ctx, id))
		case "TenantVTPMStart":
			return tpmPolicyResult(svc.TenantVTPMStart(ctx, id))
		default:
			return tpmPolicyResult(svc.TenantVTPMStop(ctx, id))
		}
	default:
		return nil, errors.NewUnimplemented(tpmPolicyOp(method), "unsupported TPM policy method")
	}
}
