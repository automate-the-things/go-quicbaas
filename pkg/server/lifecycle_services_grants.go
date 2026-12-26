package server

import (
	"bytes"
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
	"fmt"
	"math/big"
	"strings"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"

	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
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
	if s.clientCASnapshot().ca == nil {
		return nil, &ServicePlaneGrantsError{Missing: "certificate authority"}
	}
	// A CA whose key the grants cannot verify (ML-DSA) is refused here,
	// before any grant is attempted.
	if ca := s.serviceGrantCA(); ca != nil {
		if err := serviceGrantKeySupported(ca.Public()); err != nil {
			return nil, err
		}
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
	// The issuer record lives beside the service records, so a credential
	// a replaced CA signed still names its issuer after a restart.
	tx, err := s.sdlcTransactor(client)
	if err != nil {
		return nil, err
	}
	sysKV := newSystemKVClient(client.KV())
	writer, err := cas.NewWriter(tx, sysKV, nil)
	if err != nil {
		return nil, err
	}
	if err := s.attachServiceGrantIssuerStore(ctx, writer, serviceplane.QRDBReader(sysKV)); err != nil {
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
		Secrets:     &nodeSecrets{manager: s.secretsManager},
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
// (grants.IssuerCA). Each issuer is also recorded in the platform shard
// (serviceGrantIssuerPrefix): its ID and the PKIX DER of its public key, never
// private key material. The record survives a restart: a credential signed
// by a CA replaced before the restart still resolves its issuer (IssuerOf),
// and RetainServiceGrantCA hands the replaced CA back so RevokeAt reaches it.
// Until it is handed back, a revoke at that issuer is refused with
// ServiceGrantIssuerOfflineError, never sent to the current CA; an issuer
// neither kept nor recorded is refused with grants.UnknownIssuerError.
type liveServiceGrantCA struct {
	current func() xkmssdk.TrustedCA
	issuers *serviceGrantIssuers
}

// serviceGrantIssuers is the issuer-ID-to-CA record liveServiceGrantCA keeps:
// the live CAs by issuer ID, and the recorded public keys of every issuer
// seen, loaded from and written to store when the plane has one.
type serviceGrantIssuers struct {
	mu       sync.Mutex
	byID     map[string]xkmssdk.TrustedCA
	recorded map[string]crypto.PublicKey
	guard    serviceplane.Guard
	kv       serviceplane.Reader
}

// serviceGrantIssuerPrefix is where the issuer record lives in go-qrdb's
// reserved "__sys:" namespace, beside the service records; a key is the
// prefix and the issuer ID, its value the PKIX DER of the issuer's public key.
const serviceGrantIssuerPrefix = "__sys:serviceplane/issuers/"

// serviceGrantsCA is the grants CA of the node's service plane. Every plane
// the node builds shares its issuer record.
func (s *Server) serviceGrantsCA() liveServiceGrantCA {
	return liveServiceGrantCA{current: s.serviceGrantCA, issuers: s.serviceGrantIssuerSet()}
}

// serviceGrantIssuerSet is the node's issuer record, built once.
func (s *Server) serviceGrantIssuerSet() *serviceGrantIssuers {
	s.serviceGrantIssuersOnce.Do(func() {
		s.serviceGrantIssuers = &serviceGrantIssuers{
			byID:     map[string]xkmssdk.TrustedCA{},
			recorded: map[string]crypto.PublicKey{},
		}
	})
	return s.serviceGrantIssuers
}

// attached reports whether the plane's grants were built on this node:
// attachServiceGrantIssuerStore ran and gave the record its store.
func (set *serviceGrantIssuers) attached() bool {
	set.mu.Lock()
	defer set.mu.Unlock()
	return set.guard != nil
}

// ServiceGrantIssuerRecordError reports an issuer record the node cannot
// read or write in the platform shard.
type ServiceGrantIssuerRecordError struct {
	Issuer string
	Cause  error
}

// Error implements error.
func (e *ServiceGrantIssuerRecordError) Error() string {
	return "service grants: issuer record " + e.Issuer + ": " + e.Cause.Error()
}

// Unwrap returns the cause.
func (e *ServiceGrantIssuerRecordError) Unwrap() error { return e.Cause }

// ServiceGrantIssuerOfflineError reports a revoke at an issuer the node has
// recorded but holds no CA for: the CA was replaced before a restart and has
// not been handed back with RetainServiceGrantCA.
type ServiceGrantIssuerOfflineError struct {
	Issuer string
}

// Error implements error.
func (e *ServiceGrantIssuerOfflineError) Error() string {
	return "service grants: issuer " + e.Issuer + " is recorded but its CA is not held by this node; hand it back with RetainServiceGrantCA; until then the credential is left to expire"
}

// Is matches serviceplane.ErrLeftToExpire: the credential is not revoked
// anywhere, and Undeploy and a renewal settle it to expiry.
func (e *ServiceGrantIssuerOfflineError) Is(target error) bool {
	return target == serviceplane.ErrLeftToExpire
}

// attachServiceGrantIssuerStore loads the issuer record from kv and writes
// every issuer seen from now on through guard. A record whose key does not
// name the SHA-256 of its public key is refused.
func (s *Server) attachServiceGrantIssuerStore(ctx context.Context, guard serviceplane.Guard, kv serviceplane.Reader) error {
	set := s.serviceGrantIssuerSet()
	loaded := map[string]crypto.PublicKey{}
	err := kv.Scan(ctx, serviceGrantIssuerPrefix, func(key string, value []byte) error {
		id := strings.TrimPrefix(key, serviceGrantIssuerPrefix)
		sum := sha256.Sum256(value)
		if hex.EncodeToString(sum[:]) != id {
			return &ServiceGrantIssuerRecordError{Issuer: id, Cause: errors.New("the key does not name the recorded public key")}
		}
		pub, err := x509.ParsePKIXPublicKey(value)
		if err != nil {
			return &ServiceGrantIssuerRecordError{Issuer: id, Cause: err}
		}
		loaded[id] = pub
		return nil
	})
	if err != nil {
		return err
	}
	set.mu.Lock()
	set.guard, set.kv = guard, kv
	for id, pub := range loaded {
		set.recorded[id] = pub
	}
	pending := map[string]crypto.PublicKey{}
	for id, ca := range set.byID {
		if _, ok := set.recorded[id]; !ok {
			pending[id] = ca.Public()
		}
	}
	set.mu.Unlock()
	for id, pub := range pending {
		if err := set.record(ctx, id, pub); err != nil {
			return err
		}
	}
	return nil
}

// RetainServiceGrantCA hands the node a CA that issued service grants before
// it was replaced (UpdateCA) and the node restarted, so a revoke of those
// grants reaches it. The CA joins the issuer record; the current CA is
// unchanged.
func (s *Server) RetainServiceGrantCA(ctx context.Context, ca xkmssdk.TrustedCA) error {
	if ca == nil {
		return errServiceGrantNoCA
	}
	return s.serviceGrantIssuerSet().keep(ctx, ca)
}

// keep adds ca to the live CAs and records its issuer.
func (set *serviceGrantIssuers) keep(ctx context.Context, ca xkmssdk.TrustedCA) error {
	if err := serviceGrantKeySupported(ca.Public()); err != nil {
		return err
	}
	id, err := serviceGrantIssuerID(ca)
	if err != nil {
		return err
	}
	set.mu.Lock()
	set.byID[id] = ca
	set.mu.Unlock()
	return set.record(ctx, id, ca.Public())
}

// record writes the issuer's public key under its ID once a store is
// attached; an issuer already recorded is left as it is.
func (set *serviceGrantIssuers) record(ctx context.Context, id string, pub crypto.PublicKey) error {
	set.mu.Lock()
	_, done := set.recorded[id]
	guard := set.guard
	set.mu.Unlock()
	if done || guard == nil {
		return nil
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return &ServiceGrantIssuerError{Cause: err}
	}
	created, err := guard.Create(ctx, serviceGrantIssuerPrefix+id, der)
	if err != nil {
		return &ServiceGrantIssuerRecordError{Issuer: id, Cause: err}
	}
	if !created {
		held, err := set.kv.Get(ctx, serviceGrantIssuerPrefix+id)
		if err != nil {
			return &ServiceGrantIssuerRecordError{Issuer: id, Cause: err}
		}
		if !bytes.Equal(held, der) {
			return &ServiceGrantIssuerRecordError{Issuer: id, Cause: errors.New("a different public key is recorded under this issuer")}
		}
	}
	set.mu.Lock()
	set.recorded[id] = pub
	set.mu.Unlock()
	return nil
}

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

// ca answers the node's current CA, kept and recorded under its issuer ID.
// A CA whose key type the grants cannot verify is refused
// (ServiceGrantCAKeyError) before it signs anything.
func (c liveServiceGrantCA) ca(ctx context.Context) (xkmssdk.TrustedCA, error) {
	ca := c.current()
	if ca == nil {
		return nil, errServiceGrantNoCA
	}
	if c.issuers != nil {
		if err := c.issuers.keep(ctx, ca); err != nil {
			return nil, err
		}
	} else if err := serviceGrantKeySupported(ca.Public()); err != nil {
		return nil, err
	}
	return ca, nil
}

// kept answers the CAs kept by issuer ID, the current one included, and the
// recorded public keys of issuers whose CA the node no longer holds.
func (c liveServiceGrantCA) kept(ctx context.Context) (map[string]xkmssdk.TrustedCA, map[string]crypto.PublicKey, error) {
	if _, err := c.ca(ctx); err != nil {
		return nil, nil, err
	}
	live := map[string]xkmssdk.TrustedCA{}
	offline := map[string]crypto.PublicKey{}
	if c.issuers == nil {
		return live, offline, nil
	}
	c.issuers.mu.Lock()
	defer c.issuers.mu.Unlock()
	for id, ca := range c.issuers.byID {
		live[id] = ca
	}
	for id, pub := range c.issuers.recorded {
		if _, ok := live[id]; !ok {
			offline[id] = pub
		}
	}
	return live, offline, nil
}

// IssuerOf answers the issuer ID of the kept or recorded CA whose key signed
// cert. A certificate no such CA signed is refused: its revoke could reach no
// CA.
func (c liveServiceGrantCA) IssuerOf(cert *x509.Certificate) (string, error) {
	live, offline, err := c.kept(context.Background())
	if err != nil {
		return "", err
	}
	for id, ca := range live {
		if signedBy(cert, ca.Public()) {
			return id, nil
		}
	}
	for id, pub := range offline {
		if signedBy(cert, pub) {
			return id, nil
		}
	}
	return "", &grants.UnknownIssuerError{Issuer: "of serial " + serialText(cert)}
}

// RevokeAt revokes serial at the kept CA issuer names. An issuer recorded
// but not held is refused (ServiceGrantIssuerOfflineError), an issuer
// neither kept nor recorded too (grants.UnknownIssuerError); neither reaches
// another CA.
func (c liveServiceGrantCA) RevokeAt(ctx context.Context, issuer string, serial *big.Int, reason int) error {
	live, offline, err := c.kept(ctx)
	if err != nil {
		return err
	}
	if ca, ok := live[issuer]; ok {
		return ca.Revoke(ctx, serial, reason)
	}
	if _, ok := offline[issuer]; ok {
		return &ServiceGrantIssuerOfflineError{Issuer: issuer}
	}
	return &grants.UnknownIssuerError{Issuer: issuer}
}

// ServiceGrantCAKeyError reports a CA whose public key type the service
// grants cannot verify a credential against (only ECDSA, RSA and Ed25519
// are; an ML-DSA CA is refused), so no grant can name its issuer or revoke
// at it. The node refuses the grants when it builds them, and any grant
// while such a CA is current, before anything is signed.
type ServiceGrantCAKeyError struct {
	KeyType string
}

// Error implements error.
func (e *ServiceGrantCAKeyError) Error() string {
	return "service grants: the CA's " + e.KeyType + " key is not supported (ECDSA, RSA or Ed25519 only)"
}

// serviceGrantKeySupported refuses a CA public key signedBy cannot verify.
func serviceGrantKeySupported(pub crypto.PublicKey) error {
	switch pub.(type) {
	case *ecdsa.PublicKey, *rsa.PublicKey, ed25519.PublicKey:
		return nil
	}
	return &ServiceGrantCAKeyError{KeyType: fmt.Sprintf("%T", pub)}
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
	ca, err := c.ca(ctx)
	if err != nil {
		return nil, err
	}
	return ca.SignCSR(ctx, csrPEM, opts)
}

// Revoke revokes serial with the node's current CA.
func (c liveServiceGrantCA) Revoke(ctx context.Context, serial *big.Int, reason int) error {
	ca, err := c.ca(ctx)
	if err != nil {
		return err
	}
	return ca.Revoke(ctx, serial, reason)
}
