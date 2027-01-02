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

// derived_tools.go calls the MCP tools the node derives from the module's
// unary gRPC methods. go-qrdb registers one tool per method, named after the
// full method ("/quicbaas.parameterstore.v1.ParameterStore/GetParameter" is
// quicbaas_parameterstore_v1_ParameterStore_GetParameter), takes the request
// message's protojson form as the tool's arguments and answers the response
// message's protojson form as the tool's text result. derivedConn carries a
// generated gRPC client over those tools, so a verb moved onto them builds
// and reads the same messages the gRPC transport does.

package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// derivedToolName is the MCP tool name go-qrdb derives from a full gRPC
// method name: the leading "/" dropped and every "/" and "." mapped to "_".
func derivedToolName(fullMethod string) string {
	return strings.NewReplacer("/", "_", ".", "_").Replace(strings.TrimPrefix(fullMethod, "/"))
}

// derivedConn is a grpc.ClientConnInterface whose unary calls are the
// derived MCP tools of t. It offers no streams: go-qrdb derives no tool from
// a streaming method.
type derivedConn struct {
	t *Transport
}

// derivedConn returns the connection the derived-tool verbs call through.
func (t *Transport) derivedConn() derivedConn {
	return derivedConn{t: t}
}

// Invoke calls the derived tool of method with args' protojson form and
// decodes the tool's protojson result into reply.
func (c derivedConn) Invoke(ctx context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	op := "mcp." + derivedToolName(method)
	in, ok := args.(proto.Message)
	if !ok {
		return errors.NewInternal(op, "request is not a protobuf message")
	}
	out, ok := reply.(proto.Message)
	if !ok {
		return errors.NewInternal(op, "response is not a protobuf message")
	}
	body, err := protojson.Marshal(in)
	if err != nil {
		return errors.NewInvalidInput(op, "encode request: "+err.Error())
	}
	arguments := map[string]interface{}{}
	if err := json.Unmarshal(body, &arguments); err != nil {
		return errors.NewInternal(op, "encode request: "+err.Error())
	}
	text, err := c.t.callQRDBTool(ctx, derivedToolName(method), arguments)
	if err != nil {
		return err
	}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(text), out); err != nil {
		return errors.NewInternal(op, "decode tool result: "+err.Error())
	}
	return nil
}

// NewStream refuses: no MCP tool is derived from a streaming method.
func (c derivedConn) NewStream(_ context.Context, _ *grpc.StreamDesc, method string, _ ...grpc.CallOption) (grpc.ClientStream, error) {
	return nil, errors.NewUnimplemented("mcp."+derivedToolName(method), "streaming methods have no MCP tool")
}
