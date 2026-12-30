// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package xkmsca

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	stderrors "errors"
	"sync"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

func issueWithProfile(t *testing.T, s Servicer, profile string) error {
	t.Helper()
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	_, err := s.IssueCertificate(ctx, &xkmstransport.IssueCertificateRequest{
		CommonName:   "leaf.example.test",
		Profile:      profile,
		ValidityDays: 1,
	})
	return err
}

func TestXKMSCAServicer_RefuseServiceKind(t *testing.T) {
	ca := &countingCA{TrustedCA: testca.New(t, "xkmsca-refuse-svc")}
	s := New(ca, testTrustDomain, RefuseServiceKind())

	err := issueWithProfile(t, s, "server")
	var refused *XKMSCAServiceKindRefusedError
	if !stderrors.As(err, &refused) {
		t.Fatalf("expected *XKMSCAServiceKindRefusedError for a server profile, got %T: %v", err, err)
	}
	if refused.ErrorCode() != qberrors.ErrForbidden {
		t.Fatalf("refusal code = %v, want ErrForbidden", refused.ErrorCode())
	}
	if got := ca.calls.Load(); got != 0 {
		t.Fatalf("CA called %d times for a refused issuance", got)
	}

	if err := issueWithProfile(t, s, "client"); err != nil {
		t.Fatalf("client profile with RefuseServiceKind: %v", err)
	}
}

// TestServiceKindRefusal pins the shared predicate the REST pre-check uses:
// a service-kind profile under a trust domain is refused as forbidden, a
// user-kind profile is not, and no trust domain stamps nothing to refuse.
func TestServiceKindRefusal(t *testing.T) {
	err := ServiceKindRefusal("issue certificate", testTrustDomain, "server")
	var refused *XKMSCAServiceKindRefusedError
	if !stderrors.As(err, &refused) {
		t.Fatalf("server profile: expected *XKMSCAServiceKindRefusedError, got %T: %v", err, err)
	}
	if refused.Op != "issue certificate" || refused.Profile != "server" {
		t.Fatalf("refusal = %+v, want op %q profile %q", refused, "issue certificate", "server")
	}
	if refused.ErrorCode() != qberrors.ErrForbidden {
		t.Fatalf("refusal code = %v, want ErrForbidden", refused.ErrorCode())
	}
	if err := ServiceKindRefusal("issue certificate", testTrustDomain, "client"); err != nil {
		t.Fatalf("client profile refused: %v", err)
	}
	if err := ServiceKindRefusal("issue certificate", "", "server"); err != nil {
		t.Fatalf("no trust domain refused: %v", err)
	}
}

func TestXKMSCAServicer_CAResolverFollowsRotation(t *testing.T) {
	caA := testca.New(t, "xkmsca-rotate-a")
	caB := testca.New(t, "xkmsca-rotate-b")
	var mu sync.Mutex
	current := caA
	s := New(caA, "", WithCAResolver(func() xkmssdk.TrustedCA {
		mu.Lock()
		defer mu.Unlock()
		return current
	}))

	certOf := func(ca xkmssdk.TrustedCA) []byte {
		c, err := ca.CACertificate()
		if err != nil {
			t.Fatalf("CACertificate: %v", err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	get := func() []byte {
		resp, err := s.GetCACertificate(context.Background(), &xkmstransport.GetCACertificateRequest{})
		if err != nil {
			t.Fatalf("GetCACertificate: %v", err)
		}
		return resp.CertificatePEM
	}

	if !bytes.Equal(get(), certOf(caA)) {
		t.Fatal("before rotation GetCACertificate did not return CA a")
	}
	mu.Lock()
	current = caB
	mu.Unlock()
	if !bytes.Equal(get(), certOf(caB)) {
		t.Fatal("after rotation GetCACertificate did not return CA b")
	}

	// Issuance after the swap is signed by the new CA.
	resp, err := s.IssueCertificate(tenantctx.WithSystem(context.Background()), &xkmstransport.IssueCertificateRequest{
		CommonName: "leaf.example.test", ValidityDays: 1,
	})
	if err != nil {
		t.Fatalf("issue after rotation: %v", err)
	}
	block, _ := pem.Decode(resp.CertificatePEM)
	if block == nil {
		t.Fatal("issued certificate is not PEM")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse issued certificate: %v", err)
	}
	caBCert, _ := caB.CACertificate()
	if err := leaf.CheckSignatureFrom(caBCert); err != nil {
		t.Fatalf("issued leaf not signed by the rotated CA: %v", err)
	}
}

func TestXKMSCAServicer_ServiceKindIssuesWithoutTheOption(t *testing.T) {
	s := New(testca.New(t, "xkmsca-svc-allowed"), testTrustDomain)
	if err := issueWithProfile(t, s, "server"); err != nil {
		t.Fatalf("server profile without RefuseServiceKind: %v", err)
	}
}
