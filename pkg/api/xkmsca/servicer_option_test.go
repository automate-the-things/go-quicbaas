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
	stderrors "errors"
	"testing"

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

func TestXKMSCAServicer_ServiceKindIssuesWithoutTheOption(t *testing.T) {
	s := New(testca.New(t, "xkmsca-svc-allowed"), testTrustDomain)
	if err := issueWithProfile(t, s, "server"); err != nil {
		t.Fatalf("server profile without RefuseServiceKind: %v", err)
	}
}
