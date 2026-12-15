// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package quicbaas

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	qrdbdek "github.com/jeremyhahn/go-qrdb/pkg/dek"
	qrdbkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	qbtransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// memDEKResolver gives each tenant its own in-memory store, the way
// go-qrdb's tenant.StoreResolver gives each tenant its own keyspace.
type memDEKResolver struct {
	mu     sync.Mutex
	stores map[string]*qrdbkvstore.MemoryKVStore
}

func (r *memDEKResolver) Resolve(_ context.Context, tenantID string) (qrdbkvstore.KVStore, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stores == nil {
		r.stores = map[string]*qrdbkvstore.MemoryKVStore{}
	}
	s, ok := r.stores[tenantID]
	if !ok {
		s = qrdbkvstore.NewMemoryKVStore()
		r.stores[tenantID] = s
	}
	return s, nil
}

// newQRDBDEKService builds go-qrdb's own DEK service over an in-memory
// keyring.
func newQRDBDEKService(t *testing.T) QRDBDEKServicer {
	t.Helper()
	kr, err := qrdbdek.NewKeyring(&memDEKResolver{})
	require.NoError(t, err)
	svc, err := qrdbservice.NewDEKService(kr)
	require.NoError(t, err)
	return svc
}

// The re-exported DEK types are go-qrdb's own: SDK consumers never import
// go-qrdb/sdk/go to call its DEK service.
func TestSecurityQRDBDEK_TypeAliasesAreGoQRDBTypes(t *testing.T) {
	var dc QRDBDEKClient
	var _ qrdbtransport.DEKClient = dc
	var _ qrdbservice.DEKServicer = QRDBDEKServicer(nil)
	var _ *qrdbtransport.TenantDEKRequest = &QRDBTenantDEKRequest{}
	var _ *qrdbtransport.TenantDEKRetireRequest = &QRDBTenantDEKRetireRequest{}
	var _ *qrdbtransport.TenantDEKEncryptRequest = &QRDBTenantDEKEncryptRequest{}
	var _ *qrdbtransport.TenantDEKDecryptRequest = &QRDBTenantDEKDecryptRequest{}
	var _ *qrdbtransport.TenantDEKRewrapRequest = &QRDBTenantDEKRewrapRequest{}
	st := &QRDBTenantDEKStatusResponse{Versions: []QRDBTenantDEKVersion{{Version: 1}}}
	var _ *qrdbtransport.TenantDEKStatusResponse = st
	assert.Equal(t, uint64(1), st.Versions[0].Version)
}

// On the embedded transport Security().QRDBDEK() reaches go-qrdb's DEK
// servicer: the caller's tenant is the one named with
// transport.ContextWithTenant, rotation keeps old ciphertexts decrypting,
// another tenant sees no keyring and cannot open the first tenant's
// ciphertext, and a request naming another tenant is refused.
func TestSecurityQRDBDEK_EmbeddedReachesServicer(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV: stubKVService{}, Admin: stubAdminService{}, DEK: newQRDBDEKService(t),
	})
	dc, err := c.Security().QRDBDEK()
	require.NoError(t, err)

	ctx := context.Background()
	acme := qbtransport.ContextWithTenant(ctx, "acme")
	globex := qbtransport.ContextWithTenant(ctx, "globex")

	st, err := dc.TenantDEKStatus(acme, &QRDBTenantDEKRequest{})
	require.NoError(t, err)
	assert.Equal(t, uint64(0), st.CurrentVersion, "no keyring before the first encrypt or rotate")

	sealed, err := dc.TenantDEKEncrypt(acme, &QRDBTenantDEKEncryptRequest{Plaintext: []byte("secret"), AAD: []byte("row")})
	require.NoError(t, err)
	assert.Equal(t, uint64(1), sealed.Version)

	st, err = dc.TenantDEKRotate(acme, &QRDBTenantDEKRequest{})
	require.NoError(t, err)
	assert.Equal(t, "acme", st.TenantID)
	assert.Equal(t, uint64(2), st.CurrentVersion)

	opened, err := dc.TenantDEKDecrypt(acme, &QRDBTenantDEKDecryptRequest{Ciphertext: sealed.Ciphertext, AAD: []byte("row")})
	require.NoError(t, err)
	assert.Equal(t, []byte("secret"), opened.Plaintext)
	assert.Equal(t, uint64(1), opened.Version, "rotation keeps the old version decrypting")

	other, err := dc.TenantDEKStatus(globex, &QRDBTenantDEKRequest{})
	require.NoError(t, err)
	assert.Equal(t, "globex", other.TenantID)
	assert.Equal(t, uint64(0), other.CurrentVersion, "another tenant sees no keyring of the first")

	_, err = dc.TenantDEKDecrypt(globex, &QRDBTenantDEKDecryptRequest{Ciphertext: sealed.Ciphertext, AAD: []byte("row")})
	require.Error(t, err, "another tenant cannot open the first tenant's ciphertext")

	_, err = dc.TenantDEKRotate(acme, &QRDBTenantDEKRequest{TenantID: "globex"})
	var cross *qrdbdek.CrossTenantError
	require.ErrorAs(t, err, &cross, "a request naming another tenant is refused")
	assert.Equal(t, "globex", cross.RequestedTenant)
}

// An embedded client without a DEK servicer answers Unimplemented, never a
// client whose every call fails.
func TestSecurityQRDBDEK_EmbeddedWithoutServicer(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: stubAdminService{}})
	dc, err := c.Security().QRDBDEK()
	require.Error(t, err)
	assert.Nil(t, dc)
	assert.True(t, sdkerrors.IsUnimplemented(err), "got %v", err)
	assert.Contains(t, err.Error(), "QRDBEmbeddedServicers.DEK")
}

// REST, QUIC and MCP clients with a credential are refused with
// Unimplemented: go-qrdb's SDK transports there cannot carry it.
func TestSecurityQRDBDEK_RefusesAuthenticatedRESTQUICMCP(t *testing.T) {
	cases := []struct {
		name string
		tt   TransportType
		set  func(*clientOptions)
	}{
		{"rest bearer", TransportREST, func(o *clientOptions) { o.authToken = "tok" }},
		{"quic bearer", TransportQUIC, func(o *clientOptions) { o.authToken = "tok" }},
		{"mcp bearer", TransportMCP, func(o *clientOptions) { o.authToken = "tok" }},
		{"mcp token", TransportMCP, func(o *clientOptions) { o.mcpAuthToken = "tok" }},
		{"mcp username", TransportMCP, func(o *clientOptions) { o.mcpUsername = "u" }},
		{"mcp password", TransportMCP, func(o *clientOptions) { o.mcpPassword = "p" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewClient("localhost:8080", WithREST(), WithTimeout(time.Second))
			require.NoError(t, err)
			cc := c.(*client)
			cc.opts.transportType = tc.tt
			tc.set(cc.opts)

			dc, err := c.Security().QRDBDEK()
			require.Error(t, err)
			assert.Nil(t, dc)
			assert.True(t, sdkerrors.IsUnimplemented(err), "got %v", err)
			assert.Contains(t, err.Error(), qrdbMissingCredentialSeam)
		})
	}
}

// An unauthenticated REST client gets go-qrdb's own DEK client: there is no
// credential to lose.
func TestSecurityQRDBDEK_UnauthenticatedRESTReturnsGoQRDBClient(t *testing.T) {
	c, err := NewClient("localhost:8080", WithREST(), WithTimeout(time.Second))
	require.NoError(t, err)

	dc, err := c.Security().QRDBDEK()
	require.NoError(t, err)
	qc, err := c.(*client).qrdbClient()
	require.NoError(t, err)
	assert.Equal(t, qc.DEK(), dc, "the accessor hands back go-qrdb's own DEK client")
}

// After Close the accessor answers Unavailable.
func TestSecurityQRDBDEK_ClosedClient(t *testing.T) {
	c, err := NewClient("localhost:8080", WithREST(), WithTimeout(time.Second))
	require.NoError(t, err)
	require.NoError(t, c.Close())

	dc, err := c.Security().QRDBDEK()
	require.Error(t, err)
	assert.Nil(t, dc)
	assert.True(t, sdkerrors.IsUnavailable(err), "got %v", err)
}

// A qrdb client that fails to build surfaces its error from the accessor.
func TestSecurityQRDBDEK_PropagatesQRDBClientError(t *testing.T) {
	c, err := NewClient("localhost:8080", WithREST())
	require.NoError(t, err)
	cc := c.(*client)
	cc.opts.transportType = TransportType(999) // the gRPC path
	cc.qrdb.once.Do(func() {})
	cc.qrdb.err = assert.AnError

	dc, err := c.Security().QRDBDEK()
	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, dc)
}

// recordingDEKTransport is a go-qrdb transport whose DEK calls record the
// outgoing authorization metadata they were made with.
type recordingDEKTransport struct {
	qrdbtransport.Transport
	mu   sync.Mutex
	auth map[string][]string
}

func (*recordingDEKTransport) Connect(context.Context) error { return nil }
func (*recordingDEKTransport) Close() error                  { return nil }

func (r *recordingDEKTransport) record(ctx context.Context, method string) {
	md, _ := metadata.FromOutgoingContext(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.auth == nil {
		r.auth = map[string][]string{}
	}
	r.auth[method] = md.Get("authorization")
}

func (r *recordingDEKTransport) TenantDEKStatus(ctx context.Context, _ *qrdbtransport.TenantDEKRequest) (*qrdbtransport.TenantDEKStatusResponse, error) {
	r.record(ctx, "status")
	return &qrdbtransport.TenantDEKStatusResponse{}, nil
}

func (r *recordingDEKTransport) TenantDEKRotate(ctx context.Context, _ *qrdbtransport.TenantDEKRequest) (*qrdbtransport.TenantDEKStatusResponse, error) {
	r.record(ctx, "rotate")
	return &qrdbtransport.TenantDEKStatusResponse{}, nil
}

func (r *recordingDEKTransport) TenantDEKRetire(ctx context.Context, _ *qrdbtransport.TenantDEKRetireRequest) (*qrdbtransport.TenantDEKStatusResponse, error) {
	r.record(ctx, "retire")
	return &qrdbtransport.TenantDEKStatusResponse{}, nil
}

func (r *recordingDEKTransport) TenantDEKEncrypt(ctx context.Context, _ *qrdbtransport.TenantDEKEncryptRequest) (*qrdbtransport.TenantDEKEncryptResponse, error) {
	r.record(ctx, "encrypt")
	return &qrdbtransport.TenantDEKEncryptResponse{}, nil
}

func (r *recordingDEKTransport) TenantDEKDecrypt(ctx context.Context, _ *qrdbtransport.TenantDEKDecryptRequest) (*qrdbtransport.TenantDEKDecryptResponse, error) {
	r.record(ctx, "decrypt")
	return &qrdbtransport.TenantDEKDecryptResponse{}, nil
}

func (r *recordingDEKTransport) TenantDEKRewrap(ctx context.Context, _ *qrdbtransport.TenantDEKRewrapRequest) (*qrdbtransport.TenantDEKRewrapResponse, error) {
	r.record(ctx, "rewrap")
	return &qrdbtransport.TenantDEKRewrapResponse{}, nil
}

// callEveryDEKVerb calls each of the six DEK verbs once.
func callEveryDEKVerb(t *testing.T, dc QRDBDEKClient) {
	t.Helper()
	ctx := context.Background()
	_, err := dc.TenantDEKStatus(ctx, &QRDBTenantDEKRequest{})
	require.NoError(t, err)
	_, err = dc.TenantDEKRotate(ctx, &QRDBTenantDEKRequest{})
	require.NoError(t, err)
	_, err = dc.TenantDEKRetire(ctx, &QRDBTenantDEKRetireRequest{Version: 1})
	require.NoError(t, err)
	_, err = dc.TenantDEKEncrypt(ctx, &QRDBTenantDEKEncryptRequest{Plaintext: []byte("p")})
	require.NoError(t, err)
	_, err = dc.TenantDEKDecrypt(ctx, &QRDBTenantDEKDecryptRequest{Ciphertext: []byte("c")})
	require.NoError(t, err)
	_, err = dc.TenantDEKRewrap(ctx, &QRDBTenantDEKRewrapRequest{Ciphertext: []byte("c")})
	require.NoError(t, err)
}

// withRecordingQRDB points c's qrdb sub-client at a recording transport on
// the gRPC path.
func withRecordingQRDB(t *testing.T, c Client, token string) *recordingDEKTransport {
	t.Helper()
	rec := &recordingDEKTransport{}
	qc, err := qrdbsdk.NewClient(rec)
	require.NoError(t, err)
	cc := c.(*client)
	cc.opts.transportType = TransportType(999) // the gRPC path
	cc.opts.authToken = token
	cc.qrdb.once.Do(func() {})
	cc.qrdb.client = qc
	return rec
}

// Over gRPC and Unix every DEK verb carries the WithAuthToken bearer as
// authorization metadata.
func TestSecurityQRDBDEK_GRPCSendsBearerOnEveryVerb(t *testing.T) {
	c, err := NewClient("localhost:8080", WithREST())
	require.NoError(t, err)
	rec := withRecordingQRDB(t, c, "tok")

	dc, err := c.Security().QRDBDEK()
	require.NoError(t, err)
	callEveryDEKVerb(t, dc)

	for _, m := range []string{"status", "rotate", "retire", "encrypt", "decrypt", "rewrap"} {
		assert.Equal(t, []string{"Bearer tok"}, rec.auth[m], m)
	}
}

// Without a token the gRPC path returns go-qrdb's client unwrapped: no
// authorization metadata is invented.
func TestSecurityQRDBDEK_GRPCWithoutTokenSendsNoBearer(t *testing.T) {
	c, err := NewClient("localhost:8080", WithREST())
	require.NoError(t, err)
	rec := withRecordingQRDB(t, c, "")

	dc, err := c.Security().QRDBDEK()
	require.NoError(t, err)
	callEveryDEKVerb(t, dc)

	require.Len(t, rec.auth, 6)
	for m, v := range rec.auth {
		assert.Empty(t, v, m)
	}
}

// The embedded wrapper keeps a tenant the caller already bound under
// go-qrdb's own key.
func TestSecurityQRDBDEK_EmbeddedKeepsGoQRDBTenant(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV: stubKVService{}, Admin: stubAdminService{}, DEK: newQRDBDEKService(t),
	})
	dc, err := c.Security().QRDBDEK()
	require.NoError(t, err)

	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")
	st, err := dc.TenantDEKRotate(ctx, &QRDBTenantDEKRequest{})
	require.NoError(t, err)
	assert.Equal(t, "acme", st.TenantID)

	// The system tenant (no binding) cannot name acme.
	_, err = dc.TenantDEKStatus(context.Background(), &QRDBTenantDEKRequest{TenantID: "acme"})
	var cross *qrdbdek.CrossTenantError
	assert.True(t, errors.As(err, &cross), "got %v", err)
}
