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

package quicbaas

import (
	"net/http"
	"sync/atomic"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// ImagesClient is the OCI image registry client (sdk/go/client/images).
type ImagesClient = images.Client

// ComputeService is the compute surface of a QuicBaaS node. Today it is the
// OCI image registry served at /v2/ on the node's REST listener; it grows
// with the service plane.
type ComputeService interface {
	// Images returns the client for the node's OCI registry. The client is
	// built once per SDK client and sends every registry request over the
	// client's own transport: gRPC and Unix through
	// OCIRegistryService.Exchange, REST and QUIC as the /v2 request itself.
	// It therefore presents the same TLS identity as every other call and
	// keeps any registry session across calls. An embedded or MCP client has
	// no registry path, and Images returns an InvalidInput error. After
	// Client.Close, Images and every request of a client obtained before it
	// return an error.
	Images() (*ImagesClient, error)

	// Services returns the service plane client: the signed services the
	// node runs for the caller's tenant (#1687).
	Services() ServicesClient
}

type computeService struct{ c *client }

// Compute returns the compute service: the OCI image registry and the
// service plane.
func (c *client) Compute() ComputeService { return &computeService{c: c} }

// Images returns the SDK client's OCI registry client.
func (s *computeService) Images() (*ImagesClient, error) { return s.c.images() }

// images builds the OCI registry client once and returns the stored pair.
func (c *client) images() (*ImagesClient, error) {
	c.imagesOnce.Do(func() {
		if !imagesSupported(c.transport, c.opts) {
			c.imagesErr = sdkerrors.NewInvalidInput("Compute.Images",
				"the OCI registry is not reachable over an embedded or MCP transport")
			return
		}
		// No http.Client.Timeout: blob pulls are bounded by the caller's
		// context.
		hc := &http.Client{Transport: closedGuardTransport{
			next:   images.NewExchangeRoundTripper(c.transport),
			closed: &c.imagesClosed,
		}}
		ic, err := images.NewClient(images.ExchangeBaseURL, images.WithHTTPClient(hc))
		if err != nil {
			c.imagesErr = err
			return
		}
		c.imagesClient = ic
	})
	if c.imagesClosed.Load() {
		return nil, errImagesClientClosed()
	}
	return c.imagesClient, c.imagesErr
}

// closedGuardTransport fails every request once closed is set, so an
// *ImagesClient obtained before Client.Close sends nothing more.
type closedGuardTransport struct {
	next   http.RoundTripper
	closed *atomic.Bool
}

// RoundTrip implements http.RoundTripper.
func (g closedGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if g.closed.Load() {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, errImagesClientClosed()
	}
	return g.next.RoundTrip(req)
}

// errImagesClientClosed is the error Images returns after Client.Close.
func errImagesClientClosed() error {
	return sdkerrors.NewConnection("Compute.Images", "client is closed")
}

// imagesSupported reports whether the client's transport carries the OCI
// registry exchange. The embedded and MCP transports have no registry path.
func imagesSupported(t transport.Transport, opts *clientOptions) bool {
	if opts != nil && (opts.transportType == TransportEmbedded || opts.transportType == TransportMCP) {
		return false
	}
	switch t.(type) {
	case nil, *embedded.Transport, *mcp.Transport:
		return false
	}
	return true
}
