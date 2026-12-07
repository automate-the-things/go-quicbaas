package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"sync"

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
		CA:          s.serviceGrantsCA(),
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
//
// It keeps every CA it has seen by issuer ID (serviceGrantIssuerID), so a
// credential signed before an UpdateCA is revoked at the CA that issued it
// (grants.IssuerCA). The record is in memory: after a restart only the CA
// the node then holds is kept, and a revoke at an issuer replaced before
// the restart is refused (grants.UnknownIssuerError), never sent to the
// current CA.
type liveServiceGrantCA struct {
	current func() xkmssdk.TrustedCA
	issuers *serviceGrantIssuers
}

// serviceGrantIssuers is the issuer-ID-to-CA record liveServiceGrantCA keeps.
type serviceGrantIssuers struct {
	mu   sync.Mutex
	byID map[string]xkmssdk.TrustedCA
}

// serviceGrantsCA is the grants CA of the node's service plane. Every plane
// the node builds shares its issuer record.
func (s *Server) serviceGrantsCA() liveServiceGrantCA {
	s.serviceGrantIssuersOnce.Do(func() {
		s.serviceGrantIssuers = &serviceGrantIssuers{byID: map[string]xkmssdk.TrustedCA{}}
	})
	return liveServiceGrantCA{current: s.serviceGrantCA, issuers: s.serviceGrantIssuers}
}

// newLiveServiceGrantCA builds the grants CA over the node's current CA.
// ServiceGrantIssuerError reports a CA whose public key cannot name an issuer.
type ServiceGrantIssuerError struct {
	Cause error
}

// Error implements error.
func (e *ServiceGrantIssuerError) Error() string {
	return "service grants: cannot derive the CA's issuer ID: " + e.Cause.Error()
}

// Unwrap returns the cause.
func (e *ServiceGrantIssuerError) Unwrap() error { return e.Cause }

// serviceGrantIssuerID is the issuer ID of ca: the hex SHA-256 of its
// public key's PKIX DER.
func serviceGrantIssuerID(ca xkmssdk.TrustedCA) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(ca.Public())
	if err != nil {
		return "", &ServiceGrantIssuerError{Cause: err}
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:]), nil
}

// ca answers the node's current CA, kept under its issuer ID.
func (c liveServiceGrantCA) ca() (xkmssdk.TrustedCA, error) {
	ca := c.current()
	if ca == nil {
		return nil, errServiceGrantNoCA
	}
	if c.issuers != nil {
		if id, err := serviceGrantIssuerID(ca); err == nil {
			c.issuers.mu.Lock()
			c.issuers.byID[id] = ca
			c.issuers.mu.Unlock()
		}
	}
	return ca, nil
}

// kept answers the CAs kept by issuer ID, the current one included.
func (c liveServiceGrantCA) kept() (map[string]xkmssdk.TrustedCA, error) {
	if _, err := c.ca(); err != nil {
		return nil, err
	}
	out := map[string]xkmssdk.TrustedCA{}
	if c.issuers == nil {
		return out, nil
	}
	c.issuers.mu.Lock()
	defer c.issuers.mu.Unlock()
	for id, ca := range c.issuers.byID {
		out[id] = ca
	}
	return out, nil
}

// IssuerOf answers the issuer ID of the kept CA whose key signed cert. A
// certificate no kept CA signed is refused: its revoke could reach no CA.
func (c liveServiceGrantCA) IssuerOf(cert *x509.Certificate) (string, error) {
	kept, err := c.kept()
	if err != nil {
		return "", err
	}
	for id, ca := range kept {
		if signedBy(cert, ca.Public()) {
			return id, nil
		}
	}
	return "", &grants.UnknownIssuerError{Issuer: "of serial " + serialText(cert)}
}

// RevokeAt revokes serial at the kept CA issuer names; an issuer not kept
// is refused.
func (c liveServiceGrantCA) RevokeAt(ctx context.Context, issuer string, serial *big.Int, reason int) error {
	kept, err := c.kept()
	if err != nil {
		return err
	}
	ca, ok := kept[issuer]
	if !ok {
		return &grants.UnknownIssuerError{Issuer: issuer}
	}
	return ca.Revoke(ctx, serial, reason)
}

// signedBy reports whether pub's private key signed cert.
func signedBy(cert *x509.Certificate, pub crypto.PublicKey) bool {
	if cert == nil {
		return false
	}
	parent := &x509.Certificate{PublicKey: pub}
	switch pub.(type) {
	case *ecdsa.PublicKey:
		parent.PublicKeyAlgorithm = x509.ECDSA
	case *rsa.PublicKey:
		parent.PublicKeyAlgorithm = x509.RSA
	case ed25519.PublicKey:
		parent.PublicKeyAlgorithm = x509.Ed25519
	default:
		return false
	}
	return cert.CheckSignatureFrom(parent) == nil
}

// serialText is cert's hex serial, or "none".
func serialText(cert *x509.Certificate) string {
	if cert == nil || cert.SerialNumber == nil {
		return "none"
	}
	return cert.SerialNumber.Text(16)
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
