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
	"context"
	"crypto/x509"
	stderrors "errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// fleetNodeProfileCA is a real CA that signs a fleet node profile request
// without the profile registered: the server registers the profile on its own
// CA, which this package does not build.
type fleetNodeProfileCA struct {
	xkmssdk.TrustedCA
}

func (c fleetNodeProfileCA) SignCSR(ctx context.Context, csrPEM []byte, opts *xkmssdk.TrustedCASignOptions) (*x509.Certificate, error) {
	if opts != nil && opts.Profile == service.FleetNodeCertProfile {
		trimmed := *opts
		trimmed.Profile = ""
		opts = &trimmed
	}
	return c.TrustedCA.SignCSR(ctx, csrPEM, opts)
}

func newFleetNodeTestServicer(t *testing.T) *xkmsCAServicer {
	t.Helper()
	return newXKMSCAServicer(fleetNodeProfileCA{TrustedCA: testca.New(t, "xkmsca-fleet-node-ca")}, testTrustDomain)
}

func TestSignCSR_RecordsAFleetNodeCertificateUnderTheTenant(t *testing.T) {
	ca := newFleetNodeTestServicer(t)
	var gotTenant string
	var gotCert *x509.Certificate
	WithFleetNodeCertRecorder(func(_ context.Context, tenantID string, cert *x509.Certificate) error {
		gotTenant, gotCert = tenantID, cert
		return nil
	})(ca)

	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	resp, err := ca.SignCSR(ctx, &xkmstransport.SignCSRRequest{
		CSRPEM:   newTestCSR(t, "agent01"),
		Profile:  service.FleetNodeCertProfile,
		TenantID: "tenant-a",
	})
	if err != nil {
		t.Fatalf("SignCSR: %v", err)
	}
	if gotTenant != "tenant-a" || gotCert == nil {
		t.Fatalf("recorded tenant=%q cert=%v, want tenant-a and the signed certificate", gotTenant, gotCert)
	}
	if gotCert.SerialNumber.Text(16) != resp.SerialNumber {
		t.Errorf("recorded serial %s, returned %s", gotCert.SerialNumber.Text(16), resp.SerialNumber)
	}
}

func TestSignCSR_FleetNodeRecordFailureReturnsNoCertificate(t *testing.T) {
	ca := newFleetNodeTestServicer(t)
	injected := stderrors.New("injected record failure")
	WithFleetNodeCertRecorder(func(context.Context, string, *x509.Certificate) error { return injected })(ca)

	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	resp, err := ca.SignCSR(ctx, &xkmstransport.SignCSRRequest{
		CSRPEM:   newTestCSR(t, "agent01"),
		Profile:  service.FleetNodeCertProfile,
		TenantID: "tenant-a",
	})
	if !stderrors.Is(err, injected) {
		t.Fatalf("err = %v, want the record failure", err)
	}
	if resp != nil {
		t.Fatal("a certificate that was not recorded must not be handed back")
	}
}

func TestSignCSR_RecordsOnlyTheFleetNodeProfile(t *testing.T) {
	ca := newFleetNodeTestServicer(t)
	called := false
	WithFleetNodeCertRecorder(func(context.Context, string, *x509.Certificate) error {
		called = true
		return nil
	})(ca)

	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	if _, err := ca.SignCSR(ctx, &xkmstransport.SignCSRRequest{
		CSRPEM:   newTestCSR(t, "alice"),
		Profile:  "client",
		TenantID: "tenant-a",
	}); err != nil {
		t.Fatalf("SignCSR: %v", err)
	}
	if called {
		t.Fatal("a certificate of another profile must not be recorded as a fleet node")
	}
}
