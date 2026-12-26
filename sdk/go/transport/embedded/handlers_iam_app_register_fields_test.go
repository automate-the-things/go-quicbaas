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

package embedded

import (
	"context"
	"slices"
	"testing"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// TestHandleIAMAppRegister_KeepsResourcePrefixGrantsAndSecret registers
// through the embedded transport and checks that the resource prefix is
// stored, the grant types come back, and the response carries the one-time
// plaintext client secret, which authenticates the client, while Get and
// List never return it (#2563).
func TestHandleIAMAppRegister_KeepsResourcePrefixGrantsAndSecret(t *testing.T) {
	t.Parallel()
	f := newAppUpdateFieldsFixture(t)
	grants := []iamsdk.GrantType{iamsdk.GrantTypeAuthorizationCode, iamsdk.GrantTypeRefreshToken}

	resp, err := handleIAMAppRegister(f.ctx, f.svc, &embeddedRegisterAppRequest{
		TenantID: "tenant-a",
		App: &iamsdk.RegisterAppRequest{
			Name:           "Prefixed",
			RedirectURIs:   []string{"https://prefixed.example/cb"},
			ResourcePrefix: "orders/",
			GrantTypes:     grants,
		},
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	created := resp.(*iamsdk.Application)
	if created.ResourcePrefix != "orders/" {
		t.Errorf("register result resource prefix = %q, want orders/", created.ResourcePrefix)
	}
	if !slices.Equal(created.GrantTypes, grants) {
		t.Errorf("register result grant types = %v, want %v", created.GrantTypes, grants)
	}
	if created.ClientSecret == "" {
		t.Fatal("register result carries no client secret")
	}
	if _, err := f.svc.apps.ValidateClient(context.Background(), created.ClientID, created.ClientSecret); err != nil {
		t.Errorf("the returned secret does not authenticate the client: %v", err)
	}

	got, err := handleIAMAppGet(f.ctx, f.svc, &embeddedAppRequest{ClientID: created.ClientID})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	fetched := got.(*iamsdk.Application)
	if fetched.ResourcePrefix != "orders/" {
		t.Errorf("stored resource prefix = %q, want orders/", fetched.ResourcePrefix)
	}
	if !slices.Equal(fetched.GrantTypes, grants) {
		t.Errorf("stored grant types = %v, want %v", fetched.GrantTypes, grants)
	}
	if fetched.ClientSecret != "" {
		t.Error("Get returned a client secret")
	}

	listed, err := handleIAMAppList(f.ctx, f.svc, &embeddedAppRequest{TenantID: "tenant-a"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, a := range listed.(*iamsdk.ListAppsResponse).Applications {
		if a.ClientSecret != "" {
			t.Errorf("List returned a client secret for %s", a.ClientID)
		}
	}
}
