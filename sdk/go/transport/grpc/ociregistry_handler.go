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
	"fmt"
	"net/http"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
)

// handleOCIRegistryRequest sends an images.ExchangeRequest to the node's
// OCIRegistryService.Exchange on the existing connection.
// ociExchangeMaxMsgSize lets one Exchange message carry a body of
// images.ExchangeMaxBody plus its headers and protobuf framing; gRPC's
// default 4 MiB receive limit would refuse a download the exchange allows.
const ociExchangeMaxMsgSize = images.ExchangeMaxBody + 1<<20

func handleOCIRegistryRequest(ctx context.Context, conn *grpc.ClientConn, method string, req interface{}) (interface{}, error) {
	if method != images.ExchangeMethod {
		return nil, fmt.Errorf("unsupported OCI registry method: %s", method)
	}
	r, ok := req.(*images.ExchangeRequest)
	if !ok || r == nil {
		return nil, fmt.Errorf("OCI registry exchange: unexpected request %T", req)
	}
	in := &pb.OCIRegistryExchangeRequest{
		Method:   r.Method,
		Path:     r.Path,
		RawQuery: r.RawQuery,
		Body:     r.Body,
	}
	for name, values := range r.Header {
		in.Headers = append(in.Headers, &pb.OCIRegistryHeader{Name: name, Values: values})
	}
	out, err := pb.NewOCIRegistryServiceClient(conn).Exchange(ctx, in,
		grpc.MaxCallRecvMsgSize(ociExchangeMaxMsgSize),
		grpc.MaxCallSendMsgSize(ociExchangeMaxMsgSize))
	if err != nil {
		return nil, err
	}
	resp := &images.ExchangeResponse{Status: int(out.GetStatus()), Header: http.Header{}, Body: out.GetBody()}
	for _, h := range out.GetHeaders() {
		for _, v := range h.GetValues() {
			resp.Header.Add(h.GetName(), v)
		}
	}
	return resp, nil
}
