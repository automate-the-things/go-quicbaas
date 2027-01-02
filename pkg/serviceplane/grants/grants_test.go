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

package grants

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/registry"
	"github.com/jeremyhahn/go-quicbaas/pkg/registry/registrytest"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// roles records role bindings: tenant|principal|role -> role, and the SVID
// each tenant|principal was last bound with.
type roles struct {
	mu    sync.Mutex
	bound map[string]string
	svids map[string]*x509.Certificate
	err   error
}

func (r *roles) AssignRole(_ context.Context, tenant, principal, role string, svid *x509.Certificate) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.bound[tenant+"|"+principal+"|"+role] = role
	r.svids[tenant+"|"+principal] = svid
	return nil
}

func (r *roles) RevokeRole(_ context.Context, tenant, principal, role string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.bound, tenant+"|"+principal+"|"+role)
	return nil
}

// trustDomain is the operator trust domain the tests issue under.
const trustDomain = "quicbaas.test"

type env struct {
	ca      xkmssdk.TrustedCA
	secrets *secrets.Manager
	reg     *registry.Registry
	roles   *roles
	acme    *fakeACME
	grants  []serviceplane.Grant
}

func newEnv(t *testing.T) *env {
	t.Helper()
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	require.NoError(t, err)
	e := &env{
		ca:      xkmsca.New(t, "serviceplane grants "+t.Name()),
		secrets: mgr,
		reg:     registry.New(registrytest.NewMemoryBackend()),
		roles:   &roles{bound: map[string]string{}, svids: map[string]*x509.Certificate{}},
	}
	e.acme = &fakeACME{ca: e.ca}
	e.grants, err = All(Config{ACME: e.acme, CA: e.ca, Secrets: e.secrets, Registry: e.reg, Roles: e.roles, Domain: "svc.example", TrustDomain: trustDomain})
	require.NoError(t, err)
	return e
}

// fakeACME stands in for go-xkms's ACME order flow: it signs the order's
// CSR through the test CA under the ACME leaf profile and records each
// order. err fails the order; swapKey signs a CSR for another key instead.
type fakeACME struct {
	ca      CA
	mu      sync.Mutex
	orders  []*xkmsacme.WorkflowCertRequest
	issued  []*x509.Certificate
	err     error
	swapKey bool
}

func (f *fakeACME) RequestCertificate(ctx context.Context, req *xkmsacme.WorkflowCertRequest) (*xkmsacme.WorkflowCertResponse, error) {
	f.mu.Lock()
	f.orders = append(f.orders, req)
	fail, swap := f.err, f.swapKey
	f.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	csrDER := req.CSR
	if swap {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		if csrDER, err = x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: req.Domains[0]}, DNSNames: req.Domains}, key); err != nil {
			return nil, err
		}
	}
	tenant, _ := tenantctx.Lookup(ctx)
	leaf, err := f.ca.SignCSR(ctx, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER}), &xkmssdk.TrustedCASignOptions{
		Profile:  xkmssdk.ProfileNameACMELeaf,
		TenantID: tenant,
	})
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.issued = append(f.issued, leaf)
	f.mu.Unlock()
	return &xkmsacme.WorkflowCertResponse{
		CertificateChain: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})),
	}, nil
}

func (e *env) grant(k serviceplane.GrantKind) serviceplane.Grant {
	for _, g := range e.grants {
		if g.Kind() == k {
			return g
		}
	}
	return nil
}

func (e *env) kept(t *testing.T, tenant, path string) *x509.Certificate {
	t.Helper()
	data, _, err := e.secrets.Get(tenantctx.WithTenant(callertest.APIContext(), tenant), path)
	require.NoError(t, err)
	var cert *x509.Certificate
	key := false
	for rest := data["data"]; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		switch {
		case block.Type == "CERTIFICATE" && cert == nil:
			cert, err = x509.ParseCertificate(block.Bytes)
			require.NoError(t, err)
		case block.Type == "PRIVATE KEY":
			key = true
		}
	}
	require.NotNil(t, cert, "a CERTIFICATE block in the bundle")
	require.True(t, key, "a PRIVATE KEY block in the bundle")
	return cert
}

func (e *env) revoked(t *testing.T, cert *x509.Certificate) bool {
	t.Helper()
	revoked, err := e.ca.IsRevoked(cert.SerialNumber)
	require.NoError(t, err)
	return revoked
}

func TestIdentity_IssuesAnX509SVIDAndRevokesIt(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantIdentity)
	ctx := callertest.APIContext()

	ref, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(ref, "spiffe://acme/svc/web.default#"), ref)

	cert := e.kept(t, "acme", "tenant/acme/services/web/svid")
	require.Len(t, cert.URIs, 1)
	assert.Equal(t, "spiffe://acme/svc/web.default", cert.URIs[0].String(), "the SVID carries the one SPIFFE ID")
	assert.Empty(t, cert.DNSNames)
	assert.Contains(t, cert.ExtKeyUsage, x509.ExtKeyUsageClientAuth)
	assert.Contains(t, cert.ExtKeyUsage, x509.ExtKeyUsageServerAuth)
	assert.Equal(t, cert.SerialNumber.Text(16), strings.SplitN(ref, "#", 2)[1])

	// The SVID logs in the way every platform workload does.
	tenant, err := qrdbsdk.TenantFromCert(cert, trustDomain)
	require.NoError(t, err, "the SVID passes the platform login rule")
	assert.Equal(t, "acme", tenant)
	id, err := qrdbsdk.WorkloadFromCert(cert)
	require.NoError(t, err)
	assert.Equal(t, qrdbsdk.SpiffeKindService, id.Kind)
	assert.Equal(t, "web.default", id.Name, "the workload path is <name>.<namespace>, one segment")

	again, err := g.Grant(ctx, m, ref)
	require.NoError(t, err)
	assert.Equal(t, ref, again, "a redeploy keeps the identity")

	require.NoError(t, g.Revoke(ctx, m, ref))
	assert.True(t, e.revoked(t, cert))
	_, _, err = e.secrets.Get(tenantctx.WithTenant(ctx, "acme"), "tenant/acme/services/web/svid")
	assert.Error(t, err, "the SVID and its key are dropped")

	var bad *RefError
	assert.ErrorAs(t, g.Revoke(ctx, m, "no-serial"), &bad)
}

func TestIdentity_ReissuesAnSVIDUnderAnotherIDAndRevokesTheOld(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantIdentity)
	ctx := callertest.APIContext()

	first, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	old := e.kept(t, "acme", "tenant/acme/services/web/svid")

	// A ref from before the platform SPIFFE form names another identity.
	legacy := "spiffe://acme/svc/web#" + strings.SplitN(first, "#", 2)[1]
	ref, err := g.Grant(ctx, m, legacy)
	require.NoError(t, err)
	assert.NotEqual(t, first, ref, "a new SVID is issued")
	assert.True(t, strings.HasPrefix(ref, SPIFFEID(trustDomain, m)+"#"), ref)
	assert.True(t, e.revoked(t, old), "the SVID under the old ID is revoked")
	assert.False(t, e.revoked(t, e.kept(t, "acme", "tenant/acme/services/web/svid")))
}

func TestGrants_RefuseAnEmptyTrustDomain(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	ctx := callertest.APIContext()
	for name, g := range map[string]serviceplane.Grant{
		"identity": &Identity{CA: e.ca, Secrets: e.secrets},
		"rbac":     &RBAC{Roles: e.roles},
		"secrets":  &Secrets{Secrets: e.secrets},
	} {
		_, err := g.Grant(ctx, m, "")
		var cfg *ConfigError
		assert.ErrorAs(t, err, &cfg, name)
	}
}

func TestCertificate_IssuesTheRegisteredNamesLeaf(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantCertificate)
	ctx := callertest.APIContext()

	ref, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	cert := e.kept(t, "acme", "tenant/acme/services/web/tls")
	assert.Equal(t, []string{"web.acme.svc.example"}, cert.DNSNames)
	assert.Equal(t, cert.SerialNumber.Text(16), ref)

	require.NoError(t, g.Revoke(ctx, m, ref))
	assert.True(t, e.revoked(t, cert))

	_, err = (&Certificate{ACME: e.acme, CA: e.ca, Secrets: e.secrets}).Grant(ctx, m, "")
	var cfg *ConfigError
	assert.ErrorAs(t, err, &cfg)
}

func TestCertificate_OrdersTheLeafThroughACME(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	ctx := callertest.APIContext()

	ref, err := e.grant(serviceplane.GrantCertificate).Grant(ctx, m, "")
	require.NoError(t, err)
	require.Len(t, e.acme.orders, 1)
	order := e.acme.orders[0]
	assert.Equal(t, []string{"web.acme.svc.example"}, order.Domains)
	csr, err := x509.ParseCertificateRequest(order.CSR)
	require.NoError(t, err, "the order carries a DER CSR")
	cert := e.kept(t, "acme", "tenant/acme/services/web/tls")
	kept, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	require.NoError(t, err)
	ordered, err := x509.MarshalPKIXPublicKey(csr.PublicKey)
	require.NoError(t, err)
	assert.Equal(t, ordered, kept, "the kept leaf is the ordered key's")
	require.Len(t, e.acme.issued, 1)
	assert.Equal(t, e.acme.issued[0].SerialNumber.Text(16), ref, "the grant keeps the leaf ACME issued")
}

func TestCertificate_ALeafForAnotherKeyIsRefusedAndRevoked(t *testing.T) {
	e := newEnv(t)
	e.acme.swapKey = true
	m := serviceplanetest.Manifest("acme", "web")
	ctx := callertest.APIContext()

	_, err := e.grant(serviceplane.GrantCertificate).Grant(ctx, m, "")
	var order *ACMEOrderError
	require.ErrorAs(t, err, &order)
	require.Len(t, e.acme.issued, 1, "%v", err)
	assert.True(t, e.revoked(t, e.acme.issued[0]), "the unusable leaf is revoked")
	_, _, err = e.secrets.Get(tenantctx.WithTenant(ctx, "acme"), "tenant/acme/services/web/tls")
	assert.Error(t, err, "nothing is kept")
}

func TestCertificate_AFailedOrderGrantsNothing(t *testing.T) {
	e := newEnv(t)
	e.acme.err = errors.New("order refused")
	m := serviceplanetest.Manifest("acme", "web")
	ctx := callertest.APIContext()

	_, err := e.grant(serviceplane.GrantCertificate).Grant(ctx, m, "")
	var order *ACMEOrderError
	require.ErrorAs(t, err, &order)
	assert.ErrorIs(t, err, e.acme.err)
	assert.Empty(t, e.acme.issued)
	_, _, err = e.secrets.Get(tenantctx.WithTenant(ctx, "acme"), "tenant/acme/services/web/tls")
	assert.Error(t, err, "nothing is kept")
}

func TestName_RegistersInTheTenantsRegistry(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantName)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	_, err := g.Grant(ctx, m, "")
	var cfg *ConfigError
	require.ErrorAs(t, err, &cfg, "no name is registered before an instance runs")
	_, err = g.Grant(serviceplane.WithEndpoint(ctx, "web"), m, "")
	require.ErrorAs(t, err, &cfg, "an endpoint is host:port")

	ref, err := g.Grant(serviceplane.WithEndpoint(ctx, "node-a.example:31001"), m, "")
	require.NoError(t, err)
	got, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "node-a.example:31001", got[0].Address, "the name points at the instance's endpoint")
	assert.Equal(t, "web.acme.svc.example", got[0].Metadata["host"])
	assert.Equal(t, "spiffe://acme/svc/web.default", got[0].Metadata["spiffe_id"])

	other, _, err := e.reg.Resolve(tenantctx.WithTenant(ctx, "globex"), "web")
	require.NoError(t, err)
	assert.Empty(t, other, "another tenant does not see the name")

	require.NoError(t, g.Revoke(ctx, m, ref))
	got, _, err = e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, g.Revoke(ctx, m, ref), "a name already gone is revoked")
}

func TestName_RedeployMovesThePort(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantName)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	m.Ports = []serviceplane.Port{{Name: "https", Port: 8443, Protocol: "tcp"}}
	first := serviceplane.WithEndpoint(ctx, "node-a.example:31001")
	ref, err := g.Grant(first, m, "")
	require.NoError(t, err)
	same, err := g.Grant(first, m, ref)
	require.NoError(t, err)
	assert.Equal(t, ref, same, "a redeploy at the same endpoint renews the lease")

	// The relaunched instance is published at another host port.
	ctx = serviceplane.WithEndpoint(ctx, "node-a.example:31002")
	moved, err := g.Grant(ctx, m, ref)
	require.NoError(t, err)
	assert.NotEqual(t, ref, moved)
	got, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "node-a.example:31002", got[0].Address)

	// The same endpoint in another slot registers a new lease for it.
	slotted, err := g.Grant(serviceplane.WithSlot(ctx, "b"), m, moved)
	require.NoError(t, err)
	movedLease, _, _, err := parseNameRef(moved)
	require.NoError(t, err)
	slottedLease, addr, slot, err := parseNameRef(slotted)
	require.NoError(t, err)
	assert.NotEqual(t, movedLease, slottedLease, "a slot change registers a new lease")
	assert.Equal(t, "node-a.example:31002", addr)
	assert.Equal(t, "b", slot)
	got, _, err = e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "b", got[0].Metadata["slot"])
	assert.Equal(t, "b.web.acme.svc.example", got[0].Metadata["host"])
	assert.Equal(t, "node-a.example:31002", got[0].Address)
	_, err = e.reg.Renew(acme, movedLease)
	assert.Error(t, err, "the prior lease is deregistered")
	moved = slotted

	require.NoError(t, g.Revoke(ctx, m, moved))
	got, _, err = e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestPlane_SwitchSlotMovesTheRegisteredName(t *testing.T) {
	e := newEnv(t)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.Plane(t)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	svc, err := plane.Get(ctx, "acme", "web")
	require.NoError(t, err)
	deployed, _, _, err := parseNameRef(svc.Grants[serviceplane.GrantName])
	require.NoError(t, err)

	// named checks the name resolves to one registration, for slot, on a
	// lease other than gone, and that gone is no longer registered.
	named := func(slot string, gone int64) int64 {
		t.Helper()
		names, _, err := e.reg.Resolve(acme, "web")
		require.NoError(t, err)
		require.Len(t, names, 1)
		assert.Equal(t, slot, names[0].Metadata["slot"])
		got, err := plane.Get(ctx, "acme", "web")
		require.NoError(t, err)
		lease, _, refSlot, err := parseNameRef(got.Grants[serviceplane.GrantName])
		require.NoError(t, err)
		assert.Equal(t, slot, refSlot)
		assert.NotEqual(t, gone, lease, "the name moved to a new lease")
		_, err = e.reg.Renew(acme, gone)
		assert.Error(t, err, "the prior lease is deregistered")
		return lease
	}

	rel := &serviceplane.Release{Kind: serviceplane.ReleaseService, Version: "2.0.0", Manifest: svc.Manifest}
	require.NoError(t, plane.FillSlot(ctx, 1, "b", rel))
	require.NoError(t, plane.SwitchSlot(ctx, 1, "acme", "web", "b"))
	onB := named("b", deployed)

	require.NoError(t, plane.FillSlot(ctx, 2, "a", rel))
	require.NoError(t, plane.SwitchSlot(ctx, 2, "acme", "web", "a"))
	onA := named("a", onB)

	// The lease runs out; the renewal registers it again for slot a.
	require.NoError(t, e.reg.Deregister(acme, onA))
	_, err = plane.RenewNames(ctx)
	require.NoError(t, err)
	named("a", onA)
}

// TestPlane_RequestRoutesToTheActiveSlot resolves the service name after each
// slot switch and follows the address to the launcher: the request reaches
// the instance of the slot the rollout switched to.
// TestPlane_RequestRoutesToTheActiveSlotEndpoint checks the name is
// registered at the endpoint the launcher published, after the launch and
// again at each switch.
func TestPlane_RequestRoutesToTheActiveSlotEndpoint(t *testing.T) {
	e := newEnv(t)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.Plane(t)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	svc, err := plane.Get(ctx, "acme", "web")
	require.NoError(t, err)

	// route resolves the name, as a client would, and returns the address
	// and the release version of the instance a request to it reaches.
	route := func(t *testing.T) (string, string) {
		t.Helper()
		names, _, err := e.reg.Resolve(acme, "web")
		require.NoError(t, err)
		require.Len(t, names, 1)
		addr := names[0].Address
		host, ok := strings.CutSuffix(names[0].Metadata["host"], ".svc.example")
		require.True(t, ok, "host %q is not under the domain", names[0].Metadata["host"])
		version, ok := rt.Launcher.ServingAt(addr)
		require.True(t, ok, "no instance is published at %q", addr)
		hostVersion, ok := rt.Launcher.Serving(host)
		require.True(t, ok, "no instance serves %q", host)
		require.Equal(t, hostVersion, version, "the endpoint and the host name the same instance")
		return addr, version
	}

	addr, _ := route(t)
	assert.Equal(t, serviceplanetest.Endpoint("acme", "web", ""), addr, "the deployed instance's endpoint")

	relB := &serviceplane.Release{Kind: serviceplane.ReleaseService, Version: "2.0.0", Manifest: svc.Manifest}
	require.NoError(t, plane.FillSlot(ctx, 1, "b", relB))
	require.NoError(t, plane.SwitchSlot(ctx, 1, "acme", "web", "b"))
	addr, version := route(t)
	assert.Equal(t, "2.0.0", version)
	assert.Equal(t, serviceplanetest.Endpoint("acme", "web", "b"), addr, "the name moved to slot b's endpoint")

	relA := &serviceplane.Release{Kind: serviceplane.ReleaseService, Version: "3.0.0", Manifest: svc.Manifest}
	require.NoError(t, plane.FillSlot(ctx, 2, "a", relA))
	require.NoError(t, plane.SwitchSlot(ctx, 2, "acme", "web", "a"))
	addr, version = route(t)
	assert.Equal(t, "3.0.0", version)
	assert.Equal(t, serviceplanetest.Endpoint("acme", "web", "a"), addr, "the name moved to slot a's endpoint")

	// The lease runs out; the renewal registers the name again for slot a.
	got, err := plane.Get(ctx, "acme", "web")
	require.NoError(t, err)
	lease, _, _, err := parseNameRef(got.Grants[serviceplane.GrantName])
	require.NoError(t, err)
	require.NoError(t, e.reg.Deregister(acme, lease))
	_, err = plane.RenewNames(ctx)
	require.NoError(t, err)
	_, version = route(t)
	assert.Equal(t, "3.0.0", version)
}

func TestName_RefusesASlotThatIsNotADNSLabel(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantName)
	ctx := callertest.APIContext()

	_, err := g.Grant(serviceplane.WithSlot(ctx, "B_bad"), m, "")
	var cfg *ConfigError
	require.True(t, errors.As(err, &cfg), "got %v", err)
	got, _, err := e.reg.Resolve(tenantctx.WithTenant(ctx, "acme"), "web")
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestPlane_DeployRefusesAPrefixWithExistingSecrets(t *testing.T) {
	e := newEnv(t)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.Plane(t)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")
	m := serviceplanetest.Manifest("acme", "web")

	left := map[string][]byte{"data": []byte("not the new workload's")}
	require.NoError(t, e.secrets.Store(acme, secretPath(m, "services/web/x"), left, nil))

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.ErrorIs(t, err, serviceplane.ErrGrant)
	require.ErrorIs(t, err, ErrSecretsInUse)
	_, _, err = e.secrets.Get(acme, bindingPath(m))
	assert.True(t, qberrors.IsNotFound(err), "no binding is written: %v", err)
	data, _, err := e.secrets.Get(acme, secretPath(m, "services/web/x"))
	require.NoError(t, err)
	assert.Equal(t, left["data"], data["data"], "the existing secret is unchanged")
}

// TestDeploy_ExistingSecretAtCredentialPathIsRefused: a secret the tenant
// already keeps where the plane would write the SVID or the TLS leaf refuses
// the deploy before any credential is issued, and the secret is unchanged.
func TestDeploy_ExistingSecretAtCredentialPathIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		path func(*serviceplane.Manifest) string
	}{
		{"svid", svidPath},
		{"tls", tlsPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ca := &revokeFailCA{CA: e.ca, fail: big.NewInt(-1)}
			var err error
			e.grants, err = All(Config{ACME: &fakeACME{ca: ca}, CA: ca, Secrets: e.secrets, Registry: e.reg, Roles: e.roles, Domain: "svc.example", TrustDomain: trustDomain})
			require.NoError(t, err)
			rt := serviceplanetest.NewRuntime(t)
			rt.Grants = e.grants
			plane := rt.Plane(t)
			ctx := callertest.APIContext()
			acme := tenantctx.WithTenant(ctx, "acme")
			m := serviceplanetest.Manifest("acme", "web")

			kept := map[string][]byte{"data": []byte("the tenant's own")}
			require.NoError(t, e.secrets.Store(acme, tc.path(m), kept, nil))

			_, err = plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
			require.ErrorIs(t, err, ErrSecretsInUse)
			data, _, err := e.secrets.Get(acme, tc.path(m))
			require.NoError(t, err)
			assert.Equal(t, kept["data"], data["data"], "the existing secret is unchanged")
			ca.mu.Lock()
			defer ca.mu.Unlock()
			assert.Empty(t, ca.signed, "no credential is issued")
		})
	}
}

// F10: a tenant secret already at a reserved services/<name>/svid, tls or
// binding name refuses the deploy with a ReservedSecretError naming the
// conflict and its cleanup; once the tenant deletes it, the deploy goes
// through.
func TestDeploy_ReservedSecretNameIsRefusedUntilTheTenantDeletesIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		path func(*serviceplane.Manifest) string
	}{
		{"svid", svidPath},
		{"tls", tlsPath},
		{"binding", bindingPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			rt := serviceplanetest.NewRuntime(t)
			rt.Grants = e.grants
			plane := rt.Plane(t)
			ctx := callertest.APIContext()
			acme := tenantctx.WithTenant(ctx, "acme")
			m := serviceplanetest.Manifest("acme", "web")
			require.NoError(t, e.secrets.Store(acme, tc.path(m), map[string][]byte{"data": []byte("the tenant's own")}, nil))

			_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
			var reserved *ReservedSecretError
			require.ErrorAs(t, err, &reserved)
			require.ErrorIs(t, err, ErrSecretsInUse)
			assert.Equal(t, "services/web/", reserved.Namespace)
			assert.Equal(t, "services/web/"+tc.name, reserved.Path)
			assert.True(t, reserved.Reserved)
			assert.Contains(t, err.Error(), "services/web/"+tc.name)
			assert.Contains(t, err.Error(), "delete services/web/"+tc.name+" with the secrets API")

			// The documented cleanup: the tenant deletes its secret.
			require.NoError(t, e.secrets.Destroy(acme, tc.path(m)))
			svc, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
			require.NoError(t, err)
			assert.Equal(t, serviceplane.StateRunning, svc.State)
		})
	}
}

func TestPlane_UndeployLeftoverSecretBlocksANewDeploy(t *testing.T) {
	e := newEnv(t)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.Plane(t)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")
	m := serviceplanetest.Manifest("acme", "web")

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	// The workload keeps a secret in its namespace, which outlives it.
	require.NoError(t, e.secrets.Store(acme, secretPath(m, "services/web/db"), map[string][]byte{"data": []byte("pw")}, nil))
	require.NoError(t, plane.Undeploy(ctx, "acme", "web"))

	_, err = plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.ErrorIs(t, err, serviceplane.ErrGrant)
	require.ErrorIs(t, err, ErrSecretsInUse)
	_, _, err = e.secrets.Get(acme, bindingPath(m))
	assert.True(t, qberrors.IsNotFound(err), "no binding is written: %v", err)
}

func TestPlane_RedeployKeepsItsSecretsBinding(t *testing.T) {
	e := newEnv(t)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.RollingPlane(t)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")
	m := serviceplanetest.Manifest("acme", "web")

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	require.NoError(t, e.secrets.Store(acme, secretPath(m, "services/web/db"), map[string][]byte{"data": []byte("pw")}, nil))

	svc, err := plane.Redeploy(ctx, "acme", rt.SignRelease(t, "acme", "web"))
	require.NoError(t, err)
	assert.Equal(t, SecretPrefix(m), svc.Grants[serviceplane.GrantSecrets])
	data, _, err := e.secrets.Get(acme, bindingPath(m))
	require.NoError(t, err)
	id, err := workloadID(serviceplane.GrantSecrets, trustDomain, m)
	require.NoError(t, err)
	assert.Equal(t, id, string(data["spiffe_id"]), "the binding stays the service's")
}

func TestName_AnExpiredLeaseIsRegisteredAgain(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantName)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")
	ctx = serviceplane.WithEndpoint(ctx, "node-a.example:31001")

	ref, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	lease, _, _, err := parseNameRef(ref)
	require.NoError(t, err)
	// The lease runs out while the service is down.
	require.NoError(t, e.reg.Deregister(acme, lease))

	again, err := g.Grant(ctx, m, ref)
	require.NoError(t, err)
	assert.NotEqual(t, ref, again, "an expired lease is replaced")
	got, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, got, 1, "the name resolves again")
	require.NoError(t, g.Revoke(ctx, m, again))
}

func TestName_RevokeAcceptsABareLeaseRef(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantName)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	ref, err := g.Grant(serviceplane.WithEndpoint(ctx, "node-a.example:31001"), m, "")
	require.NoError(t, err)
	bare, _, ok := strings.Cut(ref, "@")
	require.True(t, ok, "the reference carries the address: %s", ref)
	require.NoError(t, g.Revoke(ctx, m, bare))
	got, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	assert.Empty(t, got)
	var bad *RefError
	assert.ErrorAs(t, g.Revoke(ctx, m, "x@web.acme.svc.example"), &bad)
}

func TestRBAC_BindsTheBuiltInRoleToTheIdentity(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantRBAC)
	ctx := callertest.APIContext()

	_, err := g.Grant(ctx, m, "")
	require.Error(t, err, "no SVID yet: the principal has no login key")
	assert.Empty(t, e.roles.bound)

	_, err = e.grant(serviceplane.GrantIdentity).Grant(ctx, m, "")
	require.NoError(t, err)
	ref, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	assert.Equal(t, m.Role+"@spiffe://acme/svc/web.default", ref)
	assert.Contains(t, e.roles.bound, "acme|spiffe://acme/svc/web.default|"+m.Role)
	bound := e.roles.svids["acme|spiffe://acme/svc/web.default"]
	require.NotNil(t, bound, "the principal is bound with the identity grant's SVID")
	assert.Equal(t, e.kept(t, "acme", "tenant/acme/services/web/svid").SerialNumber, bound.SerialNumber)

	moved := *m
	moved.Role = "auditor"
	ref2, err := g.Grant(ctx, &moved, ref)
	require.NoError(t, err)
	assert.Equal(t, "auditor@spiffe://acme/svc/web.default", ref2)
	assert.Contains(t, e.roles.bound, "acme|spiffe://acme/svc/web.default|auditor")
	assert.NotContains(t, e.roles.bound, "acme|spiffe://acme/svc/web.default|"+m.Role, "a role change unbinds the prior role")

	require.NoError(t, g.Revoke(ctx, &moved, ref2))
	assert.Empty(t, e.roles.bound)
}

// TestIdentity_RenewsAnSVIDBeforeItExpires keeps a fresh SVID, renews one
// past two thirds of its lifetime or already expired, revokes the renewed
// one, and has the RBAC grant rebind the principal to the new key while its
// role reference is unchanged.
func TestIdentity_RenewsAnSVIDBeforeItExpires(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	id, ok := e.grant(serviceplane.GrantIdentity).(*Identity)
	require.True(t, ok)
	rbac := e.grant(serviceplane.GrantRBAC)
	ctx := callertest.APIContext()
	const principal = "acme|spiffe://acme/svc/web.default"

	first, err := id.Grant(ctx, m, "")
	require.NoError(t, err)
	role, err := rbac.Grant(ctx, m, "")
	require.NoError(t, err)
	issued := e.kept(t, "acme", "tenant/acme/services/web/svid")

	// Fresh: the SVID is kept.
	id.Now = func() time.Time { return issued.NotBefore.Add(time.Second) }
	again, err := id.Grant(ctx, m, first)
	require.NoError(t, err)
	assert.Equal(t, first, again, "a fresh SVID is kept")

	for name, at := range map[string]time.Time{
		"due for renewal": issued.NotAfter.Add(-issued.NotAfter.Sub(issued.NotBefore) / 4),
		"expired":         issued.NotAfter.Add(time.Hour),
	} {
		t.Run(name, func(t *testing.T) {
			held := e.kept(t, "acme", "tenant/acme/services/web/svid")
			prior := SPIFFEID(trustDomain, m) + "#" + held.SerialNumber.Text(16)
			id.Now = func() time.Time { return at }
			if name == "expired" {
				id.Now = func() time.Time { return held.NotAfter.Add(time.Hour) }
			} else {
				id.Now = func() time.Time { return held.NotAfter.Add(-held.NotAfter.Sub(held.NotBefore) / 4) }
			}
			ref, err := id.Grant(ctx, m, prior)
			require.NoError(t, err)
			assert.NotEqual(t, prior, ref, "the SVID is renewed")
			renewed := e.kept(t, "acme", "tenant/acme/services/web/svid")
			assert.NotEqual(t, held.SerialNumber, renewed.SerialNumber)
			assert.Equal(t, SPIFFEID(trustDomain, m)+"#"+renewed.SerialNumber.Text(16), ref)
			assert.True(t, e.revoked(t, held), "the renewed SVID is revoked")
			assert.False(t, e.revoked(t, renewed))

			// The role is unchanged, so its reference is too, but the
			// principal's binding follows the new key.
			ref2, err := rbac.Grant(ctx, m, role)
			require.NoError(t, err)
			assert.Equal(t, role, ref2)
			bound := e.roles.svids[principal]
			require.NotNil(t, bound)
			assert.Equal(t, renewed.SerialNumber, bound.SerialNumber, "the binding is refreshed to the renewed SVID")
		})
	}
}

func TestSecrets_BindsTheNamespaceToTheIdentity(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantSecrets)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	ref, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	assert.Equal(t, "services/web/", ref)
	data, meta, err := e.secrets.Get(acme, "tenant/acme/services/web/binding")
	require.NoError(t, err)
	assert.Equal(t, "spiffe://acme/svc/web.default", string(data["spiffe_id"]))
	assert.Equal(t, "spiffe://acme/svc/web.default", meta["bound_to"])

	require.NoError(t, g.Revoke(ctx, m, ref))
	_, _, err = e.secrets.Get(acme, "tenant/acme/services/web/binding")
	assert.Error(t, err)
}

// The namespace the secrets grant reserved, and the SVID the identity grant
// then wrote in it, stay the reserving service's: its redeploy keeps them,
// and another owner's grant over the same namespace is refused as in use.
func TestSecrets_ReservedNamespaceRefusesAnotherOwner(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	ref, err := e.grant(serviceplane.GrantSecrets).Grant(ctx, m, "")
	require.NoError(t, err)
	_, err = e.grant(serviceplane.GrantIdentity).Grant(ctx, m, "")
	require.NoError(t, err)

	again, err := e.grant(serviceplane.GrantSecrets).Grant(ctx, m, ref)
	require.NoError(t, err, "the reserving service keeps its namespace")
	assert.Equal(t, ref, again)

	// Another owner: the namespace's binding names another workload. A
	// workload ID no longer carries the trust domain, so the other owner is
	// another service's identity in the tenant.
	const otherOwner = "spiffe://acme/svc/intruder.default"
	require.NoError(t, e.secrets.Store(acme, bindingPath(m),
		map[string][]byte{"spiffe_id": []byte(otherOwner)}, map[string]string{"bound_to": otherOwner}))
	_, err = e.grant(serviceplane.GrantSecrets).Grant(ctx, m, "")
	require.ErrorIs(t, err, ErrSecretsInUse)
	_, err = e.grant(serviceplane.GrantSecrets).Grant(ctx, m, ref)
	require.ErrorIs(t, err, ErrSecretsInUse)

	data, _, err := e.secrets.Get(acme, bindingPath(m))
	require.NoError(t, err)
	assert.Equal(t, otherOwner, string(data["spiffe_id"]), "the binding is not handed over")
	_, _, err = e.secrets.Get(acme, svidPath(m))
	require.NoError(t, err, "the SVID stays in the reserved namespace")
}

// TestIdentity_NamespaceIsPartOfTheWorkloadPath: the workload path is
// svc/<name>.<namespace>, one segment, and a redeploy into another namespace
// reissues the SVID under the new identity and rebinds the namespace the
// service held, while another service's binding is still refused.
func TestIdentity_NamespaceIsPartOfTheWorkloadPath(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	m.Namespace = "team-a"
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	const want = "spiffe://acme/svc/web.team-a"
	require.Equal(t, want, SPIFFEID("quicbaas.test", m))

	secretsRef, err := e.grant(serviceplane.GrantSecrets).Grant(ctx, m, "")
	require.NoError(t, err)
	idRef, err := e.grant(serviceplane.GrantIdentity).Grant(ctx, m, "")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(idRef, want+"#"), "identity ref %q", idRef)
	cert, err := storedSVID(acme, e.secrets, m)
	require.NoError(t, err)
	require.Len(t, cert.URIs, 1)
	assert.Equal(t, want, cert.URIs[0].String())
	tenant, err := qrdbsdk.TenantFromCert(cert, "quicbaas.test")
	require.NoError(t, err)
	assert.Equal(t, "acme", tenant, "go-qrdb derives the service's tenant from its SVID")

	moved := serviceplanetest.Manifest("acme", "web")
	moved.Namespace = "team-b"
	again, err := e.grant(serviceplane.GrantSecrets).Grant(ctx, moved, secretsRef)
	require.NoError(t, err, "the namespace the service held follows it to its new identity")
	assert.Equal(t, secretsRef, again)
	data, _, err := e.secrets.Get(acme, bindingPath(moved))
	require.NoError(t, err)
	assert.Equal(t, SPIFFEID("quicbaas.test", moved), string(data["spiffe_id"]))
	newID, err := e.grant(serviceplane.GrantIdentity).Grant(ctx, moved, idRef)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(newID, SPIFFEID("quicbaas.test", moved)+"#"), "the SVID is reissued under the new identity")

	_, err = e.grant(serviceplane.GrantSecrets).Grant(ctx, m, "")
	require.ErrorIs(t, err, ErrSecretsInUse, "a service that did not hold the namespace is refused")
	other := serviceplanetest.Manifest("acme", "webx")
	assert.False(t, sameServiceOtherNamespace("quicbaas.test", other, SPIFFEID("quicbaas.test", m)))
	assert.False(t, sameServiceOtherNamespace("quicbaas.test", m, SPIFFEID("quicbaas.test", m)+"/x"))
}

func TestAll_RequiresEveryDependency(t *testing.T) {
	e := newEnv(t)
	full := Config{ACME: e.acme, CA: e.ca, Secrets: e.secrets, Registry: e.reg, Roles: e.roles, Domain: "d", TrustDomain: trustDomain}
	without := func(mutate func(*Config)) Config { c := full; mutate(&c); return c }
	for name, c := range map[string]Config{
		"acme":               without(func(c *Config) { c.ACME = nil }),
		"ca":                 without(func(c *Config) { c.CA = nil }),
		"secrets":            without(func(c *Config) { c.Secrets = nil }),
		"registry":           without(func(c *Config) { c.Registry = nil }),
		"roles":              without(func(c *Config) { c.Roles = nil }),
		"domain":             without(func(c *Config) { c.Domain = "" }),
		"trust domain":       without(func(c *Config) { c.TrustDomain = "" }),
		"trust domain path":  without(func(c *Config) { c.TrustDomain = "quicbaas.test/x" }),
		"trust domain port":  without(func(c *Config) { c.TrustDomain = "quicbaas.test:8443" }),
		"trust domain user":  without(func(c *Config) { c.TrustDomain = "u@quicbaas.test" }),
		"trust domain query": without(func(c *Config) { c.TrustDomain = "quicbaas.test?x" }),
	} {
		_, err := All(c)
		var cfg *ConfigError
		assert.ErrorAs(t, err, &cfg, "without %s", name)
	}
	gs, err := All(full)
	require.NoError(t, err)
	for i, g := range gs {
		assert.Equal(t, serviceplane.GrantKinds[i], g.Kind(), "deploy order")
	}
}

func TestAll_NameHasTheDefaultTTL(t *testing.T) {
	e := newEnv(t)
	full := Config{ACME: e.acme, CA: e.ca, Secrets: e.secrets, Registry: e.reg, Roles: e.roles, Domain: "d", TrustDomain: trustDomain}
	nameOf := func(c Config) *Name {
		t.Helper()
		gs, err := All(c)
		require.NoError(t, err)
		for _, g := range gs {
			if n, ok := g.(*Name); ok {
				return n
			}
		}
		t.Fatal("All holds no Name grant")
		return nil
	}
	assert.Greater(t, DefaultNameTTL, time.Minute, "the lease outlives the one-minute renewal tick")
	assert.Equal(t, DefaultNameTTL, nameOf(full).TTL, "a zero NameTTL is the default")
	set := full
	set.NameTTL = 5 * time.Minute
	assert.Equal(t, 5*time.Minute, nameOf(set).TTL, "a set NameTTL is kept")
}

// TestPlane_DeployGrantsAndUndeployRevokesThemAll drives the real plane over
// the five real grants.
func TestPlane_DeployGrantsAndUndeployRevokesThemAll(t *testing.T) {
	e := newEnv(t)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.RollingPlane(t)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	svc, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	require.Len(t, svc.Grants, len(serviceplane.GrantKinds))
	svid := e.kept(t, "acme", "tenant/acme/services/web/svid")
	leaf := e.kept(t, "acme", "tenant/acme/services/web/tls")
	names, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, names, 1)
	require.Len(t, e.roles.bound, 1)

	again, err := plane.Redeploy(ctx, "acme", rt.SignRelease(t, "acme", "web"))
	require.NoError(t, err)
	for kind, held := range svc.Grants {
		if kind == serviceplane.GrantName {
			continue
		}
		assert.Equal(t, held, again.Grants[kind], "a redeploy keeps the %s grant", kind)
	}
	assert.Contains(t, again.Grants[serviceplane.GrantName], "@"+again.Slot+".web.acme.",
		"the name follows the switched slot")
	names, _, err = e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, names, 1, "the switch leaves one registered name")
	assert.False(t, e.revoked(t, svid))

	require.NoError(t, plane.Undeploy(ctx, "acme", "web"))
	assert.True(t, e.revoked(t, svid), "undeploy revokes the SVID")
	assert.True(t, e.revoked(t, leaf), "undeploy revokes the certificate")
	names, _, err = e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	assert.Empty(t, names, "undeploy deregisters the name")
	assert.Empty(t, e.roles.bound, "undeploy unbinds the role")
	_, _, err = e.secrets.Get(acme, "tenant/acme/services/web/binding")
	assert.Error(t, err, "undeploy unbinds the secrets")
}

func TestPlane_RenewNamesReRegistersAnExpiredName(t *testing.T) {
	e := newEnv(t)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.Plane(t)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	svc, err := plane.Get(ctx, "acme", "web")
	require.NoError(t, err)
	lease, _, _, err := parseNameRef(svc.Grants[serviceplane.GrantName])
	require.NoError(t, err)

	renewed, err := plane.RenewNames(ctx)
	require.NoError(t, err)
	assert.Empty(t, renewed, "a live lease is renewed in place")
	got, err := plane.Get(ctx, "acme", "web")
	require.NoError(t, err)
	assert.Equal(t, svc.Grants[serviceplane.GrantName], got.Grants[serviceplane.GrantName])
	assert.Equal(t, svc.Revision, got.Revision)
	assert.Equal(t, svc.UpdatedAt, got.UpdatedAt, "a live lease writes nothing")

	// The lease runs out.
	require.NoError(t, e.reg.Deregister(acme, lease))
	renewed, err = plane.RenewNames(ctx)
	require.NoError(t, err)
	require.Len(t, renewed, 1)
	assert.Equal(t, "acme", renewed[0].Tenant)
	assert.Equal(t, "web", renewed[0].Name)
	got, err = plane.Get(ctx, "acme", "web")
	require.NoError(t, err)
	assert.NotEqual(t, svc.Grants[serviceplane.GrantName], got.Grants[serviceplane.GrantName], "the new lease is stored")
	assert.Equal(t, svc.Revision, got.Revision)
	names, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, names, 1, "the name resolves again")

	// A halted service is not renewed.
	halted, err := plane.MarkHalted(ctx, "acme", "web", "test")
	require.NoError(t, err)
	lease, _, _, err = parseNameRef(halted.Grants[serviceplane.GrantName])
	require.NoError(t, err)
	require.NoError(t, e.reg.Deregister(acme, lease))
	renewed, err = plane.RenewNames(ctx)
	require.NoError(t, err)
	assert.Empty(t, renewed)
	names, _, err = e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	assert.Empty(t, names, "a halted service's name is not registered")
}

// TestPlane_TwoTenantsDeployTheSameName checks two tenants' services of one
// name keep their own credentials, and undeploying one leaves the other's.
func TestPlane_TwoTenantsDeployTheSameName(t *testing.T) {
	e := newEnv(t)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.Plane(t)
	ctx := callertest.APIContext()

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	_, err = plane.Deploy(ctx, "globex", rt.Sign(t, "globex", "web"))
	require.NoError(t, err)

	acmeSVID := e.kept(t, "acme", "tenant/acme/services/web/svid")
	globexSVID := e.kept(t, "globex", "tenant/globex/services/web/svid")
	acmeTLS := e.kept(t, "acme", "tenant/acme/services/web/tls")
	globexTLS := e.kept(t, "globex", "tenant/globex/services/web/tls")
	assert.NotEqual(t, acmeSVID.SerialNumber, globexSVID.SerialNumber)
	assert.NotEqual(t, acmeSVID.URIs[0].String(), globexSVID.URIs[0].String())
	assert.NotEqual(t, acmeTLS.SerialNumber, globexTLS.SerialNumber)
	binding := func(tenant string) string {
		data, _, gerr := e.secrets.Get(tenantctx.WithTenant(ctx, tenant), "tenant/"+tenant+"/services/web/binding")
		require.NoError(t, gerr)
		return string(data["spiffe_id"])
	}
	assert.Equal(t, "spiffe://acme/svc/web.default", binding("acme"))
	assert.Equal(t, "spiffe://globex/svc/web.default", binding("globex"))

	require.NoError(t, plane.Undeploy(ctx, "acme", "web"))
	assert.True(t, e.revoked(t, acmeSVID))
	kept := e.kept(t, "globex", "tenant/globex/services/web/svid")
	assert.Equal(t, globexSVID.SerialNumber, kept.SerialNumber, "globex keeps its SVID")
	assert.False(t, e.revoked(t, kept), "globex's SVID is not revoked")
	assert.Equal(t, globexTLS.SerialNumber, e.kept(t, "globex", "tenant/globex/services/web/tls").SerialNumber)
	assert.Equal(t, "spiffe://globex/svc/web.default", binding("globex"))
}

// TestPlane_AFailedGrantRevokesTheOnesMade checks a refused role binding
// leaves no SVID, certificate or name behind.
func TestPlane_AFailedGrantRevokesTheOnesMade(t *testing.T) {
	e := newEnv(t)
	e.roles.err = errors.New("role not found")
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.Plane(t)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.Error(t, err)
	for _, path := range []string{"tenant/acme/services/web/svid", "tenant/acme/services/web/tls"} {
		_, _, gerr := e.secrets.Get(acme, path)
		assert.Error(t, gerr, "%s is dropped", path)
	}
	names, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	assert.Empty(t, names)
}

// losingGuard arbitrates writes over an in-memory store, as
// serviceplanetest's guard does, and loses every Swap while lose is set.
type losingGuard struct {
	mu   sync.Mutex
	kv   *kvstore.Store
	lose bool
}

func (g *losingGuard) Create(ctx context.Context, key string, value []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok, err := g.kv.Exists(ctx, key); err != nil || ok {
		return false, err
	}
	return true, g.kv.Put(ctx, key, value)
}

func (g *losingGuard) Swap(ctx context.Context, key string, held, next []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lose {
		return false, nil
	}
	return g.kv.CompareAndSwap(ctx, key, held, next)
}

func (g *losingGuard) Delete(ctx context.Context, key string, held []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lose {
		return false, nil
	}
	cur, err := g.kv.Get(ctx, key)
	if qberrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Equal(cur, held) {
		return false, nil
	}
	return true, g.kv.Delete(ctx, key)
}

func (g *losingGuard) setLose(lose bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lose = lose
}

// losingLauncher launches by making the guard lose the settlement write.
type losingLauncher struct{ guard *losingGuard }

func (l losingLauncher) Launch(context.Context, *serviceplane.Service) error {
	l.guard.setLose(true)
	return nil
}

func (losingLauncher) Halt(context.Context, *serviceplane.Service) error { return nil }

// TestPlane_ALostDeploySettlementStillRevokesOnUndeploy checks a deploy
// whose final write is lost leaves every real grant on the record, so the
// recovered service's undeploy revokes them all.
func TestPlane_ALostDeploySettlementStillRevokesOnUndeploy(t *testing.T) {
	e := newEnv(t)
	rt := serviceplanetest.NewRuntime(t)
	kv := kvstore.NewMemory()
	guard := &losingGuard{kv: kv}
	store, err := serviceplane.NewStore(guard, kv)
	require.NoError(t, err)
	var clockMu sync.Mutex
	clock := time.Unix(1_800_000_000, 0).UTC()
	now := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clock
	}
	plane, err := serviceplane.NewPlane(serviceplane.Config{
		Store: store, Verifier: rt.Verifier, Launcher: losingLauncher{guard: guard}, Grants: e.grants, Now: now,
	})
	require.NoError(t, err)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	_, err = plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.Error(t, err, "the settlement write is lost")
	guard.setLose(false)
	svid := e.kept(t, "acme", "tenant/acme/services/web/svid")
	leaf := e.kept(t, "acme", "tenant/acme/services/web/tls")

	clockMu.Lock()
	clock = clock.Add(serviceplane.DefaultStaleClaim + time.Second)
	clockMu.Unlock()
	_, err = plane.MarkHalted(ctx, "acme", "web", "claim abandoned")
	require.NoError(t, err)
	require.NoError(t, plane.Undeploy(ctx, "acme", "web"))

	assert.True(t, e.revoked(t, svid), "undeploy revokes the SVID")
	assert.True(t, e.revoked(t, leaf), "undeploy revokes the certificate")
	names, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	assert.Empty(t, names, "undeploy deregisters the name")
	assert.Empty(t, e.roles.bound, "undeploy unbinds the role")
	_, _, err = e.secrets.Get(acme, "tenant/acme/services/web/binding")
	assert.Error(t, err, "undeploy unbinds the secrets")
}

func TestIdentity_RevokeTwiceSucceeds(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	ctx := callertest.APIContext()
	for _, k := range []serviceplane.GrantKind{serviceplane.GrantIdentity, serviceplane.GrantCertificate} {
		g := e.grant(k)
		ref, err := g.Grant(ctx, m, "")
		require.NoError(t, err)
		require.NoError(t, g.Revoke(ctx, m, ref))
		assert.NoError(t, g.Revoke(ctx, m, ref), "%s: an already revoked, already dropped credential is revoked", k)
	}
}

func TestSecrets_RevokeTwiceSucceeds(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantSecrets)
	ctx := callertest.APIContext()
	ref, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	require.NoError(t, g.Revoke(ctx, m, ref))
	assert.NoError(t, g.Revoke(ctx, m, ref), "a binding already gone is revoked")
}

// flakyRegistry fails Deregister with err while it is set.
type flakyRegistry struct {
	NameRegistry
	mu     sync.Mutex
	err    error
	regErr error
}

func (r *flakyRegistry) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

func (r *flakyRegistry) failRegister(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.regErr = err
}

func (r *flakyRegistry) Register(ctx context.Context, inst registry.ServiceInstance, ttl time.Duration) (int64, error) {
	r.mu.Lock()
	err := r.regErr
	r.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return r.NameRegistry.Register(ctx, inst, ttl)
}

func keys(m map[serviceplane.GrantKind]string) []serviceplane.GrantKind {
	var out []serviceplane.GrantKind
	for _, k := range serviceplane.GrantKinds {
		if _, ok := m[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

// A redeploy after an undeploy that failed part way grants anew what the
// undeploy revoked: a live TLS leaf and secrets binding, not dead references.
func TestPlane_RedeployAfterAPartialUndeployGrantsAnew(t *testing.T) {
	e := newEnv(t)
	flaky := &flakyRegistry{NameRegistry: e.reg}
	e.grant(serviceplane.GrantName).(*Name).Registry = flaky
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.RollingPlane(t)
	ctx := callertest.APIContext()

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	leaf := e.kept(t, "acme", "tenant/acme/services/web/tls")

	flaky.fail(errors.New("registry unavailable"))
	require.ErrorIs(t, plane.Undeploy(ctx, "acme", "web"), serviceplane.ErrGrant)
	require.True(t, e.revoked(t, leaf))
	_, err = plane.Resume(ctx, "acme", "web")
	require.ErrorIs(t, err, serviceplane.ErrGrant, "a partly revoked service is not launched")
	flaky.fail(nil)

	svc, err := plane.Redeploy(ctx, "acme", rt.SignRelease(t, "acme", "web"))
	require.NoError(t, err)
	assert.Equal(t, serviceplane.StateRunning, svc.State)
	assert.False(t, svc.Cleanup)
	renewed := e.kept(t, "acme", "tenant/acme/services/web/tls")
	assert.NotEqual(t, leaf.SerialNumber, renewed.SerialNumber, "a new TLS leaf is issued")
	assert.False(t, e.revoked(t, renewed))
	assert.Equal(t, renewed.SerialNumber.Text(16), svc.Grants[serviceplane.GrantCertificate])
	m := serviceplanetest.Manifest("acme", "web")
	data, _, err := e.secrets.Get(tenantctx.WithTenant(ctx, "acme"), bindingPath(m))
	require.NoError(t, err, "the secrets binding is bound again")
	assert.Equal(t, SPIFFEID(trustDomain, m), string(data["spiffe_id"]))
}

// A held leaf is kept while fresh and renewed, its stored key and
// certificate replaced and the old one revoked, once due or expired.
func TestCertificate_RenewsTheLeafBeforeItExpires(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g, ok := e.grant(serviceplane.GrantCertificate).(*Certificate)
	require.True(t, ok)
	ctx := callertest.APIContext()

	first, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	issued := e.kept(t, "acme", "tenant/acme/services/web/tls")
	g.Now = func() time.Time { return issued.NotBefore.Add(time.Second) }
	again, err := g.Grant(ctx, m, first)
	require.NoError(t, err)
	assert.Equal(t, first, again, "a fresh leaf is kept")

	for _, name := range []string{"due for renewal", "expired"} {
		t.Run(name, func(t *testing.T) {
			held := e.kept(t, "acme", "tenant/acme/services/web/tls")
			prior := held.SerialNumber.Text(16)
			if name == "expired" {
				g.Now = func() time.Time { return held.NotAfter.Add(time.Hour) }
			} else {
				g.Now = func() time.Time { return held.NotAfter.Add(-held.NotAfter.Sub(held.NotBefore) / 4) }
			}
			ref, err := g.Grant(ctx, m, prior)
			require.NoError(t, err)
			assert.NotEqual(t, prior, ref, "the leaf is renewed")
			renewed := e.kept(t, "acme", "tenant/acme/services/web/tls")
			assert.Equal(t, renewed.SerialNumber.Text(16), ref)
			assert.True(t, e.revoked(t, held), "the replaced leaf is revoked")
			assert.False(t, e.revoked(t, renewed))
		})
	}
}

// revokeFailCA wraps a CA, records every certificate it signs and refuses to
// revoke the serial fail.
type revokeFailCA struct {
	CA
	fail   *big.Int
	mu     sync.Mutex
	signed []*x509.Certificate
}

func (c *revokeFailCA) SignCSR(ctx context.Context, csrPEM []byte, opts *xkmssdk.TrustedCASignOptions) (*x509.Certificate, error) {
	cert, err := c.CA.SignCSR(ctx, csrPEM, opts)
	if err == nil {
		c.mu.Lock()
		c.signed = append(c.signed, cert)
		c.mu.Unlock()
	}
	return cert, err
}

func (c *revokeFailCA) Revoke(ctx context.Context, serial *big.Int, reason int) error {
	if serial.Cmp(c.fail) == 0 {
		return errors.New("revoke refused")
	}
	return c.CA.Revoke(ctx, serial, reason)
}

// A renewal whose revoke of the prior SVID fails revokes the new SVID and
// puts the prior one back in the store.
func TestIdentity_AFailedPriorRevokeKeepsThePriorSVID(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	id := e.grant(serviceplane.GrantIdentity).(*Identity)
	ctx := callertest.APIContext()

	_, err := id.Grant(ctx, m, "")
	require.NoError(t, err)
	held := e.kept(t, "acme", "tenant/acme/services/web/svid")
	prior := SPIFFEID(trustDomain, m) + "#" + held.SerialNumber.Text(16)
	w := &revokeFailCA{CA: e.ca, fail: held.SerialNumber}
	id.CA = w
	id.Now = func() time.Time { return held.NotAfter.Add(time.Hour) }

	ref, err := id.Grant(ctx, m, prior)
	require.Error(t, err)
	assert.Empty(t, ref)
	assert.Equal(t, held.SerialNumber, e.kept(t, "acme", "tenant/acme/services/web/svid").SerialNumber, "the prior SVID stays in the store")
	require.Len(t, w.signed, 1)
	assert.True(t, e.revoked(t, w.signed[0]), "the new SVID is revoked")
	assert.False(t, e.revoked(t, held))
}

// issuerSwapCA is an IssuerCA over two real CAs, "old" and "new": it signs
// with the current one and revokes at the issuer a reference names.
type issuerSwapCA struct {
	cas     map[string]CA
	current string
	mu      sync.Mutex
	issuer  map[string]string // hex serial -> issuer
	revokes map[string]int    // issuer -> revokes
}

func (c *issuerSwapCA) SignCSR(ctx context.Context, csrPEM []byte, opts *xkmssdk.TrustedCASignOptions) (*x509.Certificate, error) {
	cert, err := c.cas[c.current].SignCSR(ctx, csrPEM, opts)
	if err == nil {
		c.mu.Lock()
		c.issuer[cert.SerialNumber.Text(16)] = c.current
		c.mu.Unlock()
	}
	return cert, err
}

func (c *issuerSwapCA) Revoke(ctx context.Context, serial *big.Int, reason int) error {
	return c.RevokeAt(ctx, c.current, serial, reason)
}

func (c *issuerSwapCA) IssuerOf(cert *x509.Certificate) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.issuer[cert.SerialNumber.Text(16)]
	if !ok {
		return "", &UnknownIssuerError{Issuer: "of " + cert.SerialNumber.Text(16)}
	}
	return id, nil
}

func (c *issuerSwapCA) RevokeAt(ctx context.Context, issuer string, serial *big.Int, reason int) error {
	ca, ok := c.cas[issuer]
	if !ok {
		return &UnknownIssuerError{Issuer: issuer}
	}
	c.mu.Lock()
	c.revokes[issuer]++
	c.mu.Unlock()
	return ca.Revoke(ctx, serial, reason)
}

// F12: a grant made with an IssuerCA records the issuer, and its revoke
// reaches that issuer after the node's CA was replaced; an issuer the CA
// does not keep is refused, never revoked at the current CA.
func TestIdentity_RevokeReachesTheIssuerAfterTheCAIsReplaced(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	id := e.grant(serviceplane.GrantIdentity).(*Identity)
	ca := &issuerSwapCA{
		cas:     map[string]CA{"old": e.ca, "new": xkmsca.New(t, "serviceplane grants new "+t.Name())},
		current: "old",
		issuer:  map[string]string{},
		revokes: map[string]int{},
	}
	id.CA = ca
	ctx := callertest.APIContext()

	ref, err := id.Grant(ctx, m, "")
	require.NoError(t, err)
	held := e.kept(t, "acme", "tenant/acme/services/web/svid")
	assert.Equal(t, SPIFFEID(trustDomain, m)+"#"+held.SerialNumber.Text(16)+"@old", ref)

	// The node's CA is replaced: the revoke still goes to the issuer.
	ca.current = "new"
	require.NoError(t, id.Revoke(ctx, m, ref))
	assert.True(t, e.revoked(t, held), "the SVID is revoked at the CA that issued it")
	assert.Equal(t, map[string]int{"old": 1}, ca.revokes)

	// An issuer the CA does not keep is refused.
	err = id.Revoke(ctx, m, SPIFFEID(trustDomain, m)+"#"+held.SerialNumber.Text(16)+"@gone")
	var unknown *UnknownIssuerError
	require.ErrorAs(t, err, &unknown)
	assert.Equal(t, "gone", unknown.Issuer)
	assert.Equal(t, map[string]int{"old": 1}, ca.revokes, "nothing is revoked at another CA")

	// A reference with an issuer is refused by a CA that keeps none.
	id.CA = e.ca
	require.ErrorAs(t, id.Revoke(ctx, m, ref), &unknown)
	// An empty issuer is a malformed reference.
	var bad *RefError
	require.ErrorAs(t, id.Revoke(ctx, m, SPIFFEID(trustDomain, m)+"#"+held.SerialNumber.Text(16)+"@"), &bad)
}

// A renewal whose revoke of the prior leaf fails revokes the new leaf and
// puts the prior one back in the store.
func TestCertificate_AFailedPriorRevokeKeepsThePriorLeaf(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantCertificate).(*Certificate)
	ctx := callertest.APIContext()

	_, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	held := e.kept(t, "acme", "tenant/acme/services/web/tls")
	prior := held.SerialNumber.Text(16)
	w := &revokeFailCA{CA: e.ca, fail: held.SerialNumber}
	g.CA = w
	g.ACME = &fakeACME{ca: w}
	g.Now = func() time.Time { return held.NotAfter.Add(time.Hour) }

	ref, err := g.Grant(ctx, m, prior)
	require.Error(t, err)
	assert.Empty(t, ref)
	assert.Equal(t, held.SerialNumber, e.kept(t, "acme", "tenant/acme/services/web/tls").SerialNumber, "the prior leaf stays in the store")
	require.Len(t, w.signed, 1)
	assert.True(t, e.revoked(t, w.signed[0]), "the new leaf is revoked")
	assert.False(t, e.revoked(t, held))
}

// goneIssuerCA answers a CA whose issuer "old" signed the first credential
// and then went away (UpdateCA plus a restart with no record of it): the
// current CA is "new" and RevokeAt("old") is refused with UnknownIssuerError.
func goneIssuerCA(t *testing.T, e *env) *issuerSwapCA {
	t.Helper()
	return &issuerSwapCA{
		cas:     map[string]CA{"old": e.ca, "new": xkmsca.New(t, "serviceplane grants new "+t.Name())},
		current: "old",
		issuer:  map[string]string{},
		revokes: map[string]int{},
	}
}

func TestIdentity_PriorRevokeAtAnUnknownIssuerLeavesItToExpire(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	id := e.grant(serviceplane.GrantIdentity).(*Identity)
	ca := goneIssuerCA(t, e)
	id.CA = ca
	ctx := callertest.APIContext()

	prior, err := id.Grant(ctx, m, "")
	require.NoError(t, err)
	held := e.kept(t, "acme", "tenant/acme/services/web/svid")
	require.True(t, strings.HasSuffix(prior, "@old"), prior)

	// The CA is replaced and the old issuer is gone from this node.
	delete(ca.cas, "old")
	ca.current = "new"
	id.Now = func() time.Time { return held.NotAfter.Add(time.Hour) }

	ref, err := id.Grant(ctx, m, prior)
	require.NoError(t, err, "a prior whose issuer is gone is left to expire")
	assert.True(t, strings.HasSuffix(ref, "@new"), ref)
	renewed := e.kept(t, "acme", "tenant/acme/services/web/svid")
	assert.NotEqual(t, held.SerialNumber, renewed.SerialNumber, "the renewed SVID stays in the store")
	assert.Equal(t, SPIFFEID(trustDomain, m)+"#"+renewed.SerialNumber.Text(16)+"@new", ref)
	assert.Empty(t, ca.revokes, "nothing is revoked, at the current CA or any other")
	assert.False(t, e.revoked(t, held))
}

func TestCertificate_PriorRevokeAtAnUnknownIssuerLeavesItToExpire(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	g := e.grant(serviceplane.GrantCertificate).(*Certificate)
	ca := goneIssuerCA(t, e)
	g.CA = ca
	g.ACME = &fakeACME{ca: ca}
	ctx := callertest.APIContext()

	prior, err := g.Grant(ctx, m, "")
	require.NoError(t, err)
	held := e.kept(t, "acme", "tenant/acme/services/web/tls")
	require.True(t, strings.HasSuffix(prior, "@old"), prior)

	delete(ca.cas, "old")
	ca.current = "new"
	g.Now = func() time.Time { return held.NotAfter.Add(time.Hour) }

	ref, err := g.Grant(ctx, m, prior)
	require.NoError(t, err, "a prior whose issuer is gone is left to expire")
	renewed := e.kept(t, "acme", "tenant/acme/services/web/tls")
	assert.NotEqual(t, held.SerialNumber, renewed.SerialNumber, "the renewed leaf stays in the store")
	assert.Equal(t, renewed.SerialNumber.Text(16)+"@new", ref)
	assert.Empty(t, ca.revokes, "nothing is revoked, at the current CA or any other")
	assert.False(t, e.revoked(t, held))
}

func TestUnknownIssuerError_MatchesErrLeftToExpire(t *testing.T) {
	err := errors.Join(errors.New("revoke"), &UnknownIssuerError{Issuer: "gone"})
	assert.ErrorIs(t, err, serviceplane.ErrLeftToExpire)
	assert.NotErrorIs(t, errors.New("other"), serviceplane.ErrLeftToExpire)
}

// A replacement registration that fails leaves the prior name registered.
func TestName_AFailedReplacementKeepsThePriorName(t *testing.T) {
	e := newEnv(t)
	flaky := &flakyRegistry{NameRegistry: e.reg}
	g := e.grant(serviceplane.GrantName).(*Name)
	g.Registry = flaky
	m := serviceplanetest.Manifest("acme", "web")
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	m.Ports = []serviceplane.Port{{Name: "https", Port: 8443, Protocol: "tcp"}}
	ref, err := g.Grant(serviceplane.WithEndpoint(ctx, "node-a.example:31001"), m, "")
	require.NoError(t, err)
	flaky.failRegister(errors.New("registry unavailable"))
	ctx = serviceplane.WithEndpoint(ctx, "node-a.example:31002")
	_, err = g.Grant(ctx, m, ref)
	require.Error(t, err)
	got, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, got, 1, "the prior registration is still in force")
	assert.Equal(t, "node-a.example:31001", got[0].Address)

	flaky.failRegister(nil)
	moved, err := g.Grant(ctx, m, ref)
	require.NoError(t, err)
	got, _, err = e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "node-a.example:31002", got[0].Address)
	require.NoError(t, g.Revoke(ctx, m, moved))
}

func (r *flakyRegistry) Deregister(ctx context.Context, leaseID int64) error {
	r.mu.Lock()
	err := r.err
	r.mu.Unlock()
	if err != nil {
		return err
	}
	return r.NameRegistry.Deregister(ctx, leaseID)
}

// TestPlane_UndeployRetriesAfterPartialCleanup checks an undeploy that
// failed part way can be retried once the outage clears.
func TestPlane_UndeployRetriesAfterPartialCleanup(t *testing.T) {
	e := newEnv(t)
	flaky := &flakyRegistry{NameRegistry: e.reg}
	e.grant(serviceplane.GrantName).(*Name).Registry = flaky
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.Plane(t)
	ctx := callertest.APIContext()
	acme := tenantctx.WithTenant(ctx, "acme")

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	svid := e.kept(t, "acme", "tenant/acme/services/web/svid")
	leaf := e.kept(t, "acme", "tenant/acme/services/web/tls")

	flaky.fail(errors.New("registry unavailable"))
	err = plane.Undeploy(ctx, "acme", "web")
	require.ErrorIs(t, err, serviceplane.ErrGrant)
	svc, err := plane.Get(ctx, "acme", "web")
	require.NoError(t, err)
	assert.Equal(t, serviceplane.StateHalted, svc.State)
	assert.Equal(t, []serviceplane.GrantKind{serviceplane.GrantName}, keys(svc.Grants),
		"a failed undeploy keeps only the grants whose revoke failed")
	assert.True(t, svc.Cleanup)

	flaky.fail(nil)
	require.NoError(t, plane.Undeploy(ctx, "acme", "web"), "the retry repeats the revocations already done")
	_, err = plane.Get(ctx, "acme", "web")
	assert.Error(t, err, "the record is gone")
	assert.True(t, e.revoked(t, svid))
	assert.True(t, e.revoked(t, leaf))
	names, _, err := e.reg.Resolve(acme, "web")
	require.NoError(t, err)
	assert.Empty(t, names)
}

var _ CA = xkmssdk.TrustedCA(nil)

func TestWithdraw_RefusesAMalformedSerial(t *testing.T) {
	e := newEnv(t)
	var bad *RefError
	assert.ErrorAs(t, withdraw(callertest.APIContext(), e.ca, e.secrets, "p", serviceplane.GrantCertificate, "zz"), &bad)
}

func TestIdentity_KeepsALoadableKeyPair(t *testing.T) {
	e := newEnv(t)
	m := serviceplanetest.Manifest("acme", "web")
	ctx := callertest.APIContext()
	for kind, path := range map[serviceplane.GrantKind]string{
		serviceplane.GrantIdentity:    "tenant/acme/services/web/svid",
		serviceplane.GrantCertificate: "tenant/acme/services/web/tls",
	} {
		t.Run(string(kind), func(t *testing.T) {
			_, err := e.grant(kind).Grant(ctx, m, "")
			require.NoError(t, err)
			data, _, err := e.secrets.Get(tenantctx.WithTenant(ctx, "acme"), path)
			require.NoError(t, err)
			pair, err := tls.X509KeyPair(data["data"], data["data"])
			require.NoError(t, err, "the kept bundle loads as a key pair")
			require.NotEmpty(t, pair.Certificate)
			leaf, err := x509.ParseCertificate(pair.Certificate[0])
			require.NoError(t, err)
			assert.Equal(t, e.kept(t, "acme", path).SerialNumber, leaf.SerialNumber)
		})
	}
}

// onceRoles fails the next role assignment once, then binds as the wrapped
// binder does.
func TestPlane_RenewCredentialsBeforeExpiryAndDeliverThem(t *testing.T) {
	e := newEnv(t)
	id, ok := e.grant(serviceplane.GrantIdentity).(*Identity)
	require.True(t, ok)
	leaf, ok := e.grant(serviceplane.GrantCertificate).(*Certificate)
	require.True(t, ok)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.Plane(t)
	ctx := callertest.APIContext()

	_, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web"))
	require.NoError(t, err)
	before, err := plane.Get(ctx, "acme", "web")
	require.NoError(t, err)
	held := e.kept(t, "acme", "tenant/acme/services/web/svid")

	// Nothing is due: the tick renews nothing and delivers nothing.
	renewed, err := plane.RenewNames(ctx)
	require.NoError(t, err)
	assert.Empty(t, renewed)
	assert.Empty(t, rt.Launcher.Refreshed())

	// Three quarters of the way to expiry the SVID and the leaf are due.
	tlsLeaf, err := storedCert(tenantCtx(ctx, &before.Manifest), e.secrets, tlsPath(&before.Manifest))
	require.NoError(t, err)
	id.Now = func() time.Time { return held.NotAfter.Add(-held.NotAfter.Sub(held.NotBefore) / 4) }
	leaf.Now = func() time.Time { return tlsLeaf.NotAfter.Add(-tlsLeaf.NotAfter.Sub(tlsLeaf.NotBefore) / 4) }
	renewed, err = plane.RenewNames(ctx)
	require.NoError(t, err)
	require.Len(t, renewed, 1)

	after, err := plane.Get(ctx, "acme", "web")
	require.NoError(t, err)
	kept := e.kept(t, "acme", "tenant/acme/services/web/svid")
	require.NotEqual(t, held.SerialNumber, kept.SerialNumber, "the SVID is renewed")
	assert.True(t, e.revoked(t, held), "the prior SVID is revoked")
	assert.Equal(t, after.Grants[serviceplane.GrantIdentity], renewed[0].Grants[serviceplane.GrantIdentity])
	assert.NotEqual(t, before.Grants[serviceplane.GrantIdentity], after.Grants[serviceplane.GrantIdentity])
	assert.NotEqual(t, before.Grants[serviceplane.GrantCertificate], after.Grants[serviceplane.GrantCertificate], "the TLS leaf is renewed")
	bound := e.roles.svids["acme|"+SPIFFEID(trustDomain, &after.Manifest)]
	require.NotNil(t, bound)
	assert.Equal(t, kept.SerialNumber, bound.SerialNumber, "the role's certificate binding follows the renewed SVID")
	assert.Equal(t, []string{"acme/web"}, rt.Launcher.Refreshed(), "the running instance gets the renewed credentials")
}

type onceRoles struct {
	RoleBinder
	mu  sync.Mutex
	err error
}

func (r *onceRoles) failNext(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

func (r *onceRoles) AssignRole(ctx context.Context, tenant, principal, role string, svid *x509.Certificate) error {
	r.mu.Lock()
	err := r.err
	r.err = nil
	r.mu.Unlock()
	if err != nil {
		return err
	}
	return r.RoleBinder.AssignRole(ctx, tenant, principal, role, svid)
}

func TestPlane_ARolledBackRenewalRebindsTheRole(t *testing.T) {
	e := newEnv(t)
	flaky := &onceRoles{RoleBinder: e.roles}
	e.grant(serviceplane.GrantRBAC).(*RBAC).Roles = flaky
	id, ok := e.grant(serviceplane.GrantIdentity).(*Identity)
	require.True(t, ok)
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = e.grants
	plane := rt.RollingPlane(t)
	ctx := callertest.APIContext()
	sign := func(m *serviceplane.Manifest) *serviceplane.SignedManifest {
		sm, err := serviceplane.Sign(m, serviceplanetest.KeyID, rt.Key)
		require.NoError(t, err)
		return sm
	}

	m := serviceplanetest.Manifest("acme", "web")
	m.Ports = []serviceplane.Port{{Name: "https", Port: 8443, Protocol: "tcp"}}
	_, err := plane.Deploy(ctx, "acme", sign(m))
	require.NoError(t, err)
	held := e.kept(t, "acme", "tenant/acme/services/web/svid")

	// The next grant renews the SVID; the role assignment after it then
	// fails once, so the redeploy rolls back.
	id.Now = func() time.Time { return held.NotAfter.Add(-held.NotAfter.Sub(held.NotBefore) / 4) }
	flaky.failNext(errors.New("role store unavailable"))
	moved := serviceplanetest.Manifest("acme", "web")
	moved.Ports = []serviceplane.Port{{Name: "https", Port: 9443, Protocol: "tcp"}}
	_, err = plane.Redeploy(ctx, "acme", rt.ReleaseOf(t, moved))
	require.Error(t, err)

	renewed := e.kept(t, "acme", "tenant/acme/services/web/svid")
	require.NotEqual(t, held.SerialNumber, renewed.SerialNumber, "the renewed SVID is kept")
	assert.True(t, e.revoked(t, held), "the prior SVID is revoked")
	bound := e.roles.svids["acme|"+SPIFFEID(trustDomain, m)]
	require.NotNil(t, bound)
	assert.Equal(t, renewed.SerialNumber, bound.SerialNumber, "the role is bound to the kept SVID")
	svc, err := plane.Get(ctx, "acme", "web")
	require.NoError(t, err)
	assert.Equal(t, SPIFFEID(trustDomain, m)+"#"+renewed.SerialNumber.Text(16), svc.Grants[serviceplane.GrantIdentity])
}
