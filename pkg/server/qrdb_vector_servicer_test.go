//go:build !integration

// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"context"
	"testing"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestQRDBVectorServicer_NoNodeUnavailable pins that the embedded vector
// servicer refuses every verb with the typed unavailable error while the node
// is absent, instead of panicking or answering empty.
func TestQRDBVectorServicer_NoNodeUnavailable(t *testing.T) {
	svc := (&Server{}).QRDBVectorServicer()
	// A bound tenant passes the tenant step, so the node's absence answers.
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for name, call := range map[string]func() error{
		"CreateNamespace": func() error {
			_, err := svc.CreateNamespace(ctx, &qrdbservice.CreateNamespaceRequest{})
			return err
		},
		"UpdateNamespace": func() error {
			_, err := svc.UpdateNamespace(ctx, &qrdbservice.UpdateNamespaceRequest{})
			return err
		},
		"DeleteNamespace": func() error {
			_, err := svc.DeleteNamespace(ctx, &qrdbservice.DeleteNamespaceRequest{})
			return err
		},
		"ListNamespaces": func() error {
			_, err := svc.ListNamespaces(ctx, &qrdbservice.ListNamespacesRequest{})
			return err
		},
		"GetNamespaceInfo": func() error {
			_, err := svc.GetNamespaceInfo(ctx, &qrdbservice.GetNamespaceInfoRequest{})
			return err
		},
		"UpsertVector": func() error {
			_, err := svc.UpsertVector(ctx, &qrdbservice.UpsertVectorRequest{})
			return err
		},
		"GetVector": func() error {
			_, err := svc.GetVector(ctx, &qrdbservice.GetVectorRequest{})
			return err
		},
		"DeleteVector": func() error {
			_, err := svc.DeleteVector(ctx, &qrdbservice.DeleteVectorRequest{})
			return err
		},
		"BatchUpsert": func() error {
			_, err := svc.BatchUpsert(ctx, &qrdbservice.BatchUpsertRequest{})
			return err
		},
		"BatchDeleteVectors": func() error {
			_, err := svc.BatchDeleteVectors(ctx, &qrdbservice.BatchDeleteVectorsRequest{})
			return err
		},
		"ListVectors": func() error {
			_, err := svc.ListVectors(ctx, &qrdbservice.ListVectorsRequest{})
			return err
		},
		"UpdateMetadata": func() error {
			_, err := svc.UpdateMetadata(ctx, &qrdbservice.UpdateVectorMetadataRequest{})
			return err
		},
		"SearchSimilar": func() error {
			_, err := svc.SearchSimilar(ctx, &qrdbservice.SearchSimilarRequest{})
			return err
		},
		"SearchByMetadata": func() error {
			_, err := svc.SearchByMetadata(ctx, &qrdbservice.SearchByMetadataRequest{})
			return err
		},
		"HybridSearch": func() error {
			_, err := svc.HybridSearch(ctx, &qrdbservice.HybridSearchRequest{})
			return err
		},
		"SearchByID": func() error {
			_, err := svc.SearchByID(ctx, &qrdbservice.SearchByIDRequest{})
			return err
		},
		"RebuildIndex": func() error {
			_, err := svc.RebuildIndex(ctx, &qrdbservice.RebuildIndexRequest{})
			return err
		},
		"GetRebuildProgress": func() error {
			_, err := svc.GetRebuildProgress(ctx, &qrdbservice.GetRebuildProgressRequest{})
			return err
		},
		"GetIndexStats": func() error {
			_, err := svc.GetIndexStats(ctx, &qrdbservice.GetIndexStatsRequest{})
			return err
		},
		"CompactNamespace": func() error {
			_, err := svc.CompactNamespace(ctx, &qrdbservice.CompactNamespaceRequest{})
			return err
		},
		"GetCompactionProgress": func() error {
			_, err := svc.GetCompactionProgress(ctx, &qrdbservice.GetCompactionProgressRequest{})
			return err
		},
	} {
		var unavailable *QRDBUserServiceUnavailableError
		require.ErrorAs(t, call(), &unavailable, name)
		require.Equal(t, "vector", unavailable.Surface, name)
	}
}

// TestQRDBVectorCallContext_EmbeddedTenantRules pins the tenant an embedded
// vector call acts for: the one tenant its carriers name, an explicit system
// binding for system data, and a forbidden refusal for a call that carries no
// tenant, carriers that disagree, or a tenantless identity or subject.
func TestQRDBVectorCallContext_EmbeddedTenantRules(t *testing.T) {
	bg := context.Background()
	identity := func(ctx context.Context, id string) context.Context {
		return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "user-" + id, TenantID: id})
	}
	subject := func(ctx context.Context, id string) context.Context {
		return auth.SubjectIntoContext(ctx, interfaces.Subject{ID: "u-" + id, TenantID: id, Authenticated: true})
	}
	admitted := map[string]struct {
		ctx  context.Context
		want string
	}{
		"bound tenant":                   {tenantctx.WithTenant(bg, "acme"), "acme"},
		"explicit system":                {tenantctx.WithSystem(bg), tenantctx.SystemTenantID},
		"SDK tenant":                     {sdktransport.ContextWithTenant(bg, "acme"), "acme"},
		"identity":                       {identity(bg, "acme"), "acme"},
		"subject":                        {subject(bg, "acme"), "acme"},
		"agreeing carriers":              {subject(identity(sdktransport.ContextWithTenant(tenantctx.WithTenant(bg, "acme"), "acme"), "acme"), "acme"), "acme"},
		"tenantless subject, SDK tenant": {auth.SubjectIntoContext(sdktransport.ContextWithTenant(bg, "acme"), interfaces.Subject{ID: "u", Authenticated: true}), "acme"},
	}
	for name, tc := range admitted {
		ctx, err := qrdbVectorCallContext(tc.ctx)
		require.NoError(t, err, name)
		got, ok := tenantctx.Lookup(ctx)
		require.True(t, ok, name)
		require.Equal(t, tc.want, got, name)
		require.Equal(t, tc.want, tenant.FromContext(ctx), "%s: the scope go-qrdb resolves", name)
	}

	refused := map[string]context.Context{
		"no carrier":                      bg,
		"bound and SDK tenants disagree":  sdktransport.ContextWithTenant(tenantctx.WithTenant(bg, "acme"), "globex"),
		"subject and SDK tenant disagree": subject(sdktransport.ContextWithTenant(bg, "globex"), "acme"),
		"identity and bound disagree":     identity(tenantctx.WithTenant(bg, "acme"), "globex"),
		"system binding, tenant subject":  subject(tenantctx.WithSystem(bg), "acme"),
		"tenantless identity":             qrdbsdk.WithIdentity(sdktransport.ContextWithTenant(bg, "acme"), &qrdbsdk.Identity{Subject: "u"}),
		"tenantless subject":              auth.SubjectIntoContext(bg, interfaces.Subject{ID: "u", Authenticated: true}),
	}
	for name, ctx := range refused {
		_, err := qrdbVectorCallContext(ctx)
		var qe *qberrors.QBError
		require.ErrorAs(t, err, &qe, name)
		require.Equal(t, qberrors.ErrForbidden, qe.Code, name)
	}
}

// TestQRDBVectorServicer_NoTenantRefusedBeforeDispatch pins that the embedded
// servicer refuses a call with no tenant as forbidden, never as the system
// tenant, and that a call whose carriers disagree is refused the same way.
func TestQRDBVectorServicer_NoTenantRefusedBeforeDispatch(t *testing.T) {
	svc := (&Server{}).QRDBVectorServicer()
	for name, ctx := range map[string]context.Context{
		"no tenant":   context.Background(),
		"conflicting": sdktransport.ContextWithTenant(tenantctx.WithTenant(context.Background(), "acme"), "globex"),
	} {
		_, err := svc.ListNamespaces(ctx, &qrdbservice.ListNamespacesRequest{})
		var qe *qberrors.QBError
		require.ErrorAs(t, err, &qe, name)
		require.Equal(t, qberrors.ErrForbidden, qe.Code, name)
		var unavailable *QRDBUserServiceUnavailableError
		require.NotErrorAs(t, err, &unavailable, "%s is refused before the registry resolves", name)
	}
}

// SetSealedForTest holds srv's sealed-window probe in its sealed state (true)
// or releases it (false), the way a seal-disabled boot holds it until the
// data-plane barrier is published. The external server_test package uses it
// to seal a node its SDK handle already reaches.
func SetSealedForTest(srv *Server, sealed bool) {
	srv.dataPlaneBarrierPending.Store(sealed)
}
