package grpc

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"path"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// OCIRegistryExchangeMaxBody bounds the request and response bodies of one
// Exchange at 9 MiB, below the 10 MB gRPC message cap the server and client
// both set, so the body plus its headers always fit in one message. Larger
// blobs go up in chunked uploads (PATCH), each within this bound.
const OCIRegistryExchangeMaxBody = 9 << 20

// ociRegistryUnavailableBody is the OCI error envelope a node without the
// registry answers with; it is the body the /v2 REST routes write.
const ociRegistryUnavailableBody = `{"errors":[{"code":"UNAVAILABLE","message":"the OCI registry is not running on this node"}]}`

// ociRegistryServer carries /v2 distribution exchanges into the node's
// registry handler. The handler runs its own identity and attestation
// gates, policy and limits; this server only sets the request's TLS state
// from the gRPC peer's verified TLS state, never from metadata.
type ociRegistryServer struct {
	pb.UnimplementedOCIRegistryServiceServer
	handler func() http.Handler
}

// NewOCIRegistryServer returns the OCIRegistryService server. handler is
// resolved on every call; a nil function or a nil handler answers 503 with
// the OCI UNAVAILABLE body, as the /v2 REST routes do.
func NewOCIRegistryServer(handler func() http.Handler) pb.OCIRegistryServiceServer {
	return &ociRegistryServer{handler: handler}
}

// Exchange serves one /v2 request.
func (s *ociRegistryServer) Exchange(ctx context.Context, req *pb.OCIRegistryExchangeRequest) (*pb.OCIRegistryExchangeResponse, error) {
	cleaned, ok := cleanOCIRegistryPath(req.GetPath())
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "the path must be /v2 or lie under /v2/")
	}
	if len(req.GetBody()) > OCIRegistryExchangeMaxBody {
		return nil, status.Errorf(codes.ResourceExhausted, "the request body exceeds %d bytes", OCIRegistryExchangeMaxBody)
	}
	method := req.GetMethod()
	if method == "" {
		method = http.MethodGet
	}

	var handler http.Handler
	if s.handler != nil {
		handler = s.handler()
	}
	rec := newOCIExchangeRecorder()
	if handler == nil {
		rec.Header().Set("Content-Type", "application/json")
		rec.WriteHeader(http.StatusServiceUnavailable)
		_, _ = rec.Write([]byte(ociRegistryUnavailableBody))
		return rec.response()
	}

	r, err := http.NewRequestWithContext(ctx, method, cleaned, bytes.NewReader(req.GetBody()))
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid registry request: "+err.Error())
	}
	r.URL = &url.URL{Path: cleaned, RawQuery: req.GetRawQuery()}
	r.RequestURI = r.URL.RequestURI()
	for _, h := range req.GetHeaders() {
		for _, v := range h.GetValues() {
			r.Header.Add(h.GetName(), v)
		}
	}
	r.ContentLength = int64(len(req.GetBody()))
	if p, ok := peer.FromContext(ctx); ok {
		if p.Addr != nil {
			r.RemoteAddr = p.Addr.String()
		}
		if info, ok := p.AuthInfo.(credentials.TLSInfo); ok {
			state := info.State
			r.TLS = &state
		}
	}

	handler.ServeHTTP(rec, r)
	return rec.response()
}

// cleanOCIRegistryPath cleans p and accepts it only when the result is
// exactly /v2 or lies under /v2/. A trailing slash is kept, since /v2/ is
// the distribution API's version check.
func cleanOCIRegistryPath(p string) (string, bool) {
	if p == "" || !strings.HasPrefix(p, "/") {
		return "", false
	}
	cleaned := path.Clean(p)
	if cleaned != "/v2" && !strings.HasPrefix(cleaned, "/v2/") {
		return "", false
	}
	if strings.HasSuffix(p, "/") && !strings.HasSuffix(cleaned, "/") {
		cleaned += "/"
	}
	return cleaned, true
}

// ociExchangeRecorder is a bounded http.ResponseWriter: it keeps the
// status, headers and at most OCIRegistryExchangeMaxBody body bytes.
type ociExchangeRecorder struct {
	header   http.Header
	status   int
	body     bytes.Buffer
	overflow bool
}

func newOCIExchangeRecorder() *ociExchangeRecorder {
	return &ociExchangeRecorder{header: http.Header{}}
}

func (w *ociExchangeRecorder) Header() http.Header { return w.header }

func (w *ociExchangeRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *ociExchangeRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.overflow || w.body.Len()+len(b) > OCIRegistryExchangeMaxBody {
		w.overflow = true
		return 0, status.Errorf(codes.ResourceExhausted, "the response body exceeds %d bytes", OCIRegistryExchangeMaxBody)
	}
	return w.body.Write(b)
}

func (w *ociExchangeRecorder) response() (*pb.OCIRegistryExchangeResponse, error) {
	if w.overflow {
		return nil, status.Errorf(codes.ResourceExhausted, "the response body exceeds %d bytes", OCIRegistryExchangeMaxBody)
	}
	code := w.status
	if code == 0 {
		code = http.StatusOK
	}
	resp := &pb.OCIRegistryExchangeResponse{Status: int32(code), Body: w.body.Bytes()}
	for name, values := range w.header {
		resp.Headers = append(resp.Headers, &pb.OCIRegistryHeader{Name: name, Values: values})
	}
	return resp, nil
}
