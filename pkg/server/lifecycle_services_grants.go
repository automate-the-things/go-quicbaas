package server

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/registry"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/grants"
)

// errServicePlaneGrants is the sentinel a ServicePlaneGrantsError unwraps
// to: a node dependency the deploy grants need is not up yet. The lazy
// resolver retries on the next call, as it does a platform shard that is
// not up.
var errServicePlaneGrants = errors.New("service plane: the node cannot build the deploy grants yet")

// ServicePlaneGrantsError reports the node dependency the deploy grants
// are missing.
type ServicePlaneGrantsError struct {
	Missing string
}

// Error implements error.
func (e *ServicePlaneGrantsError) Error() string {
	return "service plane: the node cannot build the deploy grants: no " + e.Missing
}

// Unwrap returns errServicePlaneGrants.
func (e *ServicePlaneGrantsError) Unwrap() error {
	return errServicePlaneGrants
}

// servicePlaneGrants returns the grants the plane runs. An application
// that supplies its own keeps them; otherwise the node builds the five
// (grants.All) over its go-xkms CA, secrets manager, the platform shard's
// registry and iam.WorkloadRoleBinder over its IAM identity store, with
// names and certificates under rt.Domain (default: the SPIFFE trust domain).
func (s *Server) servicePlaneGrants(ctx context.Context, rt service.ServicePlaneRuntime, client *qrdbsdk.Client) ([]serviceplane.Grant, error) {
	if len(rt.Grants) > 0 {
		return rt.Grants, nil
	}
	// IAM attaches after the plane's recovery loop starts; iamReady is
	// stored after s.iamComponents, so loading it first orders the reads.
	if !s.iamReady.Load() {
		return nil, &ServicePlaneGrantsError{Missing: "IAM identity store"}
	}
	if s.xkmsCA == nil {
		return nil, &ServicePlaneGrantsError{Missing: "certificate authority"}
	}
	if s.secretsManager == nil {
		return nil, &ServicePlaneGrantsError{Missing: "secrets manager"}
	}
	if s.iamComponents == nil || s.iamComponents.GetIdentityStore() == nil {
		return nil, &ServicePlaneGrantsError{Missing: "IAM identity store"}
	}
	// The certificate grant orders its leaf through ACME; a node without
	// the ACME service refuses it, and with it the grants.
	if s.serviceACME() == nil {
		return nil, &ServicePlaneGrantsError{Missing: "ACME service"}
	}
	store := s.iamComponents.GetIdentityStore()
	reg, err := servicePlaneRegistry(ctx, client)
	if err != nil {
		return nil, err
	}
	trustDomain := s.config.IAM.SPIFFETrustDomain
	domain := rt.Domain
	if domain == "" {
		domain = trustDomain
	}
	return grants.All(grants.Config{
		// Resolved per call, so a CA that UpdateCA swaps in after the
		// plane is built issues and revokes the next grant.
		CA:          liveServiceGrantCA{current: s.serviceGrantCA},
		ACME:        serviceGrantACME{current: s.serviceACME},
		Secrets:     s.secretsManager,
		Registry:    reg,
		Roles:       &iam.WorkloadRoleBinder{Store: store},
		Domain:      domain,
		TrustDomain: trustDomain,
		// Renewed by RenewNames on every recovery tick.
		NameTTL: grants.DefaultNameTTL,
	})
}

// serviceGrantACME orders the certificate grant's leaf through the
// server's in-process ACME order flow: NewOrder for the requested names,
// then FinalizeOrder with the CSR. The servicer is resolved per order.
type serviceGrantACME struct {
	current func() service.ACMEServicer
}

// errServiceGrantNoACME is an order made while the node has no ACME
// service; the certificate grant fails closed.
var errServiceGrantNoACME = errors.New("service plane grants: no ACME service")

func (a serviceGrantACME) RequestCertificate(ctx context.Context, req *xkmsacme.WorkflowCertRequest) (*xkmsacme.WorkflowCertResponse, error) {
	svc := a.current()
	if svc == nil {
		return nil, errServiceGrantNoACME
	}
	ids := make([]service.ACMEOrderIdentifier, 0, len(req.Domains))
	for _, d := range req.Domains {
		ids = append(ids, service.ACMEOrderIdentifier{Type: "dns", Value: d})
	}
	order, err := svc.NewOrder(ctx, &service.ACMENewOrderRequest{Identifiers: ids})
	if err != nil {
		return nil, err
	}
	fin, err := svc.FinalizeOrder(ctx, &service.ACMEFinalizeOrderRequest{
		OrderURL: order.Finalize,
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: req.CSR}),
	})
	if err != nil {
		return nil, err
	}
	return &xkmsacme.WorkflowCertResponse{
		CertificateChain: string(fin.CertificatePEM) + string(fin.ChainPEM),
		OrderURL:         order.URL,
	}, nil
}

// serviceACME is the node's ACME servicer, or nil when it has none (the
// server builds it only with REST enabled).
func (s *Server) serviceACME() service.ACMEServicer {
	if s.quicBaaSService == nil {
		return nil
	}
	return s.quicBaaSService.ACME()
}

// ServicePlaneRequiresRaftError reports a node whose go-qrdb registry refuses
// to serve names because the node is not a raft node: leases, MVCC and watch
// are go-qrdb's raft surface, and the service plane has no copy of them, so a
// standalone node refuses the deploy grants rather than fall back.
type ServicePlaneRequiresRaftError struct {
	Cause error
}

// Error implements error.
func (e *ServicePlaneRequiresRaftError) Error() string {
	return "service plane: the name grant needs a raft node (go-qrdb leases); this node is standalone: " + e.Cause.Error()
}

// Unwrap returns go-qrdb's refusal.
func (e *ServicePlaneRequiresRaftError) Unwrap() error { return e.Cause }

// servicePlaneRegistry returns the name registry the deploy grants register
// in, served from go-qrdb's lease, MVCC and watch planes. A standalone node
// has none of them (registry.RegistryRequiresRaftError): the plane fails
// closed with ServicePlaneRequiresRaftError.
func servicePlaneRegistry(ctx context.Context, client *qrdbsdk.Client) (*registry.Registry, error) {
	reg, err := registry.NewFromClient(ctx, client)
	var raftErr *registry.RegistryRequiresRaftError
	if errors.As(err, &raftErr) {
		return nil, &ServicePlaneRequiresRaftError{Cause: err}
	}
	return reg, err
}

// serviceGrantCA is the node's current CA for service grants: the CA
// adapter's (Server.revocationCA, swapped by UpdateCA) once it is wired, else
// s.xkmsCA, which nothing can replace while no adapter is wired (UpdateCA
// refuses until it is).
func (s *Server) serviceGrantCA() xkmssdk.TrustedCA {
	if ca := s.revocationCA(); ca != nil {
		return ca
	}
	if s.caAdapter != nil {
		return nil
	}
	return s.xkmsCA
}

// errServiceGrantNoCA is returned by liveServiceGrantCA when the node has no
// certificate authority at the moment of the call.
var errServiceGrantNoCA = errors.New("service grants: node has no certificate authority")

// liveServiceGrantCA is the grants.CA the service plane signs and revokes
// with. It looks up the node's current CA on every call (Server.revocationCA,
// the locked read of the CA adapter), so a CA replaced by UpdateCA after the
// plane was built is the one the next grant uses, never the one captured at
// build time.
type liveServiceGrantCA struct {
	current func() xkmssdk.TrustedCA
}

func (c liveServiceGrantCA) ca() (xkmssdk.TrustedCA, error) {
	ca := c.current()
	if ca == nil {
		return nil, errServiceGrantNoCA
	}
	return ca, nil
}

// SignCSR signs csrPEM with the node's current CA.
func (c liveServiceGrantCA) SignCSR(ctx context.Context, csrPEM []byte, opts *xkmssdk.TrustedCASignOptions) (*x509.Certificate, error) {
	ca, err := c.ca()
	if err != nil {
		return nil, err
	}
	return ca.SignCSR(ctx, csrPEM, opts)
}

// Revoke revokes serial with the node's current CA.
func (c liveServiceGrantCA) Revoke(ctx context.Context, serial *big.Int, reason int) error {
	ca, err := c.ca()
	if err != nil {
		return err
	}
	return ca.Revoke(ctx, serial, reason)
}
