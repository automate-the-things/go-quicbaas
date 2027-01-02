package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/grants"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// grantsTestServer is a bare server with the trust domain set and every
// node dependency the grants need left nil.
func grantsTestServer(t *testing.T) *Server {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.IAM.SPIFFETrustDomain = "svc.example.test"
	srv := &Server{logger: log, config: cfg}
	srv.iamReady.Store(true)
	return srv
}

// requireGrantsNotReady asserts err is the typed not-ready error naming
// missing.
func requireGrantsNotReady(t *testing.T, err error, missing string) {
	t.Helper()
	if !errors.Is(err, errServicePlaneGrants) {
		t.Fatalf("err = %v, want errServicePlaneGrants", err)
	}
	var notReady *ServicePlaneGrantsError
	if !errors.As(err, &notReady) {
		t.Fatalf("err = %T, want *ServicePlaneGrantsError", err)
	}
	if notReady.Missing != missing {
		t.Fatalf("Missing = %q, want %q", notReady.Missing, missing)
	}
}

func TestServicePlaneGrants_AppSuppliedGrantsAreKept(t *testing.T) {
	srv := grantsTestServer(t)
	supplied := serviceplanetest.Grants()
	got, err := srv.servicePlaneGrants(servicesAPICtx(), service.ServicePlaneRuntime{Grants: supplied}, nil)
	if err != nil {
		t.Fatalf("servicePlaneGrants: %v", err)
	}
	if len(got) != len(supplied) {
		t.Fatalf("got %d grants, want %d", len(got), len(supplied))
	}
	for i := range supplied {
		if got[i] != supplied[i] {
			t.Fatalf("grant %d = %v, want the supplied %v", i, got[i], supplied[i])
		}
	}
}

func TestServicePlaneGrants_NoCAIsNotReady(t *testing.T) {
	srv := grantsTestServer(t)
	_, err := srv.servicePlaneGrants(servicesAPICtx(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "certificate authority")
}

func TestServicePlaneGrants_NoSecretsIsNotReady(t *testing.T) {
	srv := grantsTestServer(t)
	srv.xkmsCA = xkmsca.New(t, "service plane grants "+t.Name())
	_, err := srv.servicePlaneGrants(servicesAPICtx(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "secrets manager")
}

func TestServicePlaneGrants_NoIdentityStoreIsNotReady(t *testing.T) {
	srv := grantsTestServer(t)
	srv.xkmsCA = xkmsca.New(t, "service plane grants "+t.Name())
	srv.secretsManager = &secrets.Manager{}

	_, err := srv.servicePlaneGrants(servicesAPICtx(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "IAM identity store")

	srv.iamComponents = &iamComponents{}
	_, err = srv.servicePlaneGrants(servicesAPICtx(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "IAM identity store")
}

func TestServicePlaneGrants_IAMNotAttachedIsNotReady(t *testing.T) {
	srv := grantsTestServer(t)
	srv.iamReady.Store(false)
	srv.xkmsCA = xkmsca.New(t, "service plane grants "+t.Name())
	srv.secretsManager = &secrets.Manager{}
	_, err := srv.servicePlaneGrants(servicesAPICtx(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "IAM identity store")
}

func TestServicePlaneGrantsError_Message(t *testing.T) {
	err := &ServicePlaneGrantsError{Missing: "secrets manager"}
	want := "service plane: the node cannot build the deploy grants: no secrets manager"
	if err.Error() != want {
		t.Fatalf("Error() = %q, want %q", err.Error(), want)
	}
}

// countingGrantCA is a real test CA that counts the SignCSR and Revoke calls
// the service grants send it.
type countingGrantCA struct {
	xkmssdk.TrustedCA
	signs, revokes int
}

func (c *countingGrantCA) SignCSR(context.Context, []byte, *xkmssdk.TrustedCASignOptions) (*x509.Certificate, error) {
	c.signs++
	return &x509.Certificate{}, nil
}

func (c *countingGrantCA) Revoke(context.Context, *big.Int, int) error {
	c.revokes++
	return nil
}

func TestServiceGrantCA_FollowsTheCAUpdateCASwapsIn(t *testing.T) {
	srv := grantsTestServer(t)
	oldCA := &countingGrantCA{TrustedCA: xkmsca.New(t, "service grants old "+t.Name())}
	newCA := &countingGrantCA{TrustedCA: xkmsca.New(t, "service grants new "+t.Name())}
	srv.xkmsCA = oldCA
	adapter, err := newCAServiceAdapter(oldCA)
	if err != nil {
		t.Fatalf("newCAServiceAdapter: %v", err)
	}
	srv.caAdapter = adapter
	srv.caWired.Store(true)

	// The plane holds this CA from build time on, as grants.Config.CA.
	ca := srv.serviceGrantsCA()
	ctx := servicesAPICtx()
	if _, err := ca.SignCSR(ctx, nil, nil); err != nil {
		t.Fatalf("SignCSR before the swap: %v", err)
	}
	if err := srv.UpdateCA(newCA); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	if _, err := ca.SignCSR(ctx, nil, nil); err != nil {
		t.Fatalf("SignCSR after the swap: %v", err)
	}
	if err := ca.Revoke(ctx, big.NewInt(7), 0); err != nil {
		t.Fatalf("Revoke after the swap: %v", err)
	}
	if oldCA.signs != 1 || oldCA.revokes != 0 {
		t.Fatalf("old CA got %d signs, %d revokes; want 1, 0", oldCA.signs, oldCA.revokes)
	}
	if newCA.signs != 1 || newCA.revokes != 1 {
		t.Fatalf("new CA got %d signs, %d revokes; want 1, 1", newCA.signs, newCA.revokes)
	}
}

func TestServiceGrantCA_NoCAFailsWithoutPanic(t *testing.T) {
	srv := grantsTestServer(t)
	ca := srv.serviceGrantsCA()
	if _, err := ca.SignCSR(servicesAPICtx(), nil, nil); !errors.Is(err, errServiceGrantNoCA) {
		t.Fatalf("SignCSR with no CA: err = %v, want errServiceGrantNoCA", err)
	}
	if err := ca.Revoke(servicesAPICtx(), big.NewInt(1), 0); !errors.Is(err, errServiceGrantNoCA) {
		t.Fatalf("Revoke with no CA: err = %v, want errServiceGrantNoCA", err)
	}
}

// revokeCountingCA is a real test CA that counts the revokes it receives.
type revokeCountingCA struct {
	xkmssdk.TrustedCA
	revokes int
}

func (c *revokeCountingCA) Revoke(ctx context.Context, serial *big.Int, reason int) error {
	c.revokes++
	return c.TrustedCA.Revoke(ctx, serial, reason)
}

// F12: an SVID issued before UpdateCA is revoked at the CA that issued it,
// not at the CA UpdateCA swapped in; an issuer the node does not keep is
// refused.
func TestServiceGrantCA_RevokeReachesTheIssuerAfterUpdateCA(t *testing.T) {
	srv := grantsTestServer(t)
	oldCA := &revokeCountingCA{TrustedCA: xkmsca.New(t, "service grants old "+t.Name())}
	newCA := &revokeCountingCA{TrustedCA: xkmsca.New(t, "service grants new "+t.Name())}
	srv.xkmsCA = oldCA
	adapter, err := newCAServiceAdapter(oldCA)
	if err != nil {
		t.Fatalf("newCAServiceAdapter: %v", err)
	}
	srv.caAdapter = adapter
	srv.caWired.Store(true)
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	if err != nil {
		t.Fatalf("secrets.NewManager: %v", err)
	}
	id := &grants.Identity{CA: srv.serviceGrantsCA(), Secrets: mgr, TrustDomain: "example.org"}
	m := serviceplanetest.Manifest("acme", "web")
	ctx := servicesAPICtx()

	ref, err := id.Grant(ctx, m, "")
	if err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if err := srv.UpdateCA(newCA); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	// The plane is built again after the swap: it shares the issuer record.
	id.CA = srv.serviceGrantsCA()
	if err := id.Revoke(ctx, m, ref); err != nil {
		t.Fatalf("Revoke after UpdateCA: %v", err)
	}
	if oldCA.revokes != 1 || newCA.revokes != 0 {
		t.Fatalf("old CA got %d revokes, new CA %d; want 1, 0", oldCA.revokes, newCA.revokes)
	}

	err = srv.serviceGrantsCA().RevokeAt(ctx, "00ff", big.NewInt(7), 0)
	var unknown *grants.UnknownIssuerError
	if !errors.As(err, &unknown) || unknown.Issuer != "00ff" {
		t.Fatalf("RevokeAt an unknown issuer: err = %v, want UnknownIssuerError for 00ff", err)
	}
	if oldCA.revokes != 1 || newCA.revokes != 0 {
		t.Fatalf("an unknown issuer reached a CA: old %d, new %d revokes", oldCA.revokes, newCA.revokes)
	}
}

// grantsRestartServer is a node holding ca as its current CA, its issuer
// record attached to guard and kv: a node started over that store.
func grantsRestartServer(t *testing.T, ca xkmssdk.TrustedCA, guard serviceplane.Guard, kv serviceplane.Reader) *Server {
	t.Helper()
	srv := grantsTestServer(t)
	srv.xkmsCA = ca
	adapter, err := newCAServiceAdapter(ca)
	if err != nil {
		t.Fatalf("newCAServiceAdapter: %v", err)
	}
	srv.caAdapter = adapter
	srv.caWired.Store(true)
	if err := srv.attachServiceGrantIssuerStore(servicesAPICtx(), guard, kv); err != nil {
		t.Fatalf("attachServiceGrantIssuerStore: %v", err)
	}
	return srv
}

// A credential signed by a CA that UpdateCA replaced still names its issuer
// after a restart (the issuer record is in the store), and once the replaced
// CA is handed back its revoke reaches that CA, never the current one.
func TestServiceGrantCA_IssuerRecordSurvivesARestart(t *testing.T) {
	kv := kvstore.NewMemory()
	guard := &rolloutGuard{kv: kv}
	oldCA := &revokeCountingCA{TrustedCA: xkmsca.New(t, "service grants old "+t.Name())}
	newCA := &revokeCountingCA{TrustedCA: xkmsca.New(t, "service grants new "+t.Name())}
	srv := grantsRestartServer(t, oldCA, guard, kv)
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	if err != nil {
		t.Fatalf("secrets.NewManager: %v", err)
	}
	id := &grants.Identity{CA: srv.serviceGrantsCA(), Secrets: mgr, TrustDomain: "example.org"}
	m := serviceplanetest.Manifest("acme", "web")
	ctx := servicesAPICtx()
	ref, err := id.Grant(ctx, m, "")
	if err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if err := srv.UpdateCA(newCA); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	oldID, err := serviceGrantIssuerID(oldCA)
	if err != nil {
		t.Fatalf("serviceGrantIssuerID: %v", err)
	}
	// A credential the old CA signed before it was replaced.
	signed := grantsTestCert(t, oldCA)

	// Restart: a new node over the same store holds only the new CA.
	restarted := grantsRestartServer(t, newCA, guard, kv)
	live := restarted.serviceGrantsCA()
	got, err := live.IssuerOf(signed)
	if err != nil || got != oldID {
		t.Fatalf("IssuerOf after restart = %q, %v; want %q", got, err, oldID)
	}
	err = live.RevokeAt(ctx, oldID, signed.SerialNumber, 0)
	var offline *ServiceGrantIssuerOfflineError
	if !errors.As(err, &offline) || offline.Issuer != oldID {
		t.Fatalf("RevokeAt before the old CA is handed back: err = %v, want ServiceGrantIssuerOfflineError", err)
	}
	if newCA.revokes != 0 {
		t.Fatalf("a revoke of the old issuer reached the current CA")
	}

	if err := restarted.RetainServiceGrantCA(ctx, oldCA); err != nil {
		t.Fatalf("RetainServiceGrantCA: %v", err)
	}
	if err := restarted.serviceGrantsCA().RevokeAt(ctx, oldID, signed.SerialNumber, 0); err != nil {
		t.Fatalf("RevokeAt after the old CA is handed back: %v", err)
	}
	// Undeploy of the grant made before the restart completes at the old CA.
	id.CA = restarted.serviceGrantsCA()
	if err := id.Revoke(ctx, m, ref); err != nil {
		t.Fatalf("Revoke after restart: %v", err)
	}
	if oldCA.revokes != 2 || newCA.revokes != 0 {
		t.Fatalf("old CA got %d revokes, new CA %d; want 2, 0", oldCA.revokes, newCA.revokes)
	}
}

// After UpdateCA and a restart over the same store, with the replaced CA
// never handed back, the identity still renews and the undeploy revoke of
// the old SVID settles to expiry; nothing is revoked at the new CA.
func TestServiceGrantCA_RestartAfterUpdateCALeavesTheOldCredentialToExpire(t *testing.T) {
	kv := kvstore.NewMemory()
	guard := &rolloutGuard{kv: kv}
	oldCA := &revokeCountingCA{TrustedCA: xkmsca.New(t, "service grants old "+t.Name())}
	newCA := &revokeCountingCA{TrustedCA: xkmsca.New(t, "service grants new "+t.Name())}
	srv := grantsRestartServer(t, oldCA, guard, kv)
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	if err != nil {
		t.Fatalf("secrets.NewManager: %v", err)
	}
	id := &grants.Identity{CA: srv.serviceGrantsCA(), Secrets: mgr, TrustDomain: "example.org"}
	m := serviceplanetest.Manifest("acme", "web")
	ctx := servicesAPICtx()
	prior, err := id.Grant(ctx, m, "")
	if err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if err := srv.UpdateCA(newCA); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}

	// Restart without RetainServiceGrantCA: the node holds only the new CA.
	restarted := grantsRestartServer(t, newCA, guard, kv)
	id.CA = restarted.serviceGrantsCA()
	id.Now = func() time.Time { return time.Now().Add(100 * 365 * 24 * time.Hour) }

	// Renewal: the successor is issued by the new CA, the prior left to expire.
	renewed, err := id.Grant(ctx, m, prior)
	if err != nil {
		t.Fatalf("renewal after restart: %v", err)
	}
	if renewed == prior || renewed == "" {
		t.Fatalf("renewal after restart = %q; want a successor of %q", renewed, prior)
	}
	// Undeploy of the grant made before the restart: its revoke is settled
	// to expiry, which the plane drops from the record like a revoke.
	err = id.Revoke(ctx, m, prior)
	if !errors.Is(err, serviceplane.ErrLeftToExpire) {
		t.Fatalf("revoke of the old SVID after restart = %v; want ErrLeftToExpire", err)
	}
	var offline *ServiceGrantIssuerOfflineError
	if !errors.As(err, &offline) {
		t.Fatalf("revoke of the old SVID after restart = %v; want ServiceGrantIssuerOfflineError", err)
	}
	if oldCA.revokes != 0 || newCA.revokes != 0 {
		t.Fatalf("old CA got %d revokes, new CA %d; want 0, 0", oldCA.revokes, newCA.revokes)
	}
}

func TestServiceGrantCA_UndeployAfterUpdateCAAndRestartFreesTheName(t *testing.T) {
	kv := kvstore.NewMemory()
	guard := &rolloutGuard{kv: kv}
	oldCA := &revokeCountingCA{TrustedCA: xkmsca.New(t, "service grants old "+t.Name())}
	newCA := &revokeCountingCA{TrustedCA: xkmsca.New(t, "service grants new "+t.Name())}
	srv := grantsRestartServer(t, oldCA, guard, kv)
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	if err != nil {
		t.Fatalf("secrets.NewManager: %v", err)
	}
	// The identity grant is real, over the node's grants CA; the other
	// kinds stay stubs.
	id := &grants.Identity{CA: srv.serviceGrantsCA(), Secrets: mgr, TrustDomain: "example.org"}
	rt := serviceplanetest.NewRuntime(t)
	replaced := false
	for i, g := range rt.Grants {
		if g.Kind() == serviceplane.GrantIdentity {
			rt.Grants[i] = id
			replaced = true
		}
	}
	if !replaced {
		t.Fatal("the runtime has no identity grant to replace")
	}
	plane := rt.Plane(t)
	ctx := servicesAPICtx()
	if _, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web")); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if err := srv.UpdateCA(newCA); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}

	// Restart without RetainServiceGrantCA: the node holds only the new CA.
	restarted := grantsRestartServer(t, newCA, guard, kv)
	id.CA = restarted.serviceGrantsCA()

	if err := plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("Undeploy after UpdateCA and a restart: %v", err)
	}
	if _, err := plane.Get(ctx, "acme", "web"); !errors.Is(err, serviceplane.ErrNotFound) {
		t.Fatalf("after Undeploy Get = %v; want ErrNotFound", err)
	}
	if _, err := plane.Deploy(ctx, "acme", rt.Sign(t, "acme", "web")); err != nil {
		t.Fatalf("Deploy of the freed name: %v", err)
	}
	if oldCA.revokes != 0 || newCA.revokes != 0 {
		t.Fatalf("old CA got %d revokes, new CA %d; want 0, 0", oldCA.revokes, newCA.revokes)
	}
}

// grantsTestCert is a leaf certificate ca signed.
func grantsTestCert(t *testing.T, ca xkmssdk.TrustedCA) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "leaf.example.org"}, DNSNames: []string{"leaf.example.org"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	// The pinned CA signs no request that names no tenant; the grant's own
	// issuance names the manifest's tenant the same way.
	cert, err := ca.SignCSR(servicesAPICtx(), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), &xkmssdk.TrustedCASignOptions{TenantID: "acme"})
	if err != nil {
		t.Fatalf("SignCSR: %v", err)
	}
	return cert
}

// A record whose key does not name its public key is refused at load.
func TestServiceGrantCA_TamperedIssuerRecordIsRefused(t *testing.T) {
	kv := kvstore.NewMemory()
	guard := &rolloutGuard{kv: kv}
	if _, err := guard.Create(servicesAPICtx(), serviceGrantIssuerPrefix+"00ff", []byte("not a key")); err != nil {
		t.Fatal(err)
	}
	err := grantsTestServer(t).attachServiceGrantIssuerStore(servicesAPICtx(), guard, kv)
	var rec *ServiceGrantIssuerRecordError
	if !errors.As(err, &rec) || rec.Issuer != "00ff" {
		t.Fatalf("err = %v, want ServiceGrantIssuerRecordError for 00ff", err)
	}
}

// unsupportedKeyCA is a CA whose public key the grants cannot verify
// against, as an ML-DSA CA's is.
type unsupportedKeyCA struct {
	xkmssdk.TrustedCA
	signs int
}

type unsupportedPublicKey struct{}

func (c *unsupportedKeyCA) Public() crypto.PublicKey { return unsupportedPublicKey{} }

func (c *unsupportedKeyCA) SignCSR(ctx context.Context, csrPEM []byte, opts *xkmssdk.TrustedCASignOptions) (*x509.Certificate, error) {
	c.signs++
	return c.TrustedCA.SignCSR(ctx, csrPEM, opts)
}

// A CA key the grants cannot verify is refused when the grants are built
// and before any grant signs, with ServiceGrantCAKeyError.
func TestServiceGrantCA_UnsupportedCAKeyIsRefusedAtConfiguration(t *testing.T) {
	srv := grantsTestServer(t)
	ca := &unsupportedKeyCA{TrustedCA: xkmsca.New(t, "service grants mldsa "+t.Name())}
	srv.xkmsCA = ca
	_, err := srv.servicePlaneGrants(servicesAPICtx(), service.ServicePlaneRuntime{}, nil)
	var keyErr *ServiceGrantCAKeyError
	if !errors.As(err, &keyErr) {
		t.Fatalf("servicePlaneGrants: err = %v, want ServiceGrantCAKeyError", err)
	}
	_, err = srv.serviceGrantsCA().SignCSR(servicesAPICtx(), []byte("csr"), nil)
	if !errors.As(err, &keyErr) {
		t.Fatalf("SignCSR: err = %v, want ServiceGrantCAKeyError", err)
	}
	if ca.signs != 0 {
		t.Fatalf("the unsupported CA signed %d CSRs", ca.signs)
	}
	if err := srv.RetainServiceGrantCA(servicesAPICtx(), ca); !errors.As(err, &keyErr) {
		t.Fatalf("RetainServiceGrantCA: err = %v, want ServiceGrantCAKeyError", err)
	}
}

func TestServiceGrantCA_UpdateCARefusesAnUnsupportedKey(t *testing.T) {
	kv := kvstore.NewMemory()
	guard := &rolloutGuard{kv: kv}
	prior := xkmsca.New(t, "service grants prior "+t.Name())
	srv := grantsRestartServer(t, prior, guard, kv)
	mldsa := &unsupportedKeyCA{TrustedCA: xkmsca.New(t, "service grants mldsa "+t.Name())}
	var keyErr *ServiceGrantCAKeyError
	if err := srv.UpdateCA(mldsa); !errors.As(err, &keyErr) {
		t.Fatalf("UpdateCA: err = %v, want ServiceGrantCAKeyError", err)
	}
	if got := srv.serviceGrantCA(); got != prior {
		t.Fatalf("serviceGrantCA after a refused UpdateCA = %T; want the prior CA", got)
	}
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{AtRestEncrypted: true, Backend: secrets.NewMemoryBackend()})
	if err != nil {
		t.Fatalf("secrets.NewManager: %v", err)
	}
	id := &grants.Identity{CA: srv.serviceGrantsCA(), Secrets: mgr, TrustDomain: "example.org"}
	if _, err := id.Grant(servicesAPICtx(), serviceplanetest.Manifest("acme", "web"), ""); err != nil {
		t.Fatalf("Grant after a refused UpdateCA: %v", err)
	}
	if mldsa.signs != 0 {
		t.Fatalf("the refused CA signed %d CSRs", mldsa.signs)
	}

	// A node whose service grants were never built adopts any CA.
	plain := grantsTestServer(t)
	plain.xkmsCA = prior
	adapter, err := newCAServiceAdapter(prior)
	if err != nil {
		t.Fatalf("newCAServiceAdapter: %v", err)
	}
	plain.caAdapter = adapter
	plain.caWired.Store(true)
	if err := plain.UpdateCA(mldsa); err != nil {
		t.Fatalf("UpdateCA on a node without service grants: %v", err)
	}
	if got := plain.serviceGrantCA(); got != mldsa {
		t.Fatalf("serviceGrantCA = %T; want the adopted CA", got)
	}
}
