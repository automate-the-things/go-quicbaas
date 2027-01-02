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

package service

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/internal/identityauthz"
)

// decidingComponents are IAM components that decide for an identity.
type decidingComponents struct {
	*mockIAMComponents
	asked *qrdbsdk.Identity
	err   error
}

func (c *decidingComponents) AuthorizeIdentity(_ context.Context, identity *qrdbsdk.Identity, _, _ string) error {
	c.asked = identity
	return c.err
}

// TestQuicBaaS_AuthorizeIdentity proves the service passes the caller's own
// identity to its IAM components and returns their answer.
func TestQuicBaaS_AuthorizeIdentity(t *testing.T) {
	identity := &qrdbsdk.Identity{Subject: "svc"}
	for _, want := range []error{nil, &qrdbsdk.PermissionDeniedError{}} {
		components := &decidingComponents{mockIAMComponents: &mockIAMComponents{}, err: want}
		svc := &quicBaaS{}
		svc.SetIAMProvider(components)
		if err := svc.AuthorizeIdentity(context.Background(), identity, "tenants", "read"); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
		if components.asked != identity {
			t.Errorf("the components were asked about %+v, want the caller's identity", components.asked)
		}
	}
}

// TestQuicBaaS_AuthorizeIdentityRefusesWhatItCannotDecide proves a service
// whose chain ends before an authorizer, and a caller without a subject, are
// refused with their typed errors.
func TestQuicBaaS_AuthorizeIdentityRefusesWhatItCannotDecide(t *testing.T) {
	ctx := context.Background()
	for name, svc := range map[string]*quicBaaS{
		"no provider":                          {},
		"provider that cannot decide":          {iamProvider: &mockIAMServiceProvider{}},
		"provider without components":          {iamProvider: &iamServiceAdapter{}},
		"components that cannot decide for it": {iamProvider: &iamServiceAdapter{components: &mockIAMComponents{}}},
	} {
		err := svc.AuthorizeIdentity(ctx, &qrdbsdk.Identity{Subject: "svc"}, "tenants", "read")
		var unavailable *identityauthz.UnavailableError
		if !errors.As(err, &unavailable) {
			t.Errorf("%s: got %v, want UnavailableError", name, err)
		}
	}
	for name, identity := range map[string]*qrdbsdk.Identity{"nil": nil, "empty subject": {ScopePermissions: []string{"tenants:read"}}} {
		components := &decidingComponents{mockIAMComponents: &mockIAMComponents{}}
		adapter := &iamServiceAdapter{components: components}
		for hop, authorizer := range map[string]identityauthz.Authorizer{"service": &quicBaaS{iamProvider: adapter}, "provider": adapter} {
			err := authorizer.AuthorizeIdentity(ctx, identity, "tenants", "read")
			var required *identityauthz.RequiredError
			if !errors.As(err, &required) || components.asked != nil {
				t.Errorf("%s, %s: got %v, asked %v, want RequiredError and no question", hop, name, err, components.asked)
			}
		}
	}
}
