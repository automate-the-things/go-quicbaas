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

package iam_test

import (
	"context"
	"crypto/x509/pkix"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestMTLSClientAuth_DisabledClientIsNotFound proves both certificate
// authenticators refuse a disabled client as they refuse an unknown one, and
// accept the same certificate while the client is enabled.
func TestMTLSClientAuth_DisabledClientIsNotFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	selfCert, selfPEM := makeSelfSigned(t, pkix.Name{CommonName: "svc-agent"}, nil)
	pinned := &iam.Application{
		ClientID: "app_self", TenantID: "tenant1",
		TokenEndpointAuthMethod: iam.AuthMethodSelfSignedTLSClientAuth,
	}
	if err := pinned.PinMTLSCert(selfPEM); err != nil {
		t.Fatalf("PinMTLSCert: %v", err)
	}
	caCert, caKey, pool := makeCA(t)
	pkiCert := makeIssuedCert(t, caCert, caKey, pkix.Name{CommonName: "fleet-agent-1"}, nil)
	named := &iam.Application{
		ClientID: "app_pki", TenantID: "tenant1",
		TokenEndpointAuthMethod: iam.AuthMethodTLSClientAuth,
		MTLSSubjectDN:           pkiCert.Subject.String(),
	}

	selfAuth := func(app *iam.Application) error {
		_, err := iam.NewSelfSignedClientAuth(newMemAppStorage(app)).AuthenticateClient(ctx, selfCert, app.ClientID)
		return err
	}
	pkiAuth := func(app *iam.Application) error {
		_, err := iam.NewPKIClientAuth(pool, newMemAppStorage(app)).AuthenticateClient(ctx, pkiCert, app.ClientID)
		return err
	}
	for name, tc := range map[string]struct {
		app  *iam.Application
		auth func(*iam.Application) error
	}{
		"self-signed": {pinned, selfAuth},
		"pki":         {named, pkiAuth},
	} {
		if err := tc.auth(tc.app); err != nil {
			t.Errorf("%s: enabled client refused: %v", name, err)
		}
		tc.app.Disabled = true
		if err := tc.auth(tc.app); !errors.Is(err, iam.ErrMTLSClientNotFound) {
			t.Errorf("%s: disabled client error = %v, want ErrMTLSClientNotFound", name, err)
		}
	}
}
