package embedded

import (
	"context"
	stderrors "errors"
	"reflect"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-xkms/pkg/xkms"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestTPMPolicy_Embedded_EveryVerbIsRouted proves each TPM-policy verb is
// routed to the go-xkms TPMPolicyService's method of the same name, and a
// request of the wrong type is refused naming the method.
func TestTPMPolicy_Embedded_EveryVerbIsRouted(t *testing.T) {
	fake := &fakeTPMPolicyService{}
	withTPMPolicyService(t, fake)
	tr := newPIVTransport(t, nil)
	named := &xkmstransport.TPMPolicyRequest{Name: "policy-a"}
	for _, tc := range []struct {
		method string
		req    interface{}
	}{
		{"TPMPolicyCreate", &xkmstransport.TPMPolicyCreateRequest{Name: "policy-a"}},
		{"TPMPolicyGet", named},
		{"TPMPolicyList", &xkmstransport.TPMPolicyListRequest{}},
		{"TPMPolicyUpdate", &xkmstransport.TPMPolicyUpdateRequest{Name: "policy-a"}},
		{"TPMPolicyRevoke", named},
		{"TPMPolicyVerify", named},
		{"TPMPolicyDelete", &xkmstransport.TPMPolicyDeleteRequest{Name: "policy-a"}},
		{"TPMPolicyObjects", named},
		{"TPMPolicySetAutoUnseal", &xkmstransport.TPMPolicyAutoUnsealRequest{Name: "policy-a"}},
		{"TPMPolicySetDescription", &xkmstransport.TPMPolicyDescriptionRequest{Name: "policy-a"}},
		{"TPMObjectPolicy", &xkmstransport.TPMObjectPolicyRequest{KeyID: "key-a", Kind: "sealed"}},
		{"TPMPolicyRotateAuthority", &xkmstransport.TPMAuthorityRotateRequest{}},
		{"GetTenantTPMMode", "tenant-a"},
		{"SetTenantTPMMode", &xkmstransport.SetTenantTPMModeRequest{TenantID: "tenant-a", Mode: "vtpm"}},
		{"TenantVTPMStatus", "tenant-a"},
		{"TenantVTPMStart", "tenant-a"},
		{"TenantVTPMStop", "tenant-a"},
	} {
		if _, ok := unaryHandlers[tpmPolicyServiceName+"/"+tc.method]; !ok {
			t.Errorf("%s: not routed", tc.method)
			continue
		}
		fake.called = ""
		if _, err := tr.Request(context.Background(), tpmPolicyServiceName, tc.method, tc.req); err != nil {
			t.Errorf("%s: %v", tc.method, err)
			continue
		}
		if fake.called != tc.method {
			t.Errorf("%s: service got %q", tc.method, fake.called)
		}
		// A request of the wrong type is refused before the service.
		_, err := tr.Request(context.Background(), tpmPolicyServiceName, tc.method, 42)
		if !errors.IsInvalidInput(err) || !strings.Contains(err.Error(), tc.method) {
			t.Errorf("%s: wrong request type: got %v, want invalid input naming the method", tc.method, err)
		}
	}
}

// TestTPMPolicy_Embedded_UpdateReturnsBranchesAndPCRValues proves a
// TPMPolicyUpdate reaches the go-xkms service with the caller's request and
// returns the re-captured policy, branches and PCR values intact.
func TestTPMPolicy_Embedded_UpdateReturnsBranchesAndPCRValues(t *testing.T) {
	want := &xkmstransport.TPMPolicy{
		Name:     "policy-a",
		TenantID: "tenant-a",
		Branches: []xkmstransport.TPMPolicyBranch{{
			Conditions: []xkmstransport.TPMPolicyCondition{{
				Type:      "pcr",
				Bank:      "sha256",
				PCRs:      []uint{0, 7},
				PCRValues: map[uint]string{0: "aa11", 7: "bb22"},
				PCRDigest: "cc33",
			}},
			Approved: true,
		}},
		Approved: true,
		Epoch:    3,
	}
	fake := &fakeTPMPolicyService{policy: want}
	withTPMPolicyService(t, fake)
	tr := newPIVTransport(t, nil)

	resp, err := tr.Request(context.Background(), tpmPolicyServiceName, "TPMPolicyUpdate",
		&xkmstransport.TPMPolicyUpdateRequest{TenantID: "tenant-a", Name: "policy-a"})
	if err != nil {
		t.Fatalf("TPMPolicyUpdate: %v", err)
	}
	if fake.lastReq == nil || fake.lastReq.TenantID != "tenant-a" || fake.lastReq.Name != "policy-a" {
		t.Fatalf("service got request %+v", fake.lastReq)
	}
	got, ok := resp.(*xkmstransport.TPMPolicy)
	if !ok {
		t.Fatalf("response is %T, want *TPMPolicy", resp)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("policy = %+v, want %+v", got, want)
	}
}

// TestTPMPolicy_Embedded_ServiceErrorAndUninitialized proves the service's
// error reaches the caller and a node without go-xkms answers Unavailable.
func TestTPMPolicy_Embedded_ServiceErrorAndUninitialized(t *testing.T) {
	fake := &fakeTPMPolicyService{err: stderrors.New("policy not found")}
	withTPMPolicyService(t, fake)
	tr := newPIVTransport(t, nil)
	req := &xkmstransport.TPMPolicyUpdateRequest{Name: "policy-a"}
	if _, err := tr.Request(context.Background(), tpmPolicyServiceName, "TPMPolicyUpdate", req); err == nil ||
		!strings.Contains(err.Error(), "policy not found") {
		t.Fatalf("service error: got %v", err)
	}

	tpmPolicyService = func() xkmstransport.TPMPolicyService { return nil }
	if _, err := tr.Request(context.Background(), tpmPolicyServiceName, "TPMPolicyUpdate", req); !errors.IsUnavailable(err) {
		t.Fatalf("uninitialized: got %v, want unavailable", err)
	}
}

// TestTPMPolicy_Embedded_NoIdentityIsUnauthorized: a context with neither a
// go-qrdb identity nor a tenantctx tenant is refused as unauthenticated and
// never reaches go-xkms.
func TestTPMPolicy_Embedded_NoIdentityIsUnauthorized(t *testing.T) {
	fake := &fakeTPMPolicyService{}
	withTPMPolicyService(t, fake)
	_, err := tpmPolicyHandler("GetTenantTPMMode")(context.Background(), nil, "tenant-b")
	if errors.Code(err) != errors.CodeUnauthorized {
		t.Fatalf("no identity: got %v, want unauthorized", err)
	}
	if fake.called != "" {
		t.Fatalf("go-xkms was called (%s) without an identity", fake.called)
	}
}

// ctxTPMPolicyService records the context go-xkms is called with.
type ctxTPMPolicyService struct {
	*fakeTPMPolicyService
	ctx context.Context
}

func (c *ctxTPMPolicyService) GetTenantTPMMode(ctx context.Context, id string) (*xkmstransport.TenantTPMModeResponse, error) {
	c.ctx = ctx
	return c.fakeTPMPolicyService.GetTenantTPMMode(ctx, id)
}

// TestTPMPolicy_Embedded_TenantCallerCarriesIdentity: a tenant-a embedded
// caller reaches go-xkms with a go-qrdb identity of tenant-a, and an identity
// already on the context is kept.
func TestTPMPolicy_Embedded_TenantCallerCarriesIdentity(t *testing.T) {
	fake := &ctxTPMPolicyService{fakeTPMPolicyService: &fakeTPMPolicyService{}}
	withTPMPolicyService(t, fake)
	tr := newPIVTransport(t, nil)
	ctx := transport.ContextWithTenant(context.Background(), "tenant-a")
	if _, err := tr.Request(ctx, tpmPolicyServiceName, "GetTenantTPMMode", "tenant-a"); err != nil {
		t.Fatalf("GetTenantTPMMode: %v", err)
	}
	id := qrdbsdk.IdentityFromContext(fake.ctx)
	if id == nil || id.TenantID != "tenant-a" || id.Subject != inProcessPrincipalID {
		t.Fatalf("identity seen by go-xkms: got %+v, want tenant-a %s", id, inProcessPrincipalID)
	}

	own := &qrdbsdk.Identity{Subject: "user-1", TenantID: "tenant-c"}
	ctx = qrdbsdk.WithIdentity(context.Background(), own)
	if _, err := tpmPolicyHandler("GetTenantTPMMode")(ctx, nil, "tenant-c"); err != nil {
		t.Fatalf("GetTenantTPMMode with identity: %v", err)
	}
	if got := qrdbsdk.IdentityFromContext(fake.ctx); got != own {
		t.Fatalf("existing identity replaced: got %+v", got)
	}
}

// tpmTenantVerbsOn calls every tenant-addressed TPM-policy verb on target.
func tpmTenantVerbsOn(t *testing.T, ctx context.Context, tr *Transport, target string) map[string]error {
	t.Helper()
	calls := map[string]interface{}{
		"GetTenantTPMMode": target,
		"SetTenantTPMMode": &xkmstransport.SetTenantTPMModeRequest{TenantID: target, Mode: "virtual"},
		"TenantVTPMStatus": target,
		"TenantVTPMStart":  target,
		"TenantVTPMStop":   target,
		"TPMPolicyGet":     &xkmstransport.TPMPolicyRequest{TenantID: target, Name: "policy-b"},
	}
	errs := make(map[string]error, len(calls))
	for method, req := range calls {
		_, errs[method] = tr.Request(ctx, tpmPolicyServiceName, method, req)
	}
	return errs
}

// TestTPMPolicy_Embedded_TenantVerbsRefuseAnotherTenant: a tenant-a embedded
// caller is refused by go-xkms's tenant binding on every tenant-b verb.
func TestTPMPolicy_Embedded_TenantVerbsRefuseAnotherTenant(t *testing.T) {
	withTPMPolicyService(t, &xkms.XKMSService{})
	tr := newPIVTransport(t, nil)
	ctx := transport.ContextWithTenant(context.Background(), "tenant-a")
	for method, err := range tpmTenantVerbsOn(t, ctx, tr, "tenant-b") {
		if !stderrors.As(err, new(*xkms.TenantBindingError)) {
			t.Errorf("%s on tenant-b as tenant-a: got %v, want a TenantBindingError", method, err)
		}
	}
}

// TestTPMPolicy_Embedded_SystemCallerIsNotTenantBound: the default system
// binding is platform scope for the tenant TPM-mode and vTPM verbs, so
// go-xkms never refuses them on the tenant binding. TPMPolicyGet is a
// named-policy verb, which go-xkms confines to the caller's own tenant;
// TestTPMPolicy_Embedded_SystemCallerPolicyStaysInItsOwnTenant covers it.
func TestTPMPolicy_Embedded_SystemCallerIsNotTenantBound(t *testing.T) {
	withTPMPolicyService(t, &xkms.XKMSService{})
	tr := newPIVTransport(t, nil)
	for method, err := range tpmTenantVerbsOn(t, context.Background(), tr, "tenant-b") {
		if method == "TPMPolicyGet" {
			continue
		}
		if stderrors.As(err, new(*xkms.TenantBindingError)) {
			t.Errorf("%s on tenant-b as system: got a TenantBindingError %v", method, err)
		}
	}
}

// TestTPMPolicy_Embedded_SystemCallerPolicyStaysInItsOwnTenant: go-xkms
// confines named TPM policies to the caller's own tenant for every caller,
// the system tenant's included, so the embedded transport passes the system
// caller through and go-xkms refuses it on another tenant's policy.
func TestTPMPolicy_Embedded_SystemCallerPolicyStaysInItsOwnTenant(t *testing.T) {
	withTPMPolicyService(t, &xkms.XKMSService{})
	tr := newPIVTransport(t, nil)
	_, err := tr.Request(context.Background(), tpmPolicyServiceName, "TPMPolicyGet",
		&xkmstransport.TPMPolicyRequest{TenantID: "tenant-b", Name: "policy-b"})
	if !stderrors.As(err, new(*xkms.TenantBindingError)) {
		t.Fatalf("TPMPolicyGet on tenant-b as system: got %v, want a TenantBindingError", err)
	}
}

func withTPMPolicyService(t *testing.T, svc xkmstransport.TPMPolicyService) {
	t.Helper()
	prev := tpmPolicyService
	tpmPolicyService = func() xkmstransport.TPMPolicyService { return svc }
	t.Cleanup(func() { tpmPolicyService = prev })
}

// fakeTPMPolicyService records the verb it was called with and answers
// each with an empty response, or policy and err where set.
type fakeTPMPolicyService struct {
	called  string
	lastReq *xkmstransport.TPMPolicyUpdateRequest
	policy  *xkmstransport.TPMPolicy
	err     error
}

func (f *fakeTPMPolicyService) pol(method string) (*xkmstransport.TPMPolicy, error) {
	f.called = method
	if f.err != nil {
		return nil, f.err
	}
	if f.policy != nil {
		return f.policy, nil
	}
	return &xkmstransport.TPMPolicy{}, nil
}

func (f *fakeTPMPolicyService) TPMPolicyCreate(_ context.Context, _ *xkmstransport.TPMPolicyCreateRequest) (*xkmstransport.TPMPolicy, error) {
	return f.pol("TPMPolicyCreate")
}

func (f *fakeTPMPolicyService) TPMPolicyGet(_ context.Context, _ *xkmstransport.TPMPolicyRequest) (*xkmstransport.TPMPolicy, error) {
	return f.pol("TPMPolicyGet")
}

func (f *fakeTPMPolicyService) TPMPolicyList(_ context.Context, _ *xkmstransport.TPMPolicyListRequest) (*xkmstransport.TPMPolicyListResponse, error) {
	f.called = "TPMPolicyList"
	return &xkmstransport.TPMPolicyListResponse{}, nil
}

func (f *fakeTPMPolicyService) TPMPolicyUpdate(_ context.Context, r *xkmstransport.TPMPolicyUpdateRequest) (*xkmstransport.TPMPolicy, error) {
	f.lastReq = r
	return f.pol("TPMPolicyUpdate")
}

func (f *fakeTPMPolicyService) TPMPolicyRevoke(_ context.Context, _ *xkmstransport.TPMPolicyRequest) (*xkmstransport.TPMPolicy, error) {
	return f.pol("TPMPolicyRevoke")
}

func (f *fakeTPMPolicyService) TPMPolicyVerify(_ context.Context, _ *xkmstransport.TPMPolicyRequest) (*xkmstransport.TPMPolicyVerifyResponse, error) {
	f.called = "TPMPolicyVerify"
	return &xkmstransport.TPMPolicyVerifyResponse{}, nil
}

func (f *fakeTPMPolicyService) TPMPolicyDelete(_ context.Context, _ *xkmstransport.TPMPolicyDeleteRequest) error {
	f.called = "TPMPolicyDelete"
	return nil
}

func (f *fakeTPMPolicyService) TPMPolicyObjects(_ context.Context, _ *xkmstransport.TPMPolicyRequest) (*xkmstransport.TPMPolicyObjectsResponse, error) {
	f.called = "TPMPolicyObjects"
	return &xkmstransport.TPMPolicyObjectsResponse{}, nil
}

func (f *fakeTPMPolicyService) TPMPolicySetAutoUnseal(_ context.Context, _ *xkmstransport.TPMPolicyAutoUnsealRequest) (*xkmstransport.TPMPolicy, error) {
	return f.pol("TPMPolicySetAutoUnseal")
}

func (f *fakeTPMPolicyService) TPMPolicySetDescription(_ context.Context, _ *xkmstransport.TPMPolicyDescriptionRequest) (*xkmstransport.TPMPolicy, error) {
	return f.pol("TPMPolicySetDescription")
}

func (f *fakeTPMPolicyService) TPMObjectPolicy(_ context.Context, _ *xkmstransport.TPMObjectPolicyRequest) (*xkmstransport.TPMObjectPolicyResponse, error) {
	f.called = "TPMObjectPolicy"
	return &xkmstransport.TPMObjectPolicyResponse{}, nil
}

func (f *fakeTPMPolicyService) TPMPolicyRotateAuthority(_ context.Context, _ *xkmstransport.TPMAuthorityRotateRequest) (*xkmstransport.TPMAuthorityRotateResponse, error) {
	f.called = "TPMPolicyRotateAuthority"
	return &xkmstransport.TPMAuthorityRotateResponse{}, nil
}

func (f *fakeTPMPolicyService) GetTenantTPMMode(_ context.Context, _ string) (*xkmstransport.TenantTPMModeResponse, error) {
	f.called = "GetTenantTPMMode"
	return &xkmstransport.TenantTPMModeResponse{}, nil
}

func (f *fakeTPMPolicyService) SetTenantTPMMode(_ context.Context, _ *xkmstransport.SetTenantTPMModeRequest) (*xkmstransport.TenantTPMModeResponse, error) {
	f.called = "SetTenantTPMMode"
	return &xkmstransport.TenantTPMModeResponse{}, nil
}

func (f *fakeTPMPolicyService) vtpm(method string) (*xkmstransport.TenantVTPMStatusResponse, error) {
	f.called = method
	return &xkmstransport.TenantVTPMStatusResponse{}, nil
}

func (f *fakeTPMPolicyService) TenantVTPMStatus(_ context.Context, _ string) (*xkmstransport.TenantVTPMStatusResponse, error) {
	return f.vtpm("TenantVTPMStatus")
}

func (f *fakeTPMPolicyService) TenantVTPMStart(_ context.Context, _ string) (*xkmstransport.TenantVTPMStatusResponse, error) {
	return f.vtpm("TenantVTPMStart")
}

func (f *fakeTPMPolicyService) TenantVTPMStop(_ context.Context, _ string) (*xkmstransport.TenantVTPMStatusResponse, error) {
	return f.vtpm("TenantVTPMStop")
}
