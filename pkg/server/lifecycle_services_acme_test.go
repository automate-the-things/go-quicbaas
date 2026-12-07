package server

import (
	"context"
	"encoding/pem"
	"errors"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/grants"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// testGrantACME stands in for the ACME order flow in the service-plane
// tests: it signs the order's CSR through ca under the ACME leaf profile.
type testGrantACME struct{ ca grants.CA }

func (a testGrantACME) RequestCertificate(ctx context.Context, req *xkmsacme.WorkflowCertRequest) (*xkmsacme.WorkflowCertResponse, error) {
	tenant, _ := tenantctx.Lookup(ctx)
	leaf, err := a.ca.SignCSR(ctx, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: req.CSR}), &xkmssdk.TrustedCASignOptions{
		Profile:  xkmssdk.ProfileNameACMELeaf,
		TenantID: tenant,
	})
	if err != nil {
		return nil, err
	}
	return &xkmsacme.WorkflowCertResponse{
		CertificateChain: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})),
	}, nil
}

// stubACMEService is the node's in-process ACME servicer for the tests:
// NewOrder records the identifiers and FinalizeOrder signs the CSR through
// ca the way the broker-as-CA does (the CA's default profile, the
// caller's tenant, the names the CSR carries).
type stubACMEService struct {
	service.ACMEServicer
	ca        grants.CA
	orderErr  error
	ordered   []service.ACMEOrderIdentifier
	finalized []*service.ACMEFinalizeOrderRequest
}

func (s *stubACMEService) NewOrder(_ context.Context, req *service.ACMENewOrderRequest) (*service.ACMENewOrderResponse, error) {
	if s.orderErr != nil {
		return nil, s.orderErr
	}
	s.ordered = append(s.ordered, req.Identifiers...)
	return &service.ACMENewOrderResponse{OrderID: 7, Status: "pending", Identifiers: req.Identifiers, Finalize: "/acme/order/7/finalize", URL: "/acme/order/7"}, nil
}

func (s *stubACMEService) FinalizeOrder(ctx context.Context, req *service.ACMEFinalizeOrderRequest) (*service.ACMEFinalizeOrderResponse, error) {
	s.finalized = append(s.finalized, req)
	tenant, _ := tenantctx.Lookup(ctx)
	leaf, err := s.ca.SignCSR(ctx, req.CSRPEM, &xkmssdk.TrustedCASignOptions{TenantID: tenant})
	if err != nil {
		return nil, err
	}
	return &service.ACMEFinalizeOrderResponse{
		CertificatePEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw}),
		SerialNumber:   leaf.SerialNumber.Text(16),
	}, nil
}

// withServiceACME gives srv a QuicBaaS whose ACME servicer is svc.
func withServiceACME(srv *Server, svc service.ACMEServicer) {
	srv.quicBaaSService = &mocks.MockQuicBaaS{ACMEServiceFunc: func() service.ACMEServicer { return svc }}
}

func TestServicePlaneGrants_NoACMEServiceIsNotReady(t *testing.T) {
	srv := grantsTestServer(t)
	srv.xkmsCA = xkmsca.New(t, "service plane grants "+t.Name())
	srv.secretsManager = &secrets.Manager{}
	srv.iamComponents = &iamComponents{identityStore: &iam.IdentityStore{}}

	_, err := srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "ACME service")

	withServiceACME(srv, nil)
	_, err = srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "ACME service")
}

func TestServiceGrantACME_TheCertificateGrantOrdersThroughTheNodesACME(t *testing.T) {
	ca := xkmsca.New(t, "service grant acme "+t.Name())
	svc := &stubACMEService{ca: ca}
	store := &memSecretStore{}
	g := &grants.Certificate{
		ACME:    serviceGrantACME{current: func() service.ACMEServicer { return svc }},
		CA:      ca,
		Secrets: store,
		Domain:  "svc.example.test",
	}
	m := serviceplanetest.Manifest("acme", "web")

	ref, err := g.Grant(context.Background(), m, "")
	require.NoError(t, err)
	assert.NotEmpty(t, ref)
	assert.Equal(t, []service.ACMEOrderIdentifier{{Type: "dns", Value: "web.acme.svc.example.test"}}, svc.ordered)
	require.Len(t, svc.finalized, 1)
	assert.Equal(t, "/acme/order/7/finalize", svc.finalized[0].OrderURL)
	block, _ := pem.Decode(svc.finalized[0].CSRPEM)
	require.NotNil(t, block)
	assert.Equal(t, "CERTIFICATE REQUEST", block.Type)
}

func TestServiceGrantACME_AFailedOrderFailsTheGrant(t *testing.T) {
	ca := xkmsca.New(t, "service grant acme "+t.Name())
	svc := &stubACMEService{ca: ca, orderErr: errors.New("order refused")}
	g := &grants.Certificate{
		ACME:    serviceGrantACME{current: func() service.ACMEServicer { return svc }},
		CA:      ca,
		Secrets: &memSecretStore{},
		Domain:  "svc.example.test",
	}
	_, err := g.Grant(context.Background(), serviceplanetest.Manifest("acme", "web"), "")
	var order *grants.ACMEOrderError
	require.ErrorAs(t, err, &order)
	assert.ErrorIs(t, err, svc.orderErr)
	assert.Empty(t, svc.finalized)
}

func TestServiceGrantACME_NoServiceFailsClosed(t *testing.T) {
	a := serviceGrantACME{current: func() service.ACMEServicer { return nil }}
	_, err := a.RequestCertificate(context.Background(), &xkmsacme.WorkflowCertRequest{Domains: []string{"web.acme.svc.example.test"}})
	assert.ErrorIs(t, err, errServiceGrantNoACME)
}
