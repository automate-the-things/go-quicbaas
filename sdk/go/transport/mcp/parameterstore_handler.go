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

// parameterstore_handler.go serves the ParameterStore client over the MCP
// tools the node derives from quicbaas.parameterstore.v1.ParameterStore's
// gRPC methods (derived_tools.go): each verb sends the generated request
// message and decodes the generated response into the client/parameterstore
// types the SDK client type-asserts on. Values travel as bytes, so a binary
// value round-trips.

// toolVerb, requestToolVerb and the result-field checks below serve the
// other handlers' hand-named tools.

package mcp

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"time"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	psclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/parameterstore"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// parameterStoreServiceName is the service name the ParameterStore client
// sends.
const parameterStoreServiceName = "quicbaas.ParameterStore"

// toolVerb binds one SDK method to the MCP tool that serves it: the tool
// name, the conversion of the SDK request into tool arguments, and the
// decoding of the tool's JSON object result into the SDK response type.
// A decode that returns an error value fails the request with that error.
type toolVerb struct {
	tool string
	args func(req interface{}) (map[string]interface{}, error)
	// check, when set, refuses a result missing a field decode cannot
	// default.
	check  func(op string, m map[string]interface{}) error
	decode func(m map[string]interface{}) interface{}
}

// requestToolVerb calls the verb's tool and decodes its result.
func (t *Transport) requestToolVerb(ctx context.Context, op string, verb toolVerb, req interface{}) (interface{}, error) {
	arguments, err := verb.args(req)
	if err != nil {
		return nil, err
	}
	result, err := t.callTool(ctx, verb.tool, arguments)
	if err != nil {
		return nil, err
	}
	m, err := asResultMap(result, op)
	if err != nil {
		return nil, err
	}
	if verb.check != nil {
		if err := verb.check(op, m); err != nil {
			return nil, err
		}
	}
	decoded := verb.decode(m)
	if err, ok := decoded.(error); ok {
		return nil, err
	}
	return decoded, nil
}

// requireResultFields returns a toolVerb check that refuses a result lacking
// one of the named fields, or carrying it empty or zero.
func requireResultFields(names ...string) func(op string, m map[string]interface{}) error {
	return func(op string, m map[string]interface{}) error {
		for _, name := range names {
			if isEmptyResultField(m[name]) {
				return errors.New(errors.CodeInternal, op, "tool result has no "+name)
			}
		}
		return nil
	}
}

// isEmptyResultField reports whether a decoded JSON result value is absent,
// null, an empty string or the number zero.
func isEmptyResultField(v interface{}) bool {
	switch value := v.(type) {
	case nil:
		return true
	case string:
		return value == ""
	case float64:
		return value == 0
	case int64:
		return value == 0
	case json.Number:
		number, err := value.Float64()
		return err != nil || number == 0
	default:
		return false
	}
}

// isMCPParameterStoreService reports whether the service name targets the
// parameter store.
func isMCPParameterStoreService(service string) bool {
	return strings.HasPrefix(service, parameterStoreServiceName) || service == "ParameterStore"
}

// parameterStoreRPC serves one ParameterStore method through client, a
// generated client over the method's derived MCP tool.
type parameterStoreRPC func(ctx context.Context, client pb.ParameterStoreClient, req interface{}) (interface{}, error)

// parameterStoreMethod is one ParameterStore method served over MCP: the
// full gRPC method its tool is derived from, and the call.
type parameterStoreMethod struct {
	fullMethod string
	call       parameterStoreRPC
}

// parameterStoreMethods is the closed set of ParameterStore methods served
// over MCP, each on the tool the node derives from its gRPC method.
var parameterStoreMethods = map[string]parameterStoreMethod{
	"GetParameter":     {pb.ParameterStore_GetParameter_FullMethodName, getParameterRPC},
	"SetParameter":     {pb.ParameterStore_SetParameter_FullMethodName, setParameterRPC},
	"DeleteParameter":  {pb.ParameterStore_DeleteParameter_FullMethodName, deleteParameterRPC},
	"ListParameters":   {pb.ParameterStore_ListParameters_FullMethodName, listParametersRPC},
	"SearchByTags":     {pb.ParameterStore_SearchByTags_FullMethodName, searchByTagsRPC},
	"GetParameters":    {pb.ParameterStore_GetParameters_FullMethodName, getParametersRPC},
	"SetParameters":    {pb.ParameterStore_SetParameters_FullMethodName, setParametersRPC},
	"DeleteParameters": {pb.ParameterStore_DeleteParameters_FullMethodName, deleteParametersRPC},
}

// requestParameterStore serves method over its derived tool.
func (t *Transport) requestParameterStore(ctx context.Context, method string, req interface{}) (interface{}, error) {
	m, ok := parameterStoreMethods[method]
	if !ok {
		return nil, newParameterStoreUnsupportedError(method)
	}
	return m.call(ctx, pb.NewParameterStoreClient(t.derivedConn()), req)
}

// newParameterStoreUnsupportedError reports a ParameterStore method the MCP
// tool set does not serve.
func newParameterStoreUnsupportedError(method string) error {
	return errors.NewUnimplemented("mcp.parameterstore."+method,
		"method not exposed by the ParameterStore MCP tool set")
}

// parameterStoreRequest asserts the SDK request type for method.
func parameterStoreRequest[T any](method string, req interface{}) (*T, error) {
	r, ok := req.(*T)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("mcp.parameterstore."+method,
			"invalid request type for "+method)
	}
	return r, nil
}

// putJSONStringArg sets key to the JSON encoding of v, as the string-typed
// tool schema requires.
func putJSONStringArg(args map[string]interface{}, op, key string, v interface{}) error {
	encoded, err := json.Marshal(v)
	if err != nil {
		return errors.NewInternal(op,
			"failed to encode "+key+": "+err.Error())
	}
	args[key] = string(encoded)
	return nil
}

// parameterWireTypes maps the SDK value type to the wire enum; an empty or
// unknown type is sent as STRING, the server's default.
var parameterWireTypes = map[string]pb.ParameterType{
	"string": pb.ParameterType_PARAMETER_TYPE_STRING,
	"number": pb.ParameterType_PARAMETER_TYPE_NUMBER,
	"json":   pb.ParameterType_PARAMETER_TYPE_JSON,
	"binary": pb.ParameterType_PARAMETER_TYPE_BINARY,
}

// parameterWireType returns the wire enum of the SDK value type t.
func parameterWireType(t string) pb.ParameterType {
	if wire, ok := parameterWireTypes[t]; ok {
		return wire
	}
	return pb.ParameterType_PARAMETER_TYPE_STRING
}

// parameterSDKType returns the SDK value type of a wire enum; an unspecified
// type reads as "string", as it does on the server.
func parameterSDKType(wire pb.ParameterType) string {
	for name, w := range parameterWireTypes {
		if w == wire {
			return name
		}
	}
	return "string"
}

// parameterNanos reads Unix nanoseconds as a time, 0 as the zero time.
func parameterNanos(nanos int64) time.Time {
	if nanos == 0 {
		return time.Time{}
	}
	return time.Unix(0, nanos)
}

// parameterValue converts a wire parameter to the SDK's.
func parameterValue(p *pb.Parameter) *psclient.ParameterValue {
	if p == nil {
		return nil
	}
	out := &psclient.ParameterValue{
		Path: p.GetPath(), Value: p.GetValue(), Type: parameterSDKType(p.GetType()), Description: p.GetDescription(),
		Tags: p.GetTags(), IsEncrypted: p.GetEncrypted(), KMSKeyID: p.GetKmsKeyId(), AuditEnabled: p.GetAuditEnabled(),
		CreatedAt: parameterNanos(p.GetCreatedAt()), UpdatedAt: parameterNanos(p.GetUpdatedAt()),
		CreatedBy: p.GetCreatedBy(), UpdatedBy: p.GetUpdatedBy(),
	}
	if p.GetExpiresAt() != 0 {
		expires := time.Unix(0, p.GetExpiresAt())
		out.ExpiresAt = &expires
	}
	return out
}

// parameterValues converts wire parameters to the SDK's.
func parameterValues(params []*pb.Parameter) []*psclient.ParameterValue {
	out := make([]*psclient.ParameterValue, 0, len(params))
	for _, p := range params {
		out = append(out, parameterValue(p))
	}
	return out
}

// parameterPageLimit narrows the SDK page limit to the wire's int32,
// refusing one the wire cannot carry rather than truncating it.
func parameterPageLimit(op string, limit int) (int32, error) {
	if limit < 0 || limit > math.MaxInt32 {
		return 0, errors.NewInvalidInput(op, "limit is out of range")
	}
	return int32(limit), nil
}

func getParameterRPC(ctx context.Context, client pb.ParameterStoreClient, req interface{}) (interface{}, error) {
	r, err := parameterStoreRequest[psclient.GetParameterRequest]("GetParameter", req)
	if err != nil {
		return nil, err
	}
	resp, err := client.GetParameter(ctx, &pb.GetParameterRequest{Path: r.Path, WithDecryption: r.WithDecryption})
	if err != nil {
		return nil, err
	}
	return &psclient.GetParameterResponse{Parameter: parameterValue(resp.GetParameter()), Timestamp: parameterNanos(resp.GetTimestamp())}, nil
}

func setParameterRPC(ctx context.Context, client pb.ParameterStoreClient, req interface{}) (interface{}, error) {
	r, err := parameterStoreRequest[psclient.SetParameterRequest]("SetParameter", req)
	if err != nil {
		return nil, err
	}
	resp, err := client.SetParameter(ctx, &pb.SetParameterRequest{
		Path: r.Path, Value: r.Value, Type: parameterWireType(r.Type), Description: r.Description, KmsKeyId: r.KMSKeyID,
		Tags: r.Tags, TtlSeconds: r.TTLSeconds, AuditEnabled: r.AuditEnabled, Overwrite: r.Overwrite,
	})
	if err != nil {
		return nil, err
	}
	return &psclient.SetParameterResponse{Path: resp.GetPath(), Created: resp.GetCreated(), Timestamp: parameterNanos(resp.GetTimestamp())}, nil
}

func deleteParameterRPC(ctx context.Context, client pb.ParameterStoreClient, req interface{}) (interface{}, error) {
	r, err := parameterStoreRequest[psclient.DeleteParameterRequest]("DeleteParameter", req)
	if err != nil {
		return nil, err
	}
	resp, err := client.DeleteParameter(ctx, &pb.DeleteParameterRequest{Path: r.Path})
	if err != nil {
		return nil, err
	}
	return &psclient.DeleteParameterResponse{Path: resp.GetPath(), Deleted: resp.GetDeleted(), Timestamp: parameterNanos(resp.GetTimestamp())}, nil
}

func listParametersRPC(ctx context.Context, client pb.ParameterStoreClient, req interface{}) (interface{}, error) {
	r, err := parameterStoreRequest[psclient.ListParametersRequest]("ListParameters", req)
	if err != nil {
		return nil, err
	}
	limit, err := parameterPageLimit("mcp.parameterstore.ListParameters", r.Limit)
	if err != nil {
		return nil, err
	}
	resp, err := client.ListParameters(ctx, &pb.ListParametersRequest{
		Prefix: r.Prefix, Recursive: r.Recursive, WithDecryption: r.WithDecryption, WithValues: r.WithValues,
		Limit: limit, Cursor: r.Cursor,
	})
	if err != nil {
		return nil, err
	}
	return &psclient.ListParametersResponse{
		Parameters: parameterValues(resp.GetParameters()), NextCursor: resp.GetNextCursor(), HasMore: resp.GetHasMore(),
		TotalCount: resp.GetTotalCount(), Timestamp: parameterNanos(resp.GetTimestamp()),
	}, nil
}

func searchByTagsRPC(ctx context.Context, client pb.ParameterStoreClient, req interface{}) (interface{}, error) {
	r, err := parameterStoreRequest[psclient.SearchByTagsRequest]("SearchByTags", req)
	if err != nil {
		return nil, err
	}
	limit, err := parameterPageLimit("mcp.parameterstore.SearchByTags", r.Limit)
	if err != nil {
		return nil, err
	}
	resp, err := client.SearchByTags(ctx, &pb.SearchByTagsRequest{
		Tags: r.Tags, Prefix: r.Prefix, WithValues: r.WithValues, WithDecryption: r.WithDecryption,
		Limit: limit, Cursor: r.Cursor,
	})
	if err != nil {
		return nil, err
	}
	return &psclient.SearchByTagsResponse{
		Parameters: parameterValues(resp.GetParameters()), NextCursor: resp.GetNextCursor(), HasMore: resp.GetHasMore(),
		Timestamp: parameterNanos(resp.GetTimestamp()),
	}, nil
}

func getParametersRPC(ctx context.Context, client pb.ParameterStoreClient, req interface{}) (interface{}, error) {
	r, err := parameterStoreRequest[psclient.GetParametersRequest]("GetParameters", req)
	if err != nil {
		return nil, err
	}
	resp, err := client.GetParameters(ctx, &pb.GetParametersRequest{Paths: r.Paths, WithDecryption: r.WithDecryption})
	if err != nil {
		return nil, err
	}
	return &psclient.GetParametersResponse{
		Parameters: parameterValues(resp.GetParameters()), Errors: resp.GetErrors(), Timestamp: parameterNanos(resp.GetTimestamp()),
	}, nil
}

func setParametersRPC(ctx context.Context, client pb.ParameterStoreClient, req interface{}) (interface{}, error) {
	r, err := parameterStoreRequest[psclient.SetParametersRequest]("SetParameters", req)
	if err != nil {
		return nil, err
	}
	items := make([]*pb.SetParameterItem, 0, len(r.Parameters))
	for _, p := range r.Parameters {
		if p == nil {
			return nil, errors.NewInvalidInput("mcp.parameterstore.SetParameters", "parameter is required")
		}
		items = append(items, &pb.SetParameterItem{
			Path: p.Path, Value: p.Value, Type: parameterWireType(p.Type), Description: p.Description, KmsKeyId: p.KMSKeyID,
			Tags: p.Tags, TtlSeconds: p.TTLSeconds, AuditEnabled: p.AuditEnabled, Overwrite: p.Overwrite,
		})
	}
	resp, err := client.SetParameters(ctx, &pb.SetParametersRequest{Parameters: items})
	if err != nil {
		return nil, err
	}
	results := make([]*psclient.SetParameterResult, 0, len(resp.GetResults()))
	for _, res := range resp.GetResults() {
		results = append(results, &psclient.SetParameterResult{Path: res.GetPath(), Created: res.GetCreated(), Success: res.GetSuccess(), Error: res.GetError()})
	}
	return &psclient.SetParametersResponse{Results: results, Timestamp: parameterNanos(resp.GetTimestamp())}, nil
}

func deleteParametersRPC(ctx context.Context, client pb.ParameterStoreClient, req interface{}) (interface{}, error) {
	r, err := parameterStoreRequest[psclient.DeleteParametersRequest]("DeleteParameters", req)
	if err != nil {
		return nil, err
	}
	resp, err := client.DeleteParameters(ctx, &pb.DeleteParametersRequest{Paths: r.Paths})
	if err != nil {
		return nil, err
	}
	results := make([]*psclient.DeleteParameterResult, 0, len(resp.GetResults()))
	for _, res := range resp.GetResults() {
		results = append(results, &psclient.DeleteParameterResult{Path: res.GetPath(), Deleted: res.GetDeleted(), Error: res.GetError()})
	}
	return &psclient.DeleteParametersResponse{
		Results: results, DeletedCount: int(resp.GetDeletedCount()), Timestamp: parameterNanos(resp.GetTimestamp()),
	}, nil
}
