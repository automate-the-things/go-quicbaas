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

package quicbaas

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pkgservice "github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// tenantRecordingTransport records the tenant bound on each call's context.
type tenantRecordingTransport struct {
	tenants []string
}

func (t *tenantRecordingTransport) Request(ctx context.Context, _, _ string, _ interface{}) (interface{}, error) {
	t.tenants = append(t.tenants, transport.TenantFromContext(ctx))
	return nil, nil
}

func (t *tenantRecordingTransport) RequestStream(ctx context.Context, _, _ string, _ interface{}) (transport.Stream, error) {
	t.tenants = append(t.tenants, transport.TenantFromContext(ctx))
	return nil, nil
}

func (t *tenantRecordingTransport) Conn() interface{} { return nil }
func (t *tenantRecordingTransport) Close() error      { return nil }
func (t *tenantRecordingTransport) Healthy() bool     { return true }

// TestClientKV_NamedTenant checks that the WithTenant tenant is bound onto KV
// calls, that a tenant the caller bound on the context wins, and that a
// client with no tenant binds none.
func TestClientKV_NamedTenant(t *testing.T) {
	get := &service.GetRequest{EntityType: "users", ID: 1}

	rec := &tenantRecordingTransport{}
	c := &client{transport: rec, opts: &clientOptions{tenantID: "tenant-a"}}
	_, err := c.KV().Get(context.Background(), get)
	require.NoError(t, err)
	_, err = c.KV().Get(transport.ContextWithTenant(context.Background(), "tenant-b"), get)
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-a", "tenant-b"}, rec.tenants)

	bare := &tenantRecordingTransport{}
	c = &client{transport: bare, opts: &clientOptions{}}
	_, err = c.KV().Get(context.Background(), get)
	require.NoError(t, err)
	assert.Equal(t, []string{""}, bare.tenants)
}

// TestWithNamedTenant_NamedTenant checks the wrapper binds the tenant on
// streams too and leaves the transport unwrapped when no tenant is set.
// TestClientKV_EmbeddedIdentityWinsOverWithTenant checks, through the public
// client, that an embedded client built WithTenant(A) runs a KV call
// authenticated as tenant B as B rather than refusing it, and still runs an
// unauthenticated call as A.
func TestClientKV_EmbeddedIdentityWinsOverWithTenant(t *testing.T) {
	var tenants []string
	probe := &mocks.MockQuicBaaS{
		GetFunc: func(ctx context.Context, req *pkgservice.GetRequest) (*pkgservice.GetResponse, error) {
			tenantID, _ := tenantctx.Lookup(ctx)
			tenants = append(tenants, tenantID)
			return &pkgservice.GetResponse{ID: req.ID, Found: true, Data: []byte(`{}`)}, nil
		},
	}
	c, err := NewClient("embedded", WithEmbedded(probe), WithTenant("tenant-a"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	get := &service.GetRequest{EntityType: "users", ID: 1}
	asB := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "u", TenantID: "tenant-b"})
	_, err = c.KV().Get(asB, get)
	require.NoError(t, err)
	_, err = c.KV().Get(context.Background(), get)
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-b", "tenant-a"}, tenants)
}

func TestWithNamedTenant_NamedTenant(t *testing.T) {
	rec := &tenantRecordingTransport{}
	assert.Same(t, Transport(rec), withNamedTenant(rec, ""))

	wrapped := withNamedTenant(rec, "tenant-a")
	_, err := wrapped.RequestStream(context.Background(), "svc", "M", nil)
	require.NoError(t, err)
	_, err = wrapped.RequestStream(transport.ContextWithTenant(context.Background(), "tenant-b"), "svc", "M", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-a", "tenant-b"}, rec.tenants)
}
