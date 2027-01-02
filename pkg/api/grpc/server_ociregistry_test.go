package grpc_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry/distribution"
)

// ociTestTenant is the workload's tenant: its first subject OU and the trust
// domain of its SPIFFE ID.
const ociTestTenant = "t1"

const ociTestSPIFFE = "spiffe://" + ociTestTenant + "/svc/oci"

// ociWorkloadIdentity is the registry's IdentityFunc pinned to the test
// trust domain.
func ociWorkloadIdentity(t *testing.T) distribution.IdentityFunc {
	t.Helper()
	identity, err := distribution.VerifiedWorkloadIdentity("example.test")
	require.NoError(t, err)
	return identity
}

// ociPeerContext returns a context whose gRPC peer presented a verified
// chain with a SPIFFE leaf, or no TLS state at all when verified is false.
func ociPeerContext(t *testing.T, verified bool) context.Context {
	t.Helper()
	p := &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4242}}
	if verified {
		u, err := url.Parse(ociTestSPIFFE)
		require.NoError(t, err)
		leaf := &x509.Certificate{Subject: pkix.Name{OrganizationalUnit: []string{ociTestTenant}}, URIs: []*url.URL{u}}
		p.AuthInfo = credentials.TLSInfo{State: tls.ConnectionState{
			HandshakeComplete: true,
			PeerCertificates:  []*x509.Certificate{leaf},
			VerifiedChains:    [][]*x509.Certificate{{leaf}},
		}}
	}
	return peer.NewContext(context.Background(), p)
}

func ociErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(body, &env), string(body))
	require.Len(t, env.Errors, 1)
	return env.Errors[0].Code
}

func TestOCIRegistryExchange_UnavailableWithoutHandler(t *testing.T) {
	srv := grpcapi.NewOCIRegistryServer(func() http.Handler { return nil })
	resp, err := srv.Exchange(ociPeerContext(t, true), &pb.OCIRegistryExchangeRequest{Method: http.MethodGet, Path: "/v2/"})
	require.NoError(t, err)
	require.Equal(t, int32(http.StatusServiceUnavailable), resp.GetStatus())
	require.Equal(t, "UNAVAILABLE", ociErrorCode(t, resp.GetBody()))

	nilFunc := grpcapi.NewOCIRegistryServer(nil)
	resp, err = nilFunc.Exchange(ociPeerContext(t, true), &pb.OCIRegistryExchangeRequest{Method: http.MethodGet, Path: "/v2/"})
	require.NoError(t, err)
	require.Equal(t, int32(http.StatusServiceUnavailable), resp.GetStatus())
}

func TestOCIRegistryExchange_ForwardsToHandler(t *testing.T) {
	var seen *http.Request
	var seenBody []byte
	stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r
		b, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		seenBody = b
		w.Header().Add("Docker-Content-Digest", "sha256:abc")
		w.Header().Add("X-Multi", "a")
		w.Header().Add("X-Multi", "b")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("created"))
	})
	srv := grpcapi.NewOCIRegistryServer(func() http.Handler { return stub })

	resp, err := srv.Exchange(ociPeerContext(t, true), &pb.OCIRegistryExchangeRequest{
		Method:   http.MethodPut,
		Path:     "/v2/team/app/blobs/uploads/u1",
		RawQuery: "digest=sha256%3Aabc",
		Headers:  []*pb.OCIRegistryHeader{{Name: "Content-Type", Values: []string{"application/octet-stream"}}},
		Body:     []byte("layer-bytes"),
	})
	require.NoError(t, err)

	require.NotNil(t, seen)
	require.Equal(t, http.MethodPut, seen.Method)
	require.Equal(t, "/v2/team/app/blobs/uploads/u1", seen.URL.Path)
	require.Equal(t, "digest=sha256%3Aabc", seen.URL.RawQuery)
	require.Equal(t, "sha256:abc", seen.URL.Query().Get("digest"))
	require.Equal(t, "application/octet-stream", seen.Header.Get("Content-Type"))
	require.Equal(t, []byte("layer-bytes"), seenBody)
	require.Equal(t, int64(len("layer-bytes")), seen.ContentLength)
	require.NotNil(t, seen.TLS)
	id, ok := ociWorkloadIdentity(t)(seen)
	require.True(t, ok)
	require.Equal(t, ociTestSPIFFE, id)
	require.Equal(t, "127.0.0.1:4242", seen.RemoteAddr)

	require.Equal(t, int32(http.StatusCreated), resp.GetStatus())
	require.Equal(t, []byte("created"), resp.GetBody())
	got := map[string][]string{}
	for _, h := range resp.GetHeaders() {
		got[h.GetName()] = h.GetValues()
	}
	require.Equal(t, []string{"sha256:abc"}, got["Docker-Content-Digest"])
	require.Equal(t, []string{"a", "b"}, got["X-Multi"])
}

func TestOCIRegistryExchange_RefusesNonV2Path(t *testing.T) {
	called := false
	srv := grpcapi.NewOCIRegistryServer(func() http.Handler {
		return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })
	})
	for _, p := range []string{"/v1/x", "/v2x", "/v2/../admin", ""} {
		_, err := srv.Exchange(ociPeerContext(t, true), &pb.OCIRegistryExchangeRequest{Method: http.MethodGet, Path: p})
		require.Equal(t, codes.InvalidArgument, status.Code(err), "path %q: %v", p, err)
	}
	require.False(t, called, "the handler must never see a non-/v2 path")
}

func TestOCIRegistryExchange_OversizeBody(t *testing.T) {
	called := false
	srv := grpcapi.NewOCIRegistryServer(func() http.Handler {
		return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })
	})
	_, err := srv.Exchange(ociPeerContext(t, true), &pb.OCIRegistryExchangeRequest{
		Method: http.MethodPut, Path: "/v2/r/blobs/uploads/x", Body: make([]byte, grpcapi.OCIRegistryExchangeMaxBody+1),
	})
	require.Equal(t, codes.ResourceExhausted, status.Code(err), "%v", err)
	require.False(t, called)

	big := grpcapi.NewOCIRegistryServer(func() http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", grpcapi.OCIRegistryExchangeMaxBody)))
			_, _ = w.Write([]byte("y"))
		})
	})
	_, err = big.Exchange(ociPeerContext(t, true), &pb.OCIRegistryExchangeRequest{Method: http.MethodGet, Path: "/v2/r/blobs/sha256:x"})
	require.Equal(t, codes.ResourceExhausted, status.Code(err), "%v", err)
}

// The gate test's collaborators are never reached: the identity gate
// refuses the request first. Each embeds its interface so a call would
// panic, which would fail the test.
type ociGateBackend struct{ distribution.OCIDistBackend }
type ociGateAttestor struct{ ociregistry.Attestor }
type ociGatePolicy struct{ ociregistry.PolicyEngine }
type ociGateStore struct{ ociregistry.QuicBaaSClient }

func TestOCIRegistryExchange_GatesStillApply(t *testing.T) {
	auth, err := ociregistry.NewRegistryAuthHandler(ociGateAttestor{}, ociGatePolicy{}, ociGateStore{})
	require.NoError(t, err)
	h, err := distribution.NewRegistryHandler(distribution.RegistryHandlerConfig{
		Backend:     ociGateBackend{},
		Identity:    ociWorkloadIdentity(t),
		Auth:        auth,
		Attestation: &ociregistry.RegistryAttestationConfig{RequireAttestation: false},
	})
	require.NoError(t, err)
	srv := grpcapi.NewOCIRegistryServer(func() http.Handler { return h })

	resp, err := srv.Exchange(ociPeerContext(t, false), &pb.OCIRegistryExchangeRequest{Method: http.MethodGet, Path: "/v2/_catalog"})
	require.NoError(t, err)
	require.Equal(t, int32(http.StatusUnauthorized), resp.GetStatus(), string(resp.GetBody()))
	require.Equal(t, "UNAUTHORIZED", ociErrorCode(t, resp.GetBody()))
}
