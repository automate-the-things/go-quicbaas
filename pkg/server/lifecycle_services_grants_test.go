package server

import (
	"context"
	"crypto/x509"
	"errors"
	"math/big"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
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
	got, err := srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{Grants: supplied}, nil)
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
	_, err := srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "certificate authority")
}

func TestServicePlaneGrants_NoSecretsIsNotReady(t *testing.T) {
	srv := grantsTestServer(t)
	srv.xkmsCA = xkmsca.New(t, "service plane grants "+t.Name())
	_, err := srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "secrets manager")
}

func TestServicePlaneGrants_NoIdentityStoreIsNotReady(t *testing.T) {
	srv := grantsTestServer(t)
	srv.xkmsCA = xkmsca.New(t, "service plane grants "+t.Name())
	srv.secretsManager = &secrets.Manager{}

	_, err := srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "IAM identity store")

	srv.iamComponents = &iamComponents{}
	_, err = srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, nil)
	requireGrantsNotReady(t, err, "IAM identity store")
}

func TestServicePlaneGrants_IAMNotAttachedIsNotReady(t *testing.T) {
	srv := grantsTestServer(t)
	srv.iamReady.Store(false)
	srv.xkmsCA = xkmsca.New(t, "service plane grants "+t.Name())
	srv.secretsManager = &secrets.Manager{}
	_, err := srv.servicePlaneGrants(context.Background(), service.ServicePlaneRuntime{}, nil)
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
	ctx := context.Background()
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
	if _, err := ca.SignCSR(context.Background(), nil, nil); !errors.Is(err, errServiceGrantNoCA) {
		t.Fatalf("SignCSR with no CA: err = %v, want errServiceGrantNoCA", err)
	}
	if err := ca.Revoke(context.Background(), big.NewInt(1), 0); !errors.Is(err, errServiceGrantNoCA) {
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
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend()})
	if err != nil {
		t.Fatalf("secrets.NewManager: %v", err)
	}
	id := &grants.Identity{CA: srv.serviceGrantsCA(), Secrets: mgr, TrustDomain: "example.org"}
	m := serviceplanetest.Manifest("acme", "web")
	ctx := context.Background()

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
