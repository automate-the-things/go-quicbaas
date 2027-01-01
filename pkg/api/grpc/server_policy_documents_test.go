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

package grpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// fakePolicyDocs is a documents.Servicer that records the tenant it was
// called with and answers err when set.
type fakePolicyDocs struct {
	err    error
	tenant string
	docs   map[string]policy.Document
}

func (f *fakePolicyDocs) Put(_ context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	f.tenant = tenant
	if f.err != nil {
		return policy.SignedDocument{}, f.err
	}
	if f.docs == nil {
		f.docs = map[string]policy.Document{}
	}
	f.docs[string(doc.Kind)+"/"+doc.Name] = doc
	return policy.SignedDocument{Document: doc, KeyID: "policy-signing-" + tenant}, nil
}

func (f *fakePolicyDocs) Get(_ context.Context, tenant string, kind policy.Kind, name string) (policy.Document, error) {
	f.tenant = tenant
	if f.err != nil {
		return policy.Document{}, f.err
	}
	d, ok := f.docs[string(kind)+"/"+name]
	if !ok {
		return policy.Document{}, policy.ErrNotFound
	}
	return d, nil
}

func TestPolicyDocumentServer_PutThenGet(t *testing.T) {
	fake := &fakePolicyDocs{}
	srv := NewPolicyDocumentServer(fake, createOrchestratorGRPCTestLogger())
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	spec := []byte(`{"intake":"open"}`)

	put, err := srv.PutPolicyDocument(ctx, &pb.PutPolicyDocumentRequest{Kind: "admission", Name: "default", Version: 3, Spec: spec})
	require.NoError(t, err)
	assert.Equal(t, "acme", fake.tenant)
	assert.Equal(t, "acme", put.GetTenant())
	assert.Equal(t, "policy-signing-acme", put.GetKeyId())
	assert.Equal(t, uint64(3), put.GetVersion())

	got, err := srv.GetPolicyDocument(ctx, &pb.GetPolicyDocumentRequest{TenantId: "acme", Kind: "admission", Name: "default"})
	require.NoError(t, err)
	assert.Equal(t, "admission", got.GetKind())
	assert.Equal(t, "default", got.GetName())
	assert.Empty(t, got.GetKeyId(), "get carries no key id")
	assert.JSONEq(t, string(spec), string(got.GetSpec()))
}

func TestPolicyDocumentServer_StatusMapping(t *testing.T) {
	cases := []struct {
		err  error
		code codes.Code
	}{
		{documents.ErrUnavailable, codes.Unavailable},
		{fmt.Errorf("%w: admission/x", policy.ErrNotFound), codes.NotFound},
		{policy.ErrStaleVersion, codes.FailedPrecondition},
		{policy.ErrWrongTenant, codes.PermissionDenied},
		{fmt.Errorf("%w: test/x", policy.ErrOwnedKind), codes.PermissionDenied},
		{fmt.Errorf("%w: test/x", policy.ErrSystemKind), codes.PermissionDenied},
		{policy.ErrTenantRequired, codes.InvalidArgument},
		{policy.ErrUnknownKind, codes.InvalidArgument},
		{policy.ErrIAMKind, codes.InvalidArgument},
		{policy.ErrInvalidSpec, codes.InvalidArgument},
		{policy.ErrInvalidDoc, codes.InvalidArgument},
		{policy.ErrEmptyKind, codes.InvalidArgument},
		{errors.New("kv: disk on fire"), codes.Internal},
	}
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for _, tc := range cases {
		t.Run(tc.err.Error(), func(t *testing.T) {
			srv := NewPolicyDocumentServer(&fakePolicyDocs{err: tc.err}, createOrchestratorGRPCTestLogger())
			_, perr := srv.PutPolicyDocument(ctx, &pb.PutPolicyDocumentRequest{Kind: "admission", Name: "x", Spec: json.RawMessage(`{}`)})
			assert.Equal(t, tc.code, status.Code(perr), "put: %v", perr)
			_, gerr := srv.GetPolicyDocument(ctx, &pb.GetPolicyDocumentRequest{Kind: "admission", Name: "x"})
			assert.Equal(t, tc.code, status.Code(gerr), "get: %v", gerr)
			if tc.code == codes.Internal {
				assert.Equal(t, policyDocumentInternal, status.Convert(perr).Message(), "no internal text leaked")
			}
		})
	}
}

func TestPolicyDocumentServer_RefusesAnotherTenant(t *testing.T) {
	fake := &fakePolicyDocs{}
	srv := NewPolicyDocumentServer(fake, createOrchestratorGRPCTestLogger())
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	_, err := srv.PutPolicyDocument(ctx, &pb.PutPolicyDocumentRequest{TenantId: "other", Kind: "admission", Name: "x", Spec: []byte(`{}`)})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	_, err = srv.GetPolicyDocument(ctx, &pb.GetPolicyDocumentRequest{TenantId: "other", Kind: "admission", Name: "x"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	assert.Empty(t, fake.tenant, "the service is never reached")
}

func TestPolicyDocumentServer_NilServiceUnavailable(t *testing.T) {
	srv := NewPolicyDocumentServer(nil, createOrchestratorGRPCTestLogger())
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := srv.GetPolicyDocument(ctx, &pb.GetPolicyDocumentRequest{Kind: "admission", Name: "x"})
	assert.Equal(t, codes.Unavailable, status.Code(err))
}
