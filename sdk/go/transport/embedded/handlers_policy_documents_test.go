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
	"encoding/json"
	"fmt"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// fakeDocuments is an in-memory documents.Servicer that records the tenant
// each call acts in and answers err when it is set.
type fakeDocuments struct {
	tenant string
	stored policy.Document
	err    error
}

func (f *fakeDocuments) Put(_ context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	f.tenant = tenant
	if f.err != nil {
		return policy.SignedDocument{}, f.err
	}
	doc.Tenant = tenant
	f.stored = doc
	return policy.SignedDocument{Document: doc, KeyID: "key-1"}, nil
}

func (f *fakeDocuments) Get(_ context.Context, tenant string, kind policy.Kind, name string) (policy.Document, error) {
	f.tenant = tenant
	if f.err != nil {
		return policy.Document{}, f.err
	}
	if f.stored.Kind != kind || f.stored.Name != name {
		return policy.Document{}, policy.ErrNotFound
	}
	return f.stored, nil
}

type policyDocumentsFacade struct {
	service.QuicBaaS
	docs documents.Servicer
}

func (f policyDocumentsFacade) PolicyDocuments() documents.Servicer { return f.docs }

func newPolicyDocumentsClient(t *testing.T, facade service.QuicBaaS) policydocuments.Client {
	t.Helper()
	tr, err := New(facade)
	if err != nil {
		t.Fatal(err)
	}
	return policydocuments.NewClient(tr)
}

func TestPolicyDocumentsEmbedded_RoundTrip(t *testing.T) {
	fake := &fakeDocuments{}
	client := newPolicyDocumentsClient(t, policyDocumentsFacade{docs: fake})
	ctx := tenantctx.WithTenant(context.Background(), "t1")
	put, err := client.Put(ctx, &policydocuments.PutRequest{
		TenantID: "t1", Kind: "admission", Name: "n", Version: 2, Spec: json.RawMessage(`{"intake":"open"}`),
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if put.Tenant != "t1" || put.Kind != "admission" || put.Name != "n" || put.Version != 2 || put.KeyID != "key-1" || string(put.Spec) != `{"intake":"open"}` {
		t.Errorf("put = %+v", put)
	}
	got, err := client.Get(ctx, &policydocuments.GetRequest{TenantID: "t1", Kind: "admission", Name: "n"})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Version != 2 || got.KeyID != "" || string(got.Spec) != `{"intake":"open"}` {
		t.Errorf("get = %+v", got)
	}
}

func TestPolicyDocumentsEmbedded_OmittedTenantIsBound(t *testing.T) {
	fake := &fakeDocuments{}
	client := newPolicyDocumentsClient(t, policyDocumentsFacade{docs: fake})
	ctx := tenantctx.WithTenant(context.Background(), "bound")
	if _, err := client.Put(ctx, &policydocuments.PutRequest{Kind: "admission", Name: "n", Version: 1, Spec: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("put: %v", err)
	}
	if fake.tenant != "bound" {
		t.Errorf("tenant = %q, want the bound tenant", fake.tenant)
	}
}

// TestPolicyDocumentsEmbedded_RefusesOtherTenant pins that a request naming
// a tenant other than the bound one is refused on both verbs before the
// documents service is called.
func TestPolicyDocumentsEmbedded_RefusesOtherTenant(t *testing.T) {
	fake := &fakeDocuments{}
	client := newPolicyDocumentsClient(t, policyDocumentsFacade{docs: fake})
	ctx := tenantctx.WithTenant(context.Background(), "bound")
	_, err := client.Put(ctx, &policydocuments.PutRequest{TenantID: "other", Kind: "admission", Name: "n", Version: 1, Spec: json.RawMessage(`{}`)})
	if sdkerrors.Code(err) != sdkerrors.CodeForbidden {
		t.Errorf("put into another tenant: %v, want forbidden", err)
	}
	_, err = client.Get(ctx, &policydocuments.GetRequest{TenantID: "other", Kind: "admission", Name: "n"})
	if sdkerrors.Code(err) != sdkerrors.CodeForbidden {
		t.Errorf("get from another tenant: %v, want forbidden", err)
	}
	if _, err := client.Get(context.Background(), &policydocuments.GetRequest{TenantID: "other", Kind: "admission", Name: "n"}); err == nil {
		t.Error("an unbound call naming a tenant must be refused")
	}
	if fake.tenant != "" {
		t.Errorf("the documents service was called with tenant %q", fake.tenant)
	}
}

func TestPolicyDocumentsEmbedded_MapsErrors(t *testing.T) {
	cases := []struct {
		err  error
		code sdkerrors.ErrorCode
	}{
		{documents.ErrUnavailable, sdkerrors.CodeUnavailable},
		{policy.ErrNotFound, sdkerrors.CodeNotFound},
		{policy.ErrStaleVersion, sdkerrors.CodePreconditionFailed},
		{policy.ErrWrongTenant, sdkerrors.CodeForbidden},
		{policy.ErrTenantRequired, sdkerrors.CodeInvalidInput},
		{policy.ErrUnknownKind, sdkerrors.CodeInvalidInput},
		{policy.ErrIAMKind, sdkerrors.CodeInvalidInput},
		{policy.ErrInvalidSpec, sdkerrors.CodeInvalidInput},
		{policy.ErrInvalidDoc, sdkerrors.CodeInvalidInput},
		{policy.ErrEmptyKind, sdkerrors.CodeInvalidInput},
		{fmt.Errorf("disk on fire"), sdkerrors.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.err.Error(), func(t *testing.T) {
			client := newPolicyDocumentsClient(t, policyDocumentsFacade{docs: &fakeDocuments{err: fmt.Errorf("wrapped: %w", tc.err)}})
			_, err := client.Get(tenantctx.WithTenant(context.Background(), "t1"), &policydocuments.GetRequest{TenantID: "t1", Kind: "admission", Name: "n"})
			if got := sdkerrors.Code(err); got != tc.code {
				t.Errorf("code = %v, want %v (%v)", got, tc.code, err)
			}
		})
	}
}

func TestPolicyDocumentsEmbedded_AbsentProviderUnavailable(t *testing.T) {
	get := &policydocuments.GetRequest{TenantID: "t1", Kind: "admission", Name: "n"}
	withoutProvider := newPolicyDocumentsClient(t, promptFacade{})
	if _, err := withoutProvider.Get(context.Background(), get); sdkerrors.Code(err) != sdkerrors.CodeUnavailable {
		t.Errorf("facade without the provider: %v", err)
	}
	nilServicer := newPolicyDocumentsClient(t, policyDocumentsFacade{})
	if _, err := nilServicer.Get(context.Background(), get); sdkerrors.Code(err) != sdkerrors.CodeUnavailable {
		t.Errorf("nil servicer: %v", err)
	}
}

func TestPolicyDocumentsEmbedded_RefusesWrongRequestType(t *testing.T) {
	tr, err := New(policyDocumentsFacade{docs: &fakeDocuments{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"Put", "Get"} {
		if _, err := tr.Request(context.Background(), policydocuments.ServiceName, method, "wrong"); err == nil {
			t.Errorf("%s with a wrong request type must be refused", method)
		}
	}
}
