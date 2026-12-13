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

package server

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	qrdbv1 "github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// qrdbScopedAuthorizer is a stand-in for the platform-token validator that
// decides scope: every known bearer is the row1652-acme tenant and holds only
// the permissions granted to it. It records each permission the gate asks.
type qrdbScopedAuthorizer struct {
	mu     sync.Mutex
	grants map[string]map[string]bool
	asked  []string
}

// Authorize grants requiredPerm only when the token holds it.
func (a *qrdbScopedAuthorizer) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, requiredPerm)
	held, ok := a.grants[token]
	if !ok {
		return nil, &platformtoken.InvalidTokenError{Detail: "unknown token"}
	}
	if !held[requiredPerm] {
		return nil, &platformtoken.ScopeDeniedError{Required: requiredPerm}
	}
	return &platformtoken.AuthorizedContext{
		Subject:  "row1652-" + token,
		Username: token,
		TenantID: "row1652-acme",
		Scopes:   []string{requiredPerm},
	}, nil
}

func (a *qrdbScopedAuthorizer) take() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	asked := a.asked
	a.asked = nil
	return asked
}

// qrdbProtoPermission returns the permission go-qrdb declares in the
// (qrdb.v1.permission) option of a qrdb.v1.QRDBService method.
func qrdbProtoPermission(t *testing.T, method string) string {
	t.Helper()
	d, err := protoregistry.GlobalFiles.FindDescriptorByName("qrdb.v1.QRDBService")
	require.NoError(t, err)
	md := d.(protoreflect.ServiceDescriptor).Methods().ByName(protoreflect.Name(method))
	require.NotNil(t, md, "QRDBService has no method %s", method)
	perm, ok := proto.GetExtension(md.Options(), qrdbv1.E_Permission).(string)
	require.True(t, ok && perm != "", "%s carries no qrdb.v1.permission option", method)
	return perm
}

// TestServer_QRDBServiceOnUnixSocket_GrantsOnlyTheProtoPermission proves the
// Unix socket's qrdb data RPCs are under the platform's authorization gate,
// each with the permission go-qrdb declares for it in its proto: the gate
// asks for exactly that permission, refuses a token that lacks it, and
// serves a token that holds only it.
func TestServer_QRDBServiceOnUnixSocket_GrantsOnlyTheProtoPermission(t *testing.T) {
	authz := &qrdbScopedAuthorizer{grants: map[string]map[string]bool{"tok-none": {}}}
	ctx, cl := qrdbUnixAuthedDataServer(t, authz, "row1652-acme")
	guarded, ok := cl.KV().(qrdbtransport.GuardedKVClient)
	require.True(t, ok)
	db := tenant.DefaultDatabase
	put := []qrdbtransport.Op{{Type: qrdbtransport.OpPut, Key: []byte("row1652/authz-batch"), Value: []byte("v")}}

	cases := []struct {
		method string
		call   func(context.Context) error
	}{
		{"Put", func(c context.Context) error { return cl.KV().Put(c, "row1652/authz", []byte("v")) }},
		{"Get", func(c context.Context) error { _, err := cl.KV().Get(c, "row1652/authz"); return err }},
		{"Delete", func(c context.Context) error { return cl.KV().Delete(c, "row1652/authz") }},
		{"PutIfAbsent", func(c context.Context) error {
			_, err := guarded.PutIfAbsent(c, "row1652/authz-g", []byte("v"))
			return err
		}},
		{"CompareAndDelete", func(c context.Context) error {
			_, err := guarded.CompareAndDelete(c, "row1652/authz-g", []byte("v"))
			return err
		}},
		{"Batch", func(c context.Context) error { _, err := cl.Batch().ExecuteBatch(c, put); return err }},
		{"Transaction", func(c context.Context) error {
			_, err := cl.Transaction().ExecuteTransaction(c, &qrdbtransport.TransactionRequest{SuccessOps: put})
			return err
		}},
		{"CurrentRevision", func(c context.Context) error { _, err := cl.MVCC().CurrentRevision(c); return err }},
		{"IndexList", func(c context.Context) error { _, err := cl.Index().IndexList(c); return err }},
		{"CreateCollection", func(c context.Context) error {
			_, err := cl.Collections().CreateCollection(c, qrdbtransport.CreateCollectionRequest{Database: db, Name: "row1652authz"})
			return err
		}},
		{"ListCollections", func(c context.Context) error { _, err := cl.Collections().ListCollections(c, db); return err }},
	}
	as := func(tok string) context.Context {
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok)
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			want := qrdbProtoPermission(t, tc.method)
			authz.take()

			err := tc.call(as("tok-none"))
			require.Equal(t, codes.PermissionDenied, status.Code(err), "a token without %s: %v", want, err)
			require.Equal(t, []string{want}, authz.take(), "the permission the gate asks for %s", tc.method)

			tok := "tok-" + tc.method
			authz.mu.Lock()
			authz.grants[tok] = map[string]bool{want: true}
			authz.mu.Unlock()
			err = tc.call(as(tok))
			require.NoError(t, err, "a token holding only %s", want)
			require.Equal(t, []string{want}, authz.take(), "the permission the gate asks for %s", tc.method)
		})
	}
}
