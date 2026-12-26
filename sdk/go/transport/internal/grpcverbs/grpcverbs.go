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

// Package grpcverbs hands the gRPC transport's per-service request
// conversions to another transport that calls the same gRPC methods over a
// connection of its own. The MCP transport serves a module service on the
// tools the node derives from its unary gRPC methods; it builds a client
// connection whose unary calls are those tools and serves the SDK request
// through the gRPC transport's conversions, so both transports send the same
// request messages and read the same responses.
//
// The gRPC transport registers its dispatcher when its package is
// initialised; a transport that serves through it imports that package.
package grpcverbs

import (
	"context"
	"sync/atomic"

	"google.golang.org/grpc"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// Dispatcher serves one SDK request (service, method, request struct) on
// conn and returns the SDK response.
type Dispatcher func(ctx context.Context, conn *grpc.ClientConn, service, method string, req interface{}) (interface{}, error)

// dispatcher is the registered Dispatcher.
var dispatcher atomic.Pointer[Dispatcher]

// Register sets the Dispatcher Serve calls.
func Register(d Dispatcher) {
	dispatcher.Store(&d)
}

// Serve serves one SDK request on conn through the registered Dispatcher.
func Serve(ctx context.Context, conn *grpc.ClientConn, service, method string, req interface{}) (interface{}, error) {
	d := dispatcher.Load()
	if d == nil {
		return nil, errors.NewInternal("grpcverbs."+method, "no gRPC request dispatcher is registered")
	}
	return (*d)(ctx, conn, service, method, req)
}
