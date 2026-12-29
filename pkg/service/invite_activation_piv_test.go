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

package service_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/iamtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// pivActivationTenant and pivActivationUserID name the pending user the PIV
// activation tests redeem an invite for.
const (
	pivActivationTenant        = "t1"
	pivActivationUserID uint64 = 120284949164068864
)

// pivActivationSource is an InviteActivationSource with a real PIV activator
// over an invite store that, like qrdb's, no longer resolves a spent invite.
type pivActivationSource struct {
	invites   iam.InviteStore
	identity  *iam.IdentityStore
	activator *iam.PIVActivator
}

func (s *pivActivationSource) GetInviteStore(context.Context) (iam.InviteStore, error) {
	return s.invites, nil
}

func (s *pivActivationSource) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return s.identity, nil
}

func (s *pivActivationSource) GetWebAuthnManager(context.Context) (service.WebAuthnManager, error) {
	return nil, nil
}

func (s *pivActivationSource) GetPIVActivator(context.Context) (*iam.PIVActivator, error) {
	return s.activator, nil
}

func (s *pivActivationSource) GetAuditLogger(context.Context) (iam.AuditLogger, error) {
	return nil, nil
}

// newPIVActivationFixture seeds a pending user with a live invite, and returns
// the activation service, the invite token and a client certificate that
// chains to the activator's trusted root.
func newPIVActivationFixture(t *testing.T) (svc service.InviteActivationService, token string, certPEM []byte) {
	t.Helper()
	ctx := context.Background()

	users := iam.NewMemoryStorage()
	if err := users.CreateUser(ctx, &iam.User{
		ID:        pivActivationUserID,
		TenantID:  pivActivationTenant,
		Email:     "piv@example.com",
		Lifecycle: iam.LifecyclePending,
		Created:   time.Now(),
		Updated:   time.Now(),
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	invites := iamtest.NewMemoryInviteStore()
	token, _, err := invites.Create(ctx, pivActivationTenant, pivActivationUserID, time.Hour)
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}

	loginFactors, err := iam.NewCertLoginFactorEnroller(testutil.NewMemoryUserAuthFactors())
	if err != nil {
		t.Fatalf("NewCertLoginFactorEnroller: %v", err)
	}
	claims, err := iamtest.NewMemoryActivationClaims()
	if err != nil {
		t.Fatalf("NewMemoryActivationClaims: %v", err)
	}
	roots, certPEM := newPIVActivationChain(t)
	activator, err := iam.NewPIVActivator(iam.PIVActivatorDependencies{
		Roots:            roots,
		UserStorage:      users,
		InviteStore:      invites,
		LoginFactors:     loginFactors,
		ActivationClaims: claims,
	})
	if err != nil {
		t.Fatalf("NewPIVActivator: %v", err)
	}

	identity := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: users, RoleStorage: users})
	source := &pivActivationSource{invites: invites, identity: identity, activator: activator}
	return service.NewInviteActivationService(source), token, certPEM
}

// newPIVActivationChain returns a root pool and a ClientAuth leaf certificate
// (PEM) the root signed.
func newPIVActivationChain(t *testing.T) (*x509.CertPool, []byte) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "PIV Activation Test Root"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "PIV Activation Test Client"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}

	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
}

// TestInviteActivationServicePIVReportsActivatedUser is the regression for a
// PIV activation that answered with no user ID: the service read the ID back
// from the invite after the activation had consumed it, and a consumed invite
// no longer resolves, so every successful activation reported user 0. The ID
// must be the invited user's.
func TestInviteActivationServicePIVReportsActivatedUser(t *testing.T) {
	ctx := context.Background()
	svc, token, certPEM := newPIVActivationFixture(t)

	activation, err := svc.ActivatePIV(ctx, pivActivationTenant, token, certPEM)
	if err != nil {
		t.Fatalf("ActivatePIV: %v", err)
	}
	if activation.UserID != pivActivationUserID {
		t.Errorf("UserID = %d, want the invited user %d", activation.UserID, pivActivationUserID)
	}

	// The invite is spent: the same token cannot activate again.
	if _, err := svc.ActivatePIV(ctx, pivActivationTenant, token, certPEM); !iam.IsInviteUnusable(err) {
		t.Errorf("second ActivatePIV: err = %v, want an unusable invite", err)
	}
}
