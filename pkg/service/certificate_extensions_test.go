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

package service

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Test doubles
// =============================================================================

// extCAStub is a CA service that satisfies both xkmstransport.Client (via the
// nil embedded interface, the pattern the rest of this package uses) and
// service.CertificateExtensionsCA.
type extCAStub struct {
	xkmstransport.Client // intentionally nil: only the capability is invoked

	crossSignPEM []byte
	crossSignErr error
	crossSignArg []byte

	chainPEM [][]byte
	chainErr error
	chainArg []byte

	issued    *IssuedDeviceIdentity
	issueErr  error
	issuedReq *DeviceIdentityIssuance
}

func (s *extCAStub) CrossSignRoot(_ context.Context, foreignRootPEM []byte) ([]byte, error) {
	s.crossSignArg = foreignRootPEM
	return s.crossSignPEM, s.crossSignErr
}

func (s *extCAStub) IssuerChainPEM(_ context.Context, certPEM []byte) ([][]byte, error) {
	s.chainArg = certPEM
	return s.chainPEM, s.chainErr
}

func (s *extCAStub) IssueDeviceIdentityCert(_ context.Context, req *DeviceIdentityIssuance) (*IssuedDeviceIdentity, error) {
	s.issuedReq = req
	return s.issued, s.issueErr
}

// plainCAStub satisfies xkmstransport.Client but NOT
// CertificateExtensionsCA — the interface-drift case the service must fail
// closed on.
type plainCAStub struct {
	xkmstransport.Client
}

func newExtService(t *testing.T, ca xkmstransport.Client) CertificateService {
	t.Helper()
	svc := NewCertificateService(ca)
	require.NotNil(t, svc)
	return svc
}

// =============================================================================
// CrossSign
// =============================================================================

func TestCertificateService_CrossSign(t *testing.T) {
	stub := &extCAStub{crossSignPEM: []byte("-----BEGIN CERTIFICATE-----\ncross\n-----END CERTIFICATE-----\n")}
	svc := newExtService(t, stub)

	resp, err := svc.CrossSign(systemTenantCtx(), &CrossSignRequest{
		ForeignRootPEM: []byte("foreign-root"),
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, stub.crossSignPEM, resp.CrossSignedPEM)
	assert.Equal(t, []byte("foreign-root"), stub.crossSignArg,
		"the service must forward the caller's foreign root unchanged")
}

func TestCertificateService_CrossSign_Errors(t *testing.T) {
	ctx := systemTenantCtx()

	t.Run("nil request", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.CrossSign(ctx, nil)
		assert.ErrorIs(t, err, ErrCertNilRequest)
	})

	t.Run("missing foreign root", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.CrossSign(ctx, &CrossSignRequest{})
		assert.ErrorIs(t, err, ErrCertExtMissingForeignRoot)
	})

	t.Run("CA does not implement the capability", func(t *testing.T) {
		svc := newExtService(t, &plainCAStub{})
		_, err := svc.CrossSign(ctx, &CrossSignRequest{ForeignRootPEM: []byte("x")})
		assert.ErrorIs(t, err, ErrCertExtNotSupported)
	})

	t.Run("CA failure is wrapped, not swallowed", func(t *testing.T) {
		cause := stderrors.New("signer unavailable")
		svc := newExtService(t, &extCAStub{crossSignErr: cause})
		_, err := svc.CrossSign(ctx, &CrossSignRequest{ForeignRootPEM: []byte("x")})
		require.Error(t, err)
		assert.ErrorIs(t, err, cause)
	})
}

// =============================================================================
// Chain
// =============================================================================

func TestCertificateService_Chain(t *testing.T) {
	stub := &extCAStub{chainPEM: [][]byte{[]byte("intermediate"), []byte("root")}}
	svc := newExtService(t, stub)

	resp, err := svc.Chain(systemTenantCtx(), &CertificateChainRequest{
		CertificatePEM: []byte("leaf"),
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, [][]byte{[]byte("intermediate"), []byte("root")}, resp.ChainPEM,
		"the chain must be returned issuer-first, root-last, unreordered")
	assert.Equal(t, []byte("leaf"), stub.chainArg)
}

func TestCertificateService_Chain_Errors(t *testing.T) {
	ctx := systemTenantCtx()

	t.Run("nil request", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.Chain(ctx, nil)
		assert.ErrorIs(t, err, ErrCertNilRequest)
	})

	t.Run("missing certificate", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.Chain(ctx, &CertificateChainRequest{})
		assert.ErrorIs(t, err, ErrCertExtMissingCertificate)
	})

	t.Run("CA does not implement the capability", func(t *testing.T) {
		svc := newExtService(t, &plainCAStub{})
		_, err := svc.Chain(ctx, &CertificateChainRequest{CertificatePEM: []byte("x")})
		assert.ErrorIs(t, err, ErrCertExtNotSupported)
	})

	t.Run("CA failure is wrapped", func(t *testing.T) {
		cause := stderrors.New("AIA fetch failed")
		svc := newExtService(t, &extCAStub{chainErr: cause})
		_, err := svc.Chain(ctx, &CertificateChainRequest{CertificatePEM: []byte("x")})
		require.Error(t, err)
		assert.ErrorIs(t, err, cause)
	})
}

// =============================================================================
// IssueDeviceIdentity
// =============================================================================

func TestCertificateService_IssueDeviceIdentity(t *testing.T) {
	notBefore := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	notAfter := notBefore.Add(24 * time.Hour)

	cases := []struct {
		name string
		req  *IssueDeviceIdentityRequest
		// refused: a bare EK or AK public key is no evidence that the key
		// is held by a TPM, so the service refuses it and the CA is not
		// called.
		refused bool
	}{
		{
			name: "ek",
			req: &IssueDeviceIdentityRequest{
				Type: DeviceIdentityTypeEK, DeviceID: "dev-1", EKPub: []byte("ek"),
			},
			refused: true,
		},
		{
			name: "ak",
			req: &IssueDeviceIdentityRequest{
				Type: DeviceIdentityTypeAK, DeviceID: "dev-2", AKPub: []byte("ak"),
			},
			refused: true,
		},
		{
			name: "idevid",
			req: &IssueDeviceIdentityRequest{
				Type: DeviceIdentityTypeIDevID, DeviceID: "dev-3", CSRPEM: []byte("tcg-csr"),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &extCAStub{issued: &IssuedDeviceIdentity{
				CertificatePEM: []byte("cert"),
				ChainPEM:       []byte("chain"),
				SerialNumber:   "beef",
				NotBefore:      notBefore,
				NotAfter:       notAfter,
			}}
			svc := newExtService(t, stub)

			resp, err := svc.IssueDeviceIdentity(systemTenantCtx(), tc.req)
			if tc.refused {
				assertEvidenceRefusal(t, err, "issue "+tc.req.Type+" certificate")
				assert.Nil(t, resp)
				assert.Nil(t, stub.issuedReq, "a refused request must not reach the CA")
				return
			}
			require.NoError(t, err)
			require.NotNil(t, resp)

			assert.Equal(t, []byte("cert"), resp.CertificatePEM)
			assert.Equal(t, []byte("chain"), resp.ChainPEM)
			assert.Equal(t, "beef", resp.SerialNumber)
			assert.Equal(t, notBefore, resp.NotBefore)
			assert.Equal(t, notAfter, resp.NotAfter)

			require.NotNil(t, stub.issuedReq)
			assert.Equal(t, tc.req.Type, stub.issuedReq.Type)
			assert.Equal(t, tc.req.DeviceID, stub.issuedReq.DeviceID)
			assert.Equal(t, tc.req.CSRPEM, stub.issuedReq.CSR)
			assert.Equal(t, tc.req.EKPub, stub.issuedReq.EKPub)
			assert.Equal(t, tc.req.AKPub, stub.issuedReq.AKPub)
		})
	}
}

// assertEvidenceRefusal checks err is the evidence refusal of op: the typed
// error the trusted CA routes use, classified unimplemented.
func assertEvidenceRefusal(t *testing.T, err error, op string) {
	t.Helper()
	var evidence *DeviceIdentityEvidenceRequiredError
	require.True(t, stderrors.As(err, &evidence), "err = %v, want *DeviceIdentityEvidenceRequiredError", err)
	assert.Equal(t, op, evidence.Op)
	assert.Equal(t, errors.ErrUnimplemented, evidence.ErrorCode())
	var qb *errors.QBError
	require.True(t, stderrors.As(err, &qb), "err = %v, want *errors.QBError", err)
	assert.Equal(t, errors.ErrUnimplemented, qb.Code)
}

// Every EK or AK refusal writes an audit event naming the principal, the
// device and the flavor; an IDevID issuance writes none.
func TestCertificateService_IssueDeviceIdentity_AuditsTheRefusal(t *testing.T) {
	logger := &mockAuditLogger{}
	stub := &extCAStub{issued: &IssuedDeviceIdentity{CertificatePEM: []byte("cert")}}
	svc := NewCertificateService(stub, WithCertificateAudit(auditSource{logger: logger}))
	ctx := auth.SubjectIntoContext(systemTenantCtx(), interfaces.Subject{
		ID: "admin-7", Username: "admin", UserID: 7, TenantID: tenantctx.SystemTenantID,
		Roles: []string{"admin"}, Authenticated: true,
	})

	_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
		Type: DeviceIdentityTypeAK, DeviceID: "dev-audit", AKPub: []byte("ak"),
	})
	assertEvidenceRefusal(t, err, "issue ak certificate")

	require.Len(t, logger.events, 1)
	event := logger.events[0]
	assert.Equal(t, deviceIdentityRefusedAuditAction, event.Action)
	assert.Equal(t, iam.AuditOutcomeDenied, event.Outcome)
	assert.Equal(t, iam.AuditCategorySecurity, event.Category)
	assert.Equal(t, tenantctx.SystemTenantID, event.TenantID)
	require.NotNil(t, event.Actor)
	assert.Equal(t, "admin", event.Actor.Username)
	assert.Equal(t, "7", event.Actor.UserID)
	require.NotNil(t, event.Resource)
	assert.Equal(t, "dev-audit", event.Resource.ID)
	assert.Equal(t, DeviceIdentityTypeAK, event.Resource.Name)
	assert.Equal(t, DeviceIdentityTypeAK, event.Details["type"])

	_, err = svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
		Type: DeviceIdentityTypeIDevID, DeviceID: "dev-audit", CSRPEM: []byte("tcg-csr"),
	})
	require.NoError(t, err)
	assert.Len(t, logger.events, 1, "an IDevID issuance is not a refusal")

	// An unavailable audit log never lifts or changes the refusal.
	failing := NewCertificateService(stub, WithCertificateAudit(auditSource{err: errAuditUnavailable}))
	_, err = failing.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
		Type: DeviceIdentityTypeEK, DeviceID: "dev-audit", EKPub: []byte("ek"),
	})
	assertEvidenceRefusal(t, err, "issue ek certificate")
}

// An EK or AK request a caller of another tenant than the system tenant
// makes is refused before its evidence is weighed, and the refusal is audited
// in the caller's tenant with the binding the request named. A tenant IDevID
// refusal is no EK or AK refusal and records nothing.
func TestCertificateService_IssueDeviceIdentity_AuditsTheTenantRefusal(t *testing.T) {
	logger := &mockAuditLogger{}
	stub := &extCAStub{issued: &IssuedDeviceIdentity{CertificatePEM: []byte("cert")}}
	svc := NewCertificateService(stub, WithCertificateAudit(auditSource{logger: logger}))
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "tenant-a"), interfaces.Subject{
		ID: "operator-3", Username: "operator", UserID: 3, TenantID: "tenant-a",
		Roles: []string{"admin"}, Authenticated: true,
	})

	_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
		Type: DeviceIdentityTypeEK, DeviceID: "dev-tenant", EKPub: []byte("ek"), TenantID: "tenant-a",
	})
	assert.ErrorIs(t, err, ErrCertExtDeviceIdentityTenantUnsupported)
	_, err = svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
		Type: DeviceIdentityTypeIDevID, DeviceID: "dev-tenant", CSRPEM: []byte("tcg-csr"),
	})
	assert.ErrorIs(t, err, ErrCertExtDeviceIdentityTenantUnsupported)
	assert.Nil(t, stub.issuedReq, "a refused tenant issuance must not reach the CA")

	require.Len(t, logger.events, 1)
	event := logger.events[0]
	assert.Equal(t, deviceIdentityRefusedAuditAction, event.Action)
	assert.Equal(t, iam.AuditOutcomeDenied, event.Outcome)
	assert.Equal(t, "tenant-a", event.TenantID)
	require.NotNil(t, event.Actor)
	assert.Equal(t, "operator", event.Actor.Username)
	assert.Equal(t, "3", event.Actor.UserID)
	require.NotNil(t, event.Resource)
	assert.Equal(t, "dev-tenant", event.Resource.ID)
	assert.Equal(t, DeviceIdentityTypeEK, event.Details["type"])
	assert.Equal(t, "tenant-a", event.Details["requested_tenant"])
}

func TestCertificateService_IssueDeviceIdentityReturnsTheIAK(t *testing.T) {
	stub := &extCAStub{issued: &IssuedDeviceIdentity{
		CertificatePEM:    []byte("IDEVID"),
		IAKCertificatePEM: []byte("IAK"),
		ChainPEM:          []byte("chain"),
	}}
	svc := newExtService(t, stub)

	resp, err := svc.IssueDeviceIdentity(systemTenantCtx(), &IssueDeviceIdentityRequest{
		Type: DeviceIdentityTypeIDevID, DeviceID: "dev-iak", CSRPEM: []byte("tcg-csr"),
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, []byte("IDEVID"), resp.CertificatePEM)
	assert.Equal(t, []byte("IAK"), resp.IAKCertificatePEM)
}

// A device identity is issued in the caller's own tenant only (go-qrdb v0.28:
// no caller mints another tenant's certificates, the system tenant included).
func TestCertificateService_IssueDeviceIdentity_IsConfinedToTheCallerTenant(t *testing.T) {
	req := func() *IssueDeviceIdentityRequest {
		return &IssueDeviceIdentityRequest{Type: DeviceIdentityTypeEK, DeviceID: "dev-tenant", EKPub: []byte("ek"), TenantID: "tenant-a"}
	}

	stub := &extCAStub{issued: &IssuedDeviceIdentity{CertificatePEM: []byte("cert")}}
	svc := newExtService(t, stub)
	_, err := svc.IssueDeviceIdentity(tenantctx.WithTenant(context.Background(), "tenant-a"), req())
	var unsupported *errors.QBError
	require.True(t, stderrors.As(err, &unsupported), "tenant-a issuing in tenant-a = %v, want *errors.QBError", err)
	assert.Equal(t, errors.ErrUnimplemented, unsupported.Code)
	assert.ErrorIs(t, err, ErrCertExtDeviceIdentityTenantUnsupported,
		"a tenant may not be issued a device identity it could never revoke (go-xkms #1764)")
	assert.Nil(t, stub.issuedReq, "a refused tenant issuance must not reach the CA")

	systemReq := req()
	systemReq.TenantID = ""
	refusedStub := &extCAStub{issued: &IssuedDeviceIdentity{CertificatePEM: []byte("cert")}}
	_, err = newExtService(t, refusedStub).IssueDeviceIdentity(systemTenantCtx(), systemReq)
	assertEvidenceRefusal(t, err, "issue ek certificate")
	assert.Nil(t, refusedStub.issuedReq, "the system tenant's bare-key EK request must not reach the CA")

	systemReq = &IssueDeviceIdentityRequest{Type: DeviceIdentityTypeIDevID, DeviceID: "dev-tenant", CSRPEM: []byte("tcg-csr")}
	systemStub := &extCAStub{issued: &IssuedDeviceIdentity{CertificatePEM: []byte("cert")}}
	_, err = newExtService(t, systemStub).IssueDeviceIdentity(systemTenantCtx(), systemReq)
	require.NoError(t, err, "the system tenant still issues device identities")
	require.NotNil(t, systemStub.issuedReq)
	assert.Equal(t, tenantctx.SystemTenantID, systemStub.issuedReq.TenantID,
		"the CA stamps the tenant it is given and refuses none, so the literal system tenant is named, not \"\" (#1893)")

	for name, ctx := range map[string]context.Context{
		"system caller":  systemTenantCtx(),
		"another tenant": tenantctx.WithTenant(context.Background(), "tenant-b"),
	} {
		stub := &extCAStub{issued: &IssuedDeviceIdentity{CertificatePEM: []byte("cert")}}
		_, err := newExtService(t, stub).IssueDeviceIdentity(ctx, req())
		var cross *tenantctx.CrossTenantError
		var qb *errors.QBError
		require.Truef(t, stderrors.As(err, &cross) && stderrors.As(err, &qb) && qb.Code == errors.ErrForbidden,
			"%s issuing in tenant-a = %v, want ErrForbidden wrapping *tenantctx.CrossTenantError", name, err)
		assert.Nilf(t, stub.issuedReq, "%s: nothing may reach the CA", name)
	}
}

func TestCertificateService_IssueDeviceIdentity_Errors(t *testing.T) {
	ctx := systemTenantCtx()

	t.Run("nil request", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.IssueDeviceIdentity(ctx, nil)
		assert.ErrorIs(t, err, ErrCertNilRequest)
	})

	t.Run("missing device ID", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{Type: DeviceIdentityTypeEK})
		assert.ErrorIs(t, err, ErrCertExtMissingDeviceID)
	})

	t.Run("unknown identity type", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
			Type: "ldevid", DeviceID: "dev",
		})
		assert.ErrorIs(t, err, ErrCertExtUnknownIdentityType)
	})

	t.Run("empty identity type", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{DeviceID: "dev"})
		assert.ErrorIs(t, err, ErrCertExtUnknownIdentityType)
	})

	t.Run("EK without public key", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
			Type: DeviceIdentityTypeEK, DeviceID: "dev",
		})
		assert.ErrorIs(t, err, ErrCertExtMissingEKPub)
	})

	t.Run("AK without public key", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
			Type: DeviceIdentityTypeAK, DeviceID: "dev",
		})
		assert.ErrorIs(t, err, ErrCertExtMissingAKPub)
	})

	t.Run("IDevID without TCG CSR", func(t *testing.T) {
		svc := newExtService(t, &extCAStub{})
		_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
			Type: DeviceIdentityTypeIDevID, DeviceID: "dev",
		})
		assert.ErrorIs(t, err, ErrCertExtMissingTCGCSR)
	})

	t.Run("CA does not implement the capability", func(t *testing.T) {
		svc := newExtService(t, &plainCAStub{})
		_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
			Type: DeviceIdentityTypeIDevID, DeviceID: "dev", CSRPEM: []byte("tcg-csr"),
		})
		var qb *errors.QBError
		require.True(t, stderrors.As(err, &qb), "err = %v, want *errors.QBError", err)
		assert.Equal(t, "CertificateService.Extensions", qb.Op)
		assert.ErrorIs(t, err, errCertExtNotSupported)
		var evidence *DeviceIdentityEvidenceRequiredError
		assert.False(t, stderrors.As(err, &evidence), "the capability error is no evidence refusal")
	})

	t.Run("CA failure is wrapped", func(t *testing.T) {
		cause := stderrors.New("TCG CSR verification failed")
		svc := newExtService(t, &extCAStub{issueErr: cause})
		_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
			Type: DeviceIdentityTypeIDevID, DeviceID: "dev", CSRPEM: []byte("csr"),
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, cause)
	})

	t.Run("CA returns no certificate", func(t *testing.T) {
		stub := &extCAStub{}
		svc := newExtService(t, stub)
		_, err := svc.IssueDeviceIdentity(ctx, &IssueDeviceIdentityRequest{
			Type: DeviceIdentityTypeIDevID, DeviceID: "dev", CSRPEM: []byte("tcg-csr"),
		})
		require.Error(t, err, "a nil issuance result must not be reported as success")
		require.NotNil(t, stub.issuedReq, "the request reaches the CA")
		var qb *errors.QBError
		require.True(t, stderrors.As(err, &qb), "err = %v, want *errors.QBError", err)
		assert.Equal(t, errors.ErrInternal, qb.Code)
		assert.Equal(t, "CertificateService.IssueDeviceIdentity", qb.Op)
		assert.ErrorIs(t, err, errCertExtNotSupported)
	})
}

// TestCertificateService_IssueDeviceIdentity_RefusesQualifyingData: no
// certificate the CA issues is bound to qualifying data, so a request that
// carries it is refused with an error naming the field, and the CA is not
// called. An empty value is no value.
func TestCertificateService_IssueDeviceIdentity_RefusesQualifyingData(t *testing.T) {
	request := func(qualifyingData []byte) *IssueDeviceIdentityRequest {
		return &IssueDeviceIdentityRequest{
			Type: DeviceIdentityTypeIDevID, DeviceID: "dev-qd", CSRPEM: []byte("tcg-csr"),
			QualifyingData: qualifyingData,
		}
	}

	stub := &extCAStub{issued: &IssuedDeviceIdentity{CertificatePEM: []byte("cert")}}
	resp, err := newExtService(t, stub).IssueDeviceIdentity(systemTenantCtx(), request([]byte("nonce")))
	require.Error(t, err)
	assert.Nil(t, resp)
	var qb *errors.QBError
	require.True(t, stderrors.As(err, &qb), "err = %v, want *errors.QBError", err)
	assert.Equal(t, errors.ErrInvalidInput, qb.Code)
	assert.ErrorContains(t, err, "qualifying_data")
	assert.Nil(t, stub.issuedReq, "the CA is not called")

	_, err = newExtService(t, stub).IssueDeviceIdentity(systemTenantCtx(), request([]byte{}))
	require.NoError(t, err)
	assert.NotNil(t, stub.issuedReq, "an empty value is issued as before")
}

// TestDeviceIdentityValidatorsCoverEveryType keeps the flavor vocabulary and
// its validation table in lockstep: adding a constant without a validator
// would silently make that flavor unreachable.
func TestDeviceIdentityValidatorsCoverEveryType(t *testing.T) {
	for _, typ := range []string{DeviceIdentityTypeEK, DeviceIdentityTypeAK, DeviceIdentityTypeIDevID} {
		_, ok := deviceIdentityValidators[typ]
		assert.True(t, ok, "device identity type %q has no validator", typ)
	}
	assert.Len(t, deviceIdentityValidators, 3)
}
