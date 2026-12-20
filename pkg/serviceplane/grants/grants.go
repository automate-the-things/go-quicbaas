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

// Package grants holds the five grants deploy makes to a service, one
// serviceplane.Grant per kind, each over the subsystem that owns it:
//
//   - identity: an X.509-SVID from the go-xkms CA under the x509-svid
//     profile, spiffe://<tenant>/svc/<name>.<namespace>,
//     recorded as the tenant's;
//   - certificate: a TLS leaf for the registered name from the same CA under
//     the ACME leaf profile, the profile go-xkms ACME issues under;
//   - name: a registration in pkg/registry;
//   - rbac: the stored role of the tenant the manifest's role names, bound
//     to the workload identity;
//   - secrets: the service's secret namespace, bound to the workload
//     identity.
//
// The SVID and the TLS leaf, with their private keys, are kept in the secret
// store under the service's namespace, where the launcher reads them. Every
// grant is an ensure: given the reference a previous deploy made, it keeps it.
// Each Revoke undoes its own Grant and tolerates a reference already gone.
package grants

import (
	"context"
	"crypto"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/registry"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// reasonCessation is RFC 5280 CRLReason cessationOfOperation, the reason an
// undeployed service's certificates are revoked with.
const reasonCessation = 5

// CA is the slice of the go-xkms CA the identity and certificate grants
// use. xkmssdk.TrustedCA satisfies it.
type CA interface {
	SignCSR(ctx context.Context, csrPEM []byte, opts *xkmssdk.TrustedCASignOptions) (*x509.Certificate, error)
	Revoke(ctx context.Context, serial *big.Int, reason int) error
}

// IssuerCA is a CA that keeps every CA it has signed with, by issuer ID,
// so a credential is revoked at the CA that issued it even after the node's
// CA was replaced. A grant made with an IssuerCA records the issuer in its
// reference (<hex serial>@<issuer>). A reference without one (the normal
// reference of a CA that is not an IssuerCA, or one made before references
// carried the issuer) revokes with Revoke at the current CA.
type IssuerCA interface {
	CA
	// IssuerOf answers the issuer ID of the CA that signed cert.
	IssuerOf(cert *x509.Certificate) (string, error)
	// RevokeAt revokes serial at the CA issuer names. An issuer it does not
	// keep is refused with UnknownIssuerError, never revoked elsewhere.
	RevokeAt(ctx context.Context, issuer string, serial *big.Int, reason int) error
}

// UnknownIssuerError refuses a revoke at an issuer the CA does not keep:
// a credential issued by a CA this node neither holds nor has a record of
// (or a CA that is not an IssuerCA asked to revoke at a named issuer). The
// credential is left to expire rather than revoked at the wrong CA: the
// error matches serviceplane.ErrLeftToExpire, which Undeploy and a renewal
// treat as settled.
type UnknownIssuerError struct {
	Issuer string
}

// Error returns a human-readable description.
func (e *UnknownIssuerError) Error() string {
	return "grants: issuer " + e.Issuer + " is not a CA this node keeps; the credential is not revoked at another CA and is left to expire"
}

// Is matches serviceplane.ErrLeftToExpire.
func (e *UnknownIssuerError) Is(target error) bool { return target == serviceplane.ErrLeftToExpire }

// serialRef is a credential reference's serial part: the hex serial and,
// when the grant recorded it, the issuer ID.
type serialRef struct {
	serial *big.Int
	hex    string
	issuer string
}

// parseSerialRef parses <hex serial>[@<issuer>].
func parseSerialRef(kind serviceplane.GrantKind, ref string) (serialRef, error) {
	hexSerial, issuer, hasIssuer := strings.Cut(ref, "@")
	serial, ok := new(big.Int).SetString(hexSerial, 16)
	if !ok || (hasIssuer && issuer == "") {
		return serialRef{}, &RefError{Kind: kind, Ref: ref}
	}
	return serialRef{serial: serial, hex: hexSerial, issuer: issuer}, nil
}

// revokeAt revokes serial at issuer when it is set, and at ca otherwise.
func revokeAt(ctx context.Context, ca CA, issuer string, serial *big.Int) error {
	if issuer == "" {
		return ca.Revoke(ctx, serial, reasonCessation)
	}
	ica, ok := ca.(IssuerCA)
	if !ok {
		return &UnknownIssuerError{Issuer: issuer}
	}
	return ica.RevokeAt(ctx, issuer, serial, reasonCessation)
}

// ACME is go-xkms's re-exported ACME order flow, the issuance step of
// xkmsacme.WorkflowInterface: create the order for the domains, authorize
// them, finalize with the CSR and download the chain. The certificate grant
// orders its leaf through it; it never signs the leaf with the CA directly.
type ACME interface {
	RequestCertificate(ctx context.Context, req *xkmsacme.WorkflowCertRequest) (*xkmsacme.WorkflowCertResponse, error)
}

// SecretStore is the slice of the secrets manager the grants use.
// *secrets.Manager satisfies it.
type SecretStore interface {
	Store(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) error
	Get(ctx context.Context, path string) (map[string][]byte, map[string]string, error)
	Destroy(ctx context.Context, path string) error
	// List answers the paths stored under prefix.
	List(ctx context.Context, prefix string) ([]string, error)
}

// ErrSecretsInUse refuses a secrets grant whose namespace already holds
// secrets the service did not hold it for, or is bound to another identity:
// binding it would hand them to the new workload.
var ErrSecretsInUse = errors.New("the secret namespace is in use")

// ReservedSecretError refuses a deploy whose secret namespace,
// services/<name>/, already holds a secret the plane did not write for this
// service: one at a name the plane reserves for the service's credentials
// (svid, tls, binding), or any other. The plane never overwrites or binds
// it. Cleanup: the tenant deletes the secret at Path through the secrets
// API (its own namespace, so its own secrets:delete), or deploys under
// another name, and deploys again. It matches ErrSecretsInUse.
type ReservedSecretError struct {
	// Namespace is the service's secret namespace, services/<name>/.
	Namespace string
	// Path is the conflicting secret, relative to the tenant.
	Path string
	// Reserved is set when Path is a name the plane writes: svid, tls or
	// binding.
	Reserved bool
	// BoundTo is the identity a binding already at Path names.
	BoundTo string
}

// Error names the conflict and the cleanup.
func (e *ReservedSecretError) Error() string {
	what := "a secret the service does not own"
	if e.Reserved {
		what = "a secret at a name reserved for the service's credentials"
	}
	if e.BoundTo != "" {
		what = "a binding to " + e.BoundTo
	}
	return "grants: secret namespace " + e.Namespace + " already holds " + e.Path + ", " + what +
		"; the plane will not overwrite it: unless it belongs to a running service, delete " + e.Path +
		" with the secrets API and deploy again, or deploy under another name"
}

// Unwrap answers ErrSecretsInUse.
func (e *ReservedSecretError) Unwrap() error { return ErrSecretsInUse }

// NameRegistry is the slice of pkg/registry the name grant uses.
// *registry.Registry satisfies it.
type NameRegistry interface {
	Register(ctx context.Context, inst registry.ServiceInstance, ttl time.Duration) (int64, error)
	Deregister(ctx context.Context, leaseID int64) error
	Renew(ctx context.Context, leaseID int64) (int64, error)
}

// RoleBinder binds a stored role of the tenant, by name, to a principal within a tenant. svid is
// the principal's current SVID, the certificate it logs in with.
// iam.WorkloadRoleBinder satisfies it.
type RoleBinder interface {
	AssignRole(ctx context.Context, tenantID, principal, role string, svid *x509.Certificate) error
	RevokeRole(ctx context.Context, tenantID, principal, role string) error
}

// SPIFFEID is the workload identity of a service, in the platform's
// tenant form spiffe://<tenant>/svc/<name>.<namespace>: a tenant is the trust
// domain of its principals' IDs, the form the go-xkms CA stamps and go-qrdb's
// mTLS login derives the tenant from, so the service authenticates with its
// SVID as itself, in its own tenant. Its workload path is
// svc/<name>.<namespace>, one segment, the namespace
// serviceplane.DefaultNamespace when the manifest names none. The operator's
// trust domain (iam.spiffe_trust_domain) is the cluster's own and no longer
// part of the ID; workloadID still refuses a grant built without one.
func SPIFFEID(_ string, m *serviceplane.Manifest) string {
	return "spiffe://" + m.Tenant + "/" + qrdbsdk.SpiffeKindService + "/" + m.Name + "." + m.NamespaceOrDefault()
}

// workloadID answers the service's SPIFFE ID, refusing a grant built without
// a trust domain.
func workloadID(kind serviceplane.GrantKind, trustDomain string, m *serviceplane.Manifest) (string, error) {
	if trustDomain == "" {
		return "", &ConfigError{Kind: kind, Reason: "no SPIFFE trust domain"}
	}
	return SPIFFEID(trustDomain, m), nil
}

// sameServiceOtherNamespace reports whether id is m's workload identity under
// the same tenant and name in some namespace: the identity a redeploy that
// moves the service to another namespace replaces.
func sameServiceOtherNamespace(_ string, m *serviceplane.Manifest, id string) bool {
	base := "spiffe://" + m.Tenant + "/" + qrdbsdk.SpiffeKindService + "/" + m.Name + "."
	ns, ok := strings.CutPrefix(id, base)
	return ok && ns != "" && !strings.Contains(ns, "/")
}

// SecretPrefix is the service's secret namespace, relative to its tenant:
// the namespace the tenant sees through the secrets service.
func SecretPrefix(m *serviceplane.Manifest) string {
	return "services/" + m.Name + "/"
}

// secretPath is where the plane stores rel, a path in the tenant's
// namespace: under the tenant's scope, tenant/<tenant>/<rel>, the same place
// the secrets service maps the tenant's own rel to. The secret store uses a
// path verbatim, so without the scope two tenants' services of one name
// would share their credentials.
func secretPath(m *serviceplane.Manifest, rel string) string {
	if qrdbsdk.IsSystemTenant(m.Tenant) {
		return rel
	}
	return "tenant/" + m.Tenant + "/" + rel
}

// Paths of the credentials the grants keep for the launcher.
func svidPath(m *serviceplane.Manifest) string { return secretPath(m, SecretPrefix(m)+"svid") }
func tlsPath(m *serviceplane.Manifest) string  { return secretPath(m, SecretPrefix(m)+"tls") }
func bindingPath(m *serviceplane.Manifest) string {
	return secretPath(m, SecretPrefix(m)+"binding")
}

// tenantCtx binds the manifest's tenant, the scope every grant writes in.
func tenantCtx(ctx context.Context, m *serviceplane.Manifest) context.Context {
	return tenantctx.WithTenant(ctx, m.Tenant)
}

// ---------------------------------------------------------------------------
// identity

// Identity grants the workload identity, an X.509-SVID.
type Identity struct {
	CA      CA
	Secrets SecretStore
	// TrustDomain is the operator's SPIFFE trust domain.
	TrustDomain string
	// Validity is the SVID lifetime; zero takes the profile's default.
	Validity time.Duration
	// Now is the clock renewal is judged by; nil is time.Now.
	Now func() time.Time
}

// Kind answers identity.
func (*Identity) Kind() serviceplane.GrantKind { return serviceplane.GrantIdentity }

// Grant issues the SVID, recorded as the tenant's, and keeps it with its
// key. Its reference is <spiffe id>#<hex serial>[@<issuer>]; a prior reference for
// another identity, as one made under another trust domain, is replaced.
func (g *Identity) Grant(ctx context.Context, m *serviceplane.Manifest, prior string) (string, error) {
	id, err := workloadID(serviceplane.GrantIdentity, g.TrustDomain, m)
	if err != nil {
		return "", err
	}
	if held, ok := strings.CutPrefix(prior, id+"#"); ok {
		// Keep the SVID while it is the stored one and not yet due for
		// renewal; otherwise issue its successor, which replaces it in
		// the store, and revoke it below. The RBAC grant then rebinds the
		// principal to the new key.
		cert, err := storedSVID(tenantCtx(ctx, m), g.Secrets, m)
		now := time.Now
		if g.Now != nil {
			now = g.Now
		}
		if err == nil && svidFresh(cert, held, now()) {
			return prior, nil
		}
	}
	// A prior SVID is revoked once its successor is stored; keep it to put
	// back should that revoke fail.
	restore := func(context.Context) error { return nil }
	if _, _, ok := strings.Cut(prior, "#"); ok {
		if restore, err = replaced(tenantCtx(ctx, m), g.Secrets, svidPath(m)); err != nil {
			return "", fmt.Errorf("identity %s: read the prior SVID: %w", id, err)
		}
	}
	serial, err := issue(tenantCtx(ctx, m), g.CA, g.Secrets, svidPath(m), id, nil, caSigner(g.CA, &xkmssdk.TrustedCASignOptions{
		Profile:  xkmssdk.ProfileNameX509SVID,
		Validity: g.Validity,
		TenantID: m.Tenant,
		SANS:     &xkmssdk.TrustedCASubjectAlternativeNames{URIs: []string{id}},
	}))
	if err != nil {
		return "", fmt.Errorf("identity %s: %w", id, err)
	}
	// The new SVID took the prior one's place in the store; revoke the prior.
	// A prior whose issuer this node cannot reach is left to expire (never
	// revoked at another CA) and the renewal stands.
	if _, old, ok := strings.Cut(prior, "#"); ok {
		if err := revokeSerial(tenantCtx(ctx, m), g.CA, serviceplane.GrantIdentity, old); err != nil && !errors.Is(err, serviceplane.ErrLeftToExpire) {
			return "", errors.Join(fmt.Errorf("identity %s: revoke the prior SVID: %w", id, err),
				revokeSerial(tenantCtx(ctx, m), g.CA, serviceplane.GrantIdentity, serial),
				wrapNonNil("restore the prior SVID", restore(tenantCtx(ctx, m))))
		}
	}
	return id + "#" + serial, nil
}

// Revoke revokes the SVID and drops it.
func (g *Identity) Revoke(ctx context.Context, m *serviceplane.Manifest, ref string) error {
	_, serial, ok := strings.Cut(ref, "#")
	if !ok {
		return &RefError{Kind: serviceplane.GrantIdentity, Ref: ref}
	}
	return withdraw(tenantCtx(ctx, m), g.CA, g.Secrets, svidPath(m), serviceplane.GrantIdentity, serial)
}

// ---------------------------------------------------------------------------
// certificate

// Certificate grants a TLS certificate for the registered name.
type Certificate struct {
	// ACME issues the leaf through the ACME order flow; the ACME server
	// sets its lifetime.
	ACME ACME
	// CA revokes the leaf ACME issued.
	CA      CA
	Secrets SecretStore
	// Domain is the DNS zone service names live under: <name>.<tenant>.<Domain>.
	Domain string
	// Now is the clock renewal is judged by; nil is time.Now. A held leaf
	// is renewed once two thirds of its lifetime have passed.
	Now func() time.Time
}

// Kind answers certificate.
func (*Certificate) Kind() serviceplane.GrantKind { return serviceplane.GrantCertificate }

// DNSName is the name the certificate is issued for.
func (g *Certificate) DNSName(m *serviceplane.Manifest) string {
	return m.Name + "." + m.Tenant + "." + g.Domain
}

// Grant issues the leaf and keeps it with its key. Its reference is the hex
// serial, with @<issuer> when the CA is an IssuerCA.
func (g *Certificate) Grant(ctx context.Context, m *serviceplane.Manifest, prior string) (string, error) {
	if g.Domain == "" {
		return "", &ConfigError{Kind: serviceplane.GrantCertificate, Reason: "no domain"}
	}
	if g.ACME == nil {
		return "", &ConfigError{Kind: serviceplane.GrantCertificate, Reason: "no ACME order flow"}
	}
	dns := g.DNSName(m)
	tctx := tenantCtx(ctx, m)
	if prior != "" {
		// Keep the leaf while it is the stored one, for this name, and
		// not yet due for renewal; otherwise issue its successor, which
		// replaces its key and certificate in the store, and revoke it.
		now := time.Now
		if g.Now != nil {
			now = g.Now
		}
		cert, err := storedCert(tctx, g.Secrets, tlsPath(m))
		if err == nil && svidFresh(cert, prior, now()) && cert.Subject.CommonName == dns {
			return prior, nil
		}
	}
	// The prior leaf is revoked once its successor is stored; keep it to
	// put back should that revoke fail.
	restore := func(context.Context) error { return nil }
	if prior != "" {
		var err error
		if restore, err = replaced(tctx, g.Secrets, tlsPath(m)); err != nil {
			return "", fmt.Errorf("certificate %s: read the prior leaf: %w", dns, err)
		}
	}
	// The leaf is ordered through the ACME flow (ProfileNameACMELeaf is
	// the profile the go-xkms ACME server issues under); the CA only
	// revokes it.
	serial, err := issue(tctx, g.CA, g.Secrets, tlsPath(m), dns, []string{dns}, acmeSigner(g.ACME, g.CA, dns))
	if err != nil {
		return "", fmt.Errorf("certificate %s: %w", dns, err)
	}
	// A prior leaf whose issuer this node cannot reach is left to expire
	// (never revoked at another CA) and the renewal stands.
	if prior != "" && prior != serial {
		if err := revokeSerial(tctx, g.CA, serviceplane.GrantCertificate, prior); err != nil && !errors.Is(err, serviceplane.ErrLeftToExpire) {
			return "", errors.Join(fmt.Errorf("certificate %s: revoke the prior leaf: %w", dns, err),
				revokeSerial(tctx, g.CA, serviceplane.GrantCertificate, serial),
				wrapNonNil("restore the prior leaf", restore(tctx)))
		}
	}
	return serial, nil
}

// Revoke revokes the leaf and drops it.
func (g *Certificate) Revoke(ctx context.Context, m *serviceplane.Manifest, ref string) error {
	return withdraw(tenantCtx(ctx, m), g.CA, g.Secrets, tlsPath(m), serviceplane.GrantCertificate, ref)
}

// issue makes a P-256 key with the audited requester-key generator (the
// launcher holds the key, so it cannot stay in a go-xkms keystore), has
// go-xkms build the CSR and the CA sign it, and keeps the certificate and
// key at path. It answers the serial reference: the hex serial, with
// @<issuer> when ca is an IssuerCA. The CSR names cn and, when
// given, carries dns as its DNS SANs, so an ACME issuer that copies the
// request's names issues a leaf valid for them.
func issue(ctx context.Context, ca CA, store SecretStore, path, cn string, dns []string, sign signer) (string, error) {
	key, _, err := dbxkms.GenerateRequesterKey(dbxkms.KeyAlgorithmECDSAP256)
	if err != nil {
		return "", err
	}
	req := &xkmssdk.TrustedCACertificateRequest{Subject: xkmssdk.TrustedCASubject{CommonName: cn}}
	if len(dns) > 0 {
		req.SANS = &xkmssdk.TrustedCASubjectAlternativeNames{DNS: dns}
	}
	csrPEM, err := xkmssdk.CreateCSRWithKey(req, key)
	if err != nil {
		return "", err
	}
	cert, err := sign(ctx, csrPEM)
	if err != nil {
		return "", err
	}
	serial := cert.SerialNumber.Text(16)
	ref, issuer := serial, ""
	if ica, ok := ca.(IssuerCA); ok {
		if issuer, err = ica.IssuerOf(cert); err != nil {
			return "", errors.Join(err, ca.Revoke(ctx, cert.SerialNumber, reasonCessation))
		}
		ref = serial + "@" + issuer
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", errors.Join(err, revokeAt(ctx, ca, issuer, cert.SerialNumber))
	}
	// One PEM bundle, the certificate then the key: the secrets API serves
	// the "data" field, and tls.X509KeyPair loads the bundle as both.
	bundle := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	bundle = append(bundle, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...)
	data := map[string][]byte{"data": bundle}
	if err := store.Store(ctx, path, data, map[string]string{"serial": serial}); err != nil {
		return "", errors.Join(err, revokeAt(ctx, ca, issuer, cert.SerialNumber))
	}
	return ref, nil
}

// signer turns a PEM CSR into its issued certificate.
type signer func(ctx context.Context, csrPEM []byte) (*x509.Certificate, error)

// caSigner signs the CSR with the CA directly, under opts: the workload
// identity's x509-svid path.
func caSigner(ca CA, opts *xkmssdk.TrustedCASignOptions) signer {
	return func(ctx context.Context, csrPEM []byte) (*x509.Certificate, error) {
		return ca.SignCSR(ctx, csrPEM, opts)
	}
}

// acmeSigner orders the leaf for dns through the ACME flow. The chain's
// first certificate must carry the CSR's key and be valid for dns; one that
// is not is revoked and refused.
func acmeSigner(acme ACME, ca CA, dns string) signer {
	return func(ctx context.Context, csrPEM []byte) (*x509.Certificate, error) {
		block, _ := pem.Decode(csrPEM)
		if block == nil {
			return nil, &ACMEOrderError{DNSName: dns, Reason: "the CSR is not PEM"}
		}
		csr, err := x509.ParseCertificateRequest(block.Bytes)
		if err != nil {
			return nil, &ACMEOrderError{DNSName: dns, Reason: "parse the CSR", Err: err}
		}
		resp, err := acme.RequestCertificate(ctx, &xkmsacme.WorkflowCertRequest{
			Domains: []string{dns},
			CSR:     block.Bytes,
		})
		if err != nil {
			return nil, &ACMEOrderError{DNSName: dns, Reason: "order", Err: err}
		}
		if resp == nil {
			return nil, &ACMEOrderError{DNSName: dns, Reason: "the order returned no certificate"}
		}
		leafBlock, _ := pem.Decode([]byte(resp.CertificateChain))
		if leafBlock == nil || leafBlock.Type != "CERTIFICATE" {
			return nil, &ACMEOrderError{DNSName: dns, Reason: "the order returned no certificate"}
		}
		leaf, err := x509.ParseCertificate(leafBlock.Bytes)
		if err != nil {
			return nil, &ACMEOrderError{DNSName: dns, Reason: "parse the issued leaf", Err: err}
		}
		key, ok := leaf.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
		switch {
		case !ok || !key.Equal(csr.PublicKey):
			err = &ACMEOrderError{DNSName: dns, Reason: "the issued leaf does not carry the requested key"}
		case leaf.VerifyHostname(dns) != nil:
			err = &ACMEOrderError{DNSName: dns, Reason: "the issued leaf is not valid for the name"}
		default:
			return leaf, nil
		}
		return nil, errors.Join(err, ca.Revoke(ctx, leaf.SerialNumber, reasonCessation))
	}
}

// ACMEOrderError is an ACME order for a service name that failed or
// returned a leaf the grant cannot use.
type ACMEOrderError struct {
	DNSName string
	Reason  string
	Err     error
}

func (e *ACMEOrderError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("acme order for %s: %s: %v", e.DNSName, e.Reason, e.Err)
	}
	return fmt.Sprintf("acme order for %s: %s", e.DNSName, e.Reason)
}

func (e *ACMEOrderError) Unwrap() error { return e.Err }

// withdraw revokes a serial and destroys the kept credential. A serial
// already revoked and a credential already gone are done, so a partial
// undeploy can be retried.
func withdraw(ctx context.Context, ca CA, store SecretStore, path string, kind serviceplane.GrantKind, ref string) error {
	if _, err := parseSerialRef(kind, ref); err != nil {
		return err
	}
	return errors.Join(revokeSerial(ctx, ca, kind, ref), destroyAbsent(ctx, store, path))
}

// revokeSerial revokes the certificate a serial reference names, at the
// issuer it records (or the current CA when it records none). One the CA
// has already revoked is revoked.
func revokeSerial(ctx context.Context, ca CA, kind serviceplane.GrantKind, ref string) error {
	sr, err := parseSerialRef(kind, ref)
	if err != nil {
		return err
	}
	if err := revokeAt(ctx, ca, sr.issuer, sr.serial); err != nil && !errors.Is(err, xkmsacme.CAErrAlreadyRevoked) {
		return err
	}
	return nil
}

// destroyAbsent destroys the entry at path; one already absent is
// destroyed.
func destroyAbsent(ctx context.Context, store SecretStore, path string) error {
	if err := store.Destroy(ctx, path); err != nil && !qberrors.IsNotFound(err) {
		return err
	}
	return nil
}

// replaced snapshots the credential at path before issue overwrites it and
// answers the function that puts it back, or that destroys the new one when
// there was none.
func replaced(ctx context.Context, store SecretStore, path string) (restore func(context.Context) error, err error) {
	data, meta, err := store.Get(ctx, path)
	if qberrors.IsNotFound(err) {
		return func(c context.Context) error { return destroyAbsent(c, store, path) }, nil
	}
	if err != nil {
		return nil, err
	}
	return func(c context.Context) error { return store.Store(c, path, data, meta) }, nil
}

// wrapNonNil wraps err with what when err is set, and answers nil otherwise.
func wrapNonNil(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}

// ---------------------------------------------------------------------------
// name

// Name registers the service's name in pkg/registry.
type Name struct {
	Registry NameRegistry
	// TTL is the registration lease; the plane's RenewNames renews it while
	// the service runs, which the server does on each recovery tick. Below
	// registry.MinTTL it is raised to MinTTL.
	TTL time.Duration
	// Domain is the zone the name's address is under, as Certificate.Domain.
	Domain string
	// TrustDomain is the operator's SPIFFE trust domain.
	TrustDomain string
}

// Kind answers name.
func (*Name) Kind() serviceplane.GrantKind { return serviceplane.GrantName }

// slotLabel is the DNS label a slot must be to form a slot host.
var slotLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Grant registers the name at the slot host of the slot the instance runs
// in (serviceplane.SlotHost) under the domain, with the first port:
// <name>.<tenant>.<domain>:<port> for the deployed instance and
// <slot>.<name>.<tenant>.<domain>:<port> for a slot instance, so resolving
// the name reaches the active slot. Its reference is <lease>@<address>, or <lease>@<address>#<slot> when the
// context carries the A/B slot (serviceplane.WithSlot) the instance runs in;
// the registration's metadata then names the slot. On a redeploy at the same
// address and slot the prior lease is renewed, or registered anew when it
// has expired; at a new address or slot the prior lease is deregistered
// after the new one is registered, so the name follows the instance and
// never resolves to the old one.
func (g *Name) Grant(ctx context.Context, m *serviceplane.Manifest, prior string) (string, error) {
	if g.Domain == "" {
		return "", &ConfigError{Kind: serviceplane.GrantName, Reason: "no domain"}
	}
	id, err := workloadID(serviceplane.GrantName, g.TrustDomain, m)
	if err != nil {
		return "", err
	}
	slot := serviceplane.SlotOf(ctx)
	if slot != "" && !slotLabel.MatchString(slot) {
		return "", &ConfigError{Kind: serviceplane.GrantName, Reason: "slot is not a DNS label"}
	}
	// The name points at the endpoint the launch published the instance
	// at, so it is registered only once an instance runs, and A/B slots
	// and other tenants exposing the same port never share an address.
	addr := serviceplane.EndpointOf(ctx)
	if addr == "" {
		return "", &ConfigError{Kind: serviceplane.GrantName, Reason: "no instance endpoint: the name is registered after launch"}
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return "", &ConfigError{Kind: serviceplane.GrantName, Reason: "instance endpoint is not host:port"}
	}
	host := serviceplane.SlotHost(m, slot) + "." + g.Domain
	tctx := tenantCtx(ctx, m)
	stale := int64(0)
	if prior != "" {
		lease, priorAddr, priorSlot, err := parseNameRef(prior)
		if err != nil {
			return "", err
		}
		if priorAddr == addr && priorSlot == slot {
			if _, err := g.Registry.Renew(tctx, lease); err == nil {
				return prior, nil
			}
		}
		// The lease expired or cannot be renewed, or the address or slot
		// moved: register anew first and drop the old lease after, so a
		// failed registration leaves the prior one in force and
		// discoverable.
		stale = lease
	}
	meta := map[string]string{"spiffe_id": id, "host": host}
	if slot != "" {
		meta["slot"] = slot
	}
	lease, err := g.Registry.Register(tctx, registry.ServiceInstance{
		ID: m.Name, Service: m.Name, Address: addr,
		Metadata: meta,
	}, g.TTL)
	if err != nil {
		return "", fmt.Errorf("name %s: %w", m.Name, err)
	}
	if stale != 0 {
		// Best effort: the registration already moved to the new lease,
		// and the old one's TTL removes it in any case.
		_ = g.deregister(tctx, stale)
	}
	ref := strconv.FormatInt(lease, 10) + "@" + addr
	if slot != "" {
		ref += "#" + slot
	}
	return ref, nil
}

// deregister revokes a lease; one already expired is gone.
func (g *Name) deregister(ctx context.Context, lease int64) error {
	err := g.Registry.Deregister(ctx, lease)
	var gone *registry.LeaseNotFoundError
	if errors.As(err, &gone) {
		return nil
	}
	return err
}

// parseNameRef splits a name reference into its lease, address and slot. A
// bare lease, as references were before they carried the address, has
// neither; a reference without a #<slot> suffix has no slot.
func parseNameRef(ref string) (int64, string, string, error) {
	leasePart, rest, _ := strings.Cut(ref, "@")
	lease, err := strconv.ParseInt(leasePart, 10, 64)
	if err != nil {
		return 0, "", "", &RefError{Kind: serviceplane.GrantName, Ref: ref}
	}
	addr, slot, _ := strings.Cut(rest, "#")
	return lease, addr, slot, nil
}

// Revoke deregisters the name. A lease already expired is gone.
func (g *Name) Revoke(ctx context.Context, m *serviceplane.Manifest, ref string) error {
	lease, _, _, err := parseNameRef(ref)
	if err != nil {
		return err
	}
	return g.deregister(tenantCtx(ctx, m), lease)
}

// ---------------------------------------------------------------------------
// rbac

// RBAC binds the stored role of the tenant the manifest's role names to the
// workload identity; a role the tenant has not stored refuses the grant.
type RBAC struct {
	Roles RoleBinder
	// Secrets is where the identity grant keeps the SVID the role's
	// principal logs in with.
	Secrets SecretStore
	// TrustDomain is the operator's SPIFFE trust domain.
	TrustDomain string
}

// Kind answers rbac.
func (*RBAC) Kind() serviceplane.GrantKind { return serviceplane.GrantRBAC }

// Grant binds the role. Its reference is <role>@<spiffe id>. A redeploy
// that changes the role binds the new one and unbinds the prior. The
// principal is bound with the SVID the identity grant kept, its login key.
func (g *RBAC) Grant(ctx context.Context, m *serviceplane.Manifest, prior string) (string, error) {
	id, err := workloadID(serviceplane.GrantRBAC, g.TrustDomain, m)
	if err != nil {
		return "", err
	}
	ref := m.Role + "@" + id
	ctx = tenantCtx(ctx, m)
	svid, err := g.svid(ctx, m)
	if err != nil {
		return "", fmt.Errorf("rbac %s: %w", ref, err)
	}
	// Assign even when the reference is unchanged: the identity grant may
	// have renewed the SVID, and the principal's certificate binding must
	// follow the new key. Assigning a held role rebinds it in place.
	if err := g.Roles.AssignRole(ctx, m.Tenant, id, m.Role, svid); err != nil {
		return "", fmt.Errorf("rbac %s: %w", ref, err)
	}
	if prior == ref {
		return ref, nil
	}
	if prior != "" {
		if err := g.revoke(ctx, m, prior); err != nil {
			return "", errors.Join(err, g.Roles.RevokeRole(ctx, m.Tenant, id, m.Role))
		}
	}
	return ref, nil
}

// svid reads the SVID the identity grant kept, the principal's login key.
func (g *RBAC) svid(ctx context.Context, m *serviceplane.Manifest) (*x509.Certificate, error) {
	if g.Secrets == nil {
		return nil, &ConfigError{Kind: serviceplane.GrantRBAC, Reason: "no secret store"}
	}
	return storedSVID(ctx, g.Secrets, m)
}

// storedSVID reads the certificate of the SVID the identity grant keeps for m.
func storedSVID(ctx context.Context, store SecretStore, m *serviceplane.Manifest) (*x509.Certificate, error) {
	cert, err := storedCert(ctx, store, svidPath(m))
	if err != nil {
		return nil, fmt.Errorf("read the SVID: %w", err)
	}
	return cert, nil
}

// storedCert reads the certificate issue stored at path.
func storedCert(ctx context.Context, store SecretStore, path string) (*x509.Certificate, error) {
	data, _, err := store.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	return bundleCert(data, path)
}

// WorkloadCredentials answers the SVID and TLS leaf bundles the identity
// and certificate grants stored for m, each a PEM certificate followed by
// its private key: the initial identity the launcher delivers to the
// service's instance. A bundle that is missing, or holds no certificate or
// no key, is an error, so an instance is never started without it.
func WorkloadCredentials(ctx context.Context, store SecretStore, m *serviceplane.Manifest) (svid, tls []byte, err error) {
	tctx := tenantCtx(ctx, m)
	if svid, err = storedBundle(tctx, store, svidPath(m)); err != nil {
		return nil, nil, fmt.Errorf("read the SVID: %w", err)
	}
	if tls, err = storedBundle(tctx, store, tlsPath(m)); err != nil {
		return nil, nil, fmt.Errorf("read the TLS leaf: %w", err)
	}
	return svid, tls, nil
}

// storedBundle reads the PEM bundle at path and checks it holds a
// certificate and its key.
func storedBundle(ctx context.Context, store SecretStore, path string) ([]byte, error) {
	data, _, err := store.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	if _, err := bundleCert(data, path); err != nil {
		return nil, err
	}
	return data["data"], nil
}

// bundleCert parses the certificate of the PEM bundle a grant stored,
// refusing a bundle without its private key.
func bundleCert(data map[string][]byte, path string) (*x509.Certificate, error) {
	var (
		certDER []byte
		key     bool
	)
	for rest := data["data"]; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		switch {
		case block.Type == "CERTIFICATE" && certDER == nil:
			certDER = block.Bytes
		case block.Type == "PRIVATE KEY":
			key = true
		}
	}
	if certDER == nil {
		return nil, fmt.Errorf("no certificate PEM at %s", path)
	}
	if !key {
		return nil, fmt.Errorf("no private key at %s", path)
	}
	return x509.ParseCertificate(certDER)
}

// svidFresh reports whether the stored SVID is the one ref names and
// has more than a third of its lifetime left: past that, the identity grant
// renews it, so a long-running service never holds an expired credential.
func svidFresh(cert *x509.Certificate, ref string, now time.Time) bool {
	serial, _, _ := strings.Cut(ref, "@")
	if cert == nil || cert.SerialNumber == nil || cert.SerialNumber.Text(16) != serial {
		return false
	}
	life := cert.NotAfter.Sub(cert.NotBefore)
	return now.Before(cert.NotAfter.Add(-life / 3))
}

// Revoke unbinds the role.
func (g *RBAC) Revoke(ctx context.Context, m *serviceplane.Manifest, ref string) error {
	return g.revoke(tenantCtx(ctx, m), m, ref)
}

func (g *RBAC) revoke(ctx context.Context, m *serviceplane.Manifest, ref string) error {
	role, principal, ok := strings.Cut(ref, "@")
	if !ok {
		return &RefError{Kind: serviceplane.GrantRBAC, Ref: ref}
	}
	return g.Roles.RevokeRole(ctx, m.Tenant, principal, role)
}

// ---------------------------------------------------------------------------
// secrets

// Secrets binds the service's secret namespace to its workload identity:
// the binding record names the one principal that may read under it.
type Secrets struct {
	Secrets SecretStore
	// TrustDomain is the operator's SPIFFE trust domain.
	TrustDomain string
}

// Kind answers secrets.
func (*Secrets) Kind() serviceplane.GrantKind { return serviceplane.GrantSecrets }

// Grant writes the binding. Its reference is the namespace.
func (g *Secrets) Grant(ctx context.Context, m *serviceplane.Manifest, prior string) (string, error) {
	id, err := workloadID(serviceplane.GrantSecrets, g.TrustDomain, m)
	if err != nil {
		return "", err
	}
	tctx := tenantCtx(ctx, m)
	data, _, err := g.Secrets.Get(tctx, bindingPath(m))
	if err != nil && !qberrors.IsNotFound(err) {
		return "", fmt.Errorf("secrets %s: %w", SecretPrefix(m), err)
	}
	if err == nil {
		bound := string(data["spiffe_id"])
		switch {
		case bound == id && prior == SecretPrefix(m):
			return prior, nil
		case bound != id && (prior != SecretPrefix(m) || !sameServiceOtherNamespace(g.TrustDomain, m, bound)):
			return "", &ReservedSecretError{Namespace: SecretPrefix(m), Path: SecretPrefix(m) + "binding", Reserved: true, BoundTo: bound}
		}
		// A namespace this service held, bound to its identity in another
		// namespace (a redeploy that moves it): rebind it to the new one.
	}
	if prior != SecretPrefix(m) {
		// A namespace this service did not hold: binding it would hand
		// whatever is under it (left by an earlier service of the name,
		// or written by the plane) to this workload. Only the plane's own
		// credentials for it may be there.
		if err := g.vacant(tctx, m); err != nil {
			return "", err
		}
	}
	// A revoked binding of a namespace the service held (an undeploy that
	// failed part way) is bound anew.
	err = g.Secrets.Store(tctx, bindingPath(m),
		map[string][]byte{"spiffe_id": []byte(id)},
		map[string]string{"bound_to": id, "namespace": SecretPrefix(m)})
	if err != nil {
		return "", fmt.Errorf("secrets %s: %w", SecretPrefix(m), err)
	}
	return SecretPrefix(m), nil
}

// vacant answers ErrSecretsInUse when m's namespace holds anything other
// than the plane's own binding for it. The secrets grant runs before the
// identity and certificate grants, so an SVID or TLS leaf already in the
// namespace is not the plane's and refuses the deploy.
func (g *Secrets) vacant(ctx context.Context, m *serviceplane.Manifest) error {
	prefix := secretPath(m, SecretPrefix(m))
	paths, err := g.Secrets.List(ctx, prefix)
	if err != nil {
		return fmt.Errorf("secrets %s: %w", SecretPrefix(m), err)
	}
	own := map[string]bool{bindingPath(m): true}
	reserved := map[string]bool{}
	for _, n := range []string{"svid", "tls", "binding"} {
		reserved[SecretPrefix(m)+n] = true
	}
	for _, p := range paths {
		full := p
		if !strings.HasPrefix(full, prefix) {
			full = prefix + strings.TrimPrefix(p, "/")
		}
		if !own[full] {
			rel := strings.TrimPrefix(full, secretPath(m, ""))
			return &ReservedSecretError{Namespace: SecretPrefix(m), Path: rel, Reserved: reserved[rel]}
		}
	}
	return nil
}

// Revoke removes the binding. A binding already gone is removed.
func (g *Secrets) Revoke(ctx context.Context, m *serviceplane.Manifest, _ string) error {
	return destroyAbsent(tenantCtx(ctx, m), g.Secrets, bindingPath(m))
}

// ---------------------------------------------------------------------------

// Config is what All needs to build the five grants.
type Config struct {
	// ACME is the ACME order flow the certificate grant issues through.
	ACME     ACME
	CA       CA
	Secrets  SecretStore
	Registry NameRegistry
	Roles    RoleBinder
	// Domain is the zone service names live under.
	Domain string
	// TrustDomain is the operator's SPIFFE trust domain, the one the go-xkms
	// CA issues under and go-qrdb login pins (iam.spiffe_trust_domain).
	TrustDomain string
	// SVIDValidity and NameTTL are optional. NameTTL is the name lease,
	// DefaultNameTTL when zero; the plane's RenewNames renews it, which the
	// server runs on each recovery tick.
	SVIDValidity time.Duration
	NameTTL      time.Duration
}

// DefaultNameTTL is the name lease when Config.NameTTL is zero. It is longer
// than the server's one-minute recovery tick, which renews it, so a running
// service's name never lapses between two renewals.
const DefaultNameTTL = 3 * time.Minute

// All builds the five grants in deploy order. Every dependency is
// required.
func All(c Config) ([]serviceplane.Grant, error) {
	switch {
	case c.CA == nil:
		return nil, &ConfigError{Reason: "no CA"}
	case c.ACME == nil:
		return nil, &ConfigError{Reason: "no ACME order flow"}
	case c.Secrets == nil:
		return nil, &ConfigError{Reason: "no secret store"}
	case c.Registry == nil:
		return nil, &ConfigError{Reason: "no registry"}
	case c.Roles == nil:
		return nil, &ConfigError{Reason: "no role binder"}
	case c.Domain == "":
		return nil, &ConfigError{Reason: "no domain"}
	}
	if err := validTrustDomain(c.TrustDomain); err != nil {
		return nil, err
	}
	td := c.TrustDomain
	nameTTL := c.NameTTL
	if nameTTL == 0 {
		nameTTL = DefaultNameTTL
	}
	return []serviceplane.Grant{
		&Secrets{Secrets: c.Secrets, TrustDomain: td},
		&Identity{CA: c.CA, Secrets: c.Secrets, TrustDomain: td, Validity: c.SVIDValidity},
		&Certificate{ACME: c.ACME, CA: c.CA, Secrets: c.Secrets, Domain: c.Domain},
		&Name{Registry: c.Registry, TTL: nameTTL, Domain: c.Domain, TrustDomain: td},
		&RBAC{Roles: c.Roles, Secrets: c.Secrets, TrustDomain: td},
	}, nil
}

// validTrustDomain refuses a trust domain a SPIFFE ID cannot carry as its
// bare host: empty, or one with a path, port, user or other part.
func validTrustDomain(td string) error {
	if td == "" {
		return &ConfigError{Reason: "no SPIFFE trust domain"}
	}
	u, err := url.Parse("spiffe://" + td)
	if err != nil || u.Host != td || u.Port() != "" || u.Path != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return &ConfigError{Reason: fmt.Sprintf("SPIFFE trust domain %q is not a bare host", td)}
	}
	return nil
}

// RefError reports a grant reference that grant kind never made.
type RefError struct {
	Kind serviceplane.GrantKind
	Ref  string
}

// Error returns a human-readable description.
func (e *RefError) Error() string {
	return fmt.Sprintf("grants: %s: malformed reference %q", e.Kind, e.Ref)
}

// ConfigError reports a grant built without what it needs.
type ConfigError struct {
	Kind   serviceplane.GrantKind
	Reason string
}

// Error returns a human-readable description.
func (e *ConfigError) Error() string {
	if e.Kind == "" {
		return "grants: " + e.Reason
	}
	return "grants: " + string(e.Kind) + ": " + e.Reason
}
