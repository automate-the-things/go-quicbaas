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

package grpc

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"time"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	apigrpc "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	secretsclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// secretsServicePrefix is the gRPC-style service identifier the SDK secrets
// client routes through. The server exposes it as the SecretsManagement proto
// service.
const secretsServicePrefix = "quicbaas.Secrets"

// isSecretsService reports whether svc targets the quicbaas.Secrets surface.
// The secrets SDK client sends plain Go structs that do not implement
// proto.Message, so they must be converted to the generated SecretsManagement
// proto types before calling gRPC.
func isSecretsService(svc string) bool {
	return strings.HasPrefix(svc, secretsServicePrefix)
}

// secretsHandler converts between the SDK secrets client structs and the
// generated SecretsManagement proto types. It delegates the struct<->protobuf
// conversion and RPC to the pkg/api/grpc Client, which wraps the transport's
// existing connection via NewClientWithConn so no second connection is dialed
// and no conversion logic is forked.
type secretsHandler struct {
	conn   *grpc.ClientConn
	client *apigrpc.Client
}

// newSecretsHandler creates a new secrets handler bound to conn.
func newSecretsHandler(conn *grpc.ClientConn) (*secretsHandler, error) {
	client, err := apigrpc.NewClientWithConn(conn)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "grpc.newSecretsHandler",
			"failed to wrap connection")
	}
	return &secretsHandler{conn: conn, client: client}, nil
}

// secretsHandlerFunc handles a single secrets method.
type secretsHandlerFunc func(h *secretsHandler, ctx context.Context, req interface{}) (interface{}, error)

// secretsHandlerMap maps method names to handler functions for O(1) dispatch.
// Every SecretsClient verb has an entry (pinned by
// TestSecretsHandler_ServesEverySecretsClientMethod); an unknown verb returns
// a clear unimplemented error rather than falling through to the untyped
// conn.Invoke path.
var secretsHandlerMap = map[string]secretsHandlerFunc{
	"Store":             (*secretsHandler).handleStore,
	"Ensure":            (*secretsHandler).handleEnsure,
	"Get":               (*secretsHandler).handleGet,
	"GetData":           (*secretsHandler).handleGetData,
	"List":              (*secretsHandler).handleList,
	"Delete":            (*secretsHandler).handleDelete,
	"ListVersions":      (*secretsHandler).handleListVersions,
	"Rotate":            (*secretsHandler).handleRotate,
	"Rollback":          (*secretsHandler).handleRollback,
	"UpdateStatus":      (*secretsHandler).handleUpdateStatus,
	"GetVersion":        (*secretsHandler).handleGetVersion,
	"SetRotationPolicy": (*secretsHandler).handleSetRotationPolicy,
	"GetRotationPolicy": (*secretsHandler).handleGetRotationPolicy,
}

// handleRequest routes a secrets request to the appropriate handler based on
// the method name.
func (h *secretsHandler) handleRequest(ctx context.Context, _ string, method string, req interface{}) (interface{}, error) {
	handler, ok := secretsHandlerMap[method]
	if !ok {
		return nil, errors.NewUnimplemented("secretsHandler.handleRequest",
			"unknown secrets method: "+method)
	}
	return handler(h, ctx, req)
}

// handleStore stores a secret. The SDK request carries Data as a
// map[string]interface{}; the SecretsManagement proto stores raw bytes, so the
// map is JSON-encoded before transport — matching the embedded handler.
func (h *secretsHandler) handleStore(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*secretsclient.StoreSecretRequest)
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleStore",
			"invalid request type, expected *secrets.StoreSecretRequest")
	}

	dataBytes, err := sdkReq.Payload()
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, "secretsHandler.handleStore",
			"failed to encode secret data")
	}

	svcResp, err := h.client.StoreSecret(ctx, &service.StoreSecretRequest{
		Name:     sdkReq.Path,
		SecretID: sdkReq.Path,
		Data:     dataBytes,
		Metadata: sdkReq.Metadata,
	})
	if err != nil {
		return nil, err
	}

	// The Store SDK client only accepts the SDK response type.
	return &secretsclient.StoreSecretResponse{Version: int(svcResp.Version)}, nil
}

// handleEnsure implements the Vault-style generate-on-first-access primitive.
func (h *secretsHandler) handleEnsure(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*secretsclient.EnsureSecretRequest)
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleEnsure",
			"invalid request type, expected *secrets.EnsureSecretRequest")
	}

	svcResp, err := h.client.EnsureSecret(ctx, &service.EnsureSecretRequest{
		SecretID: sdkReq.Path,
		Length:   sdkReq.Length,
		Encoding: sdkReq.Encoding,
		TenantID: sdkReq.TenantID,
	})
	if err != nil {
		return nil, err
	}

	return &secretsclient.EnsureSecretResponse{
		Path:      svcResp.SecretID,
		Data:      svcResp.Data,
		Generated: svcResp.Generated,
		Version:   int(svcResp.Version),
	}, nil
}

// handleGet retrieves a secret. The SDK client sends an unexported
// getSecretRequest{Path, Version}; we read both fields structurally.
func (h *secretsHandler) handleGet(ctx context.Context, req interface{}) (interface{}, error) {
	path, ok := stringFieldByName(req, "Path")
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleGet",
			"invalid request type, expected struct with Path field")
	}
	version, _ := intFieldByName(req, "Version")

	svcResp, err := h.client.GetSecret(ctx, &service.GetSecretRequest{
		SecretID: path,
		Version:  uint64(version),
	})
	if err != nil {
		return nil, err
	}

	// Decode the stored bytes back into the SDK's map representation. When the
	// payload is not JSON, surface it under a "data" key — matching the
	// embedded handler's contract.
	dataMap := make(map[string]interface{})
	if len(svcResp.Data) > 0 {
		if unmarshalErr := json.Unmarshal(svcResp.Data, &dataMap); unmarshalErr != nil {
			dataMap["data"] = string(svcResp.Data)
		}
	}

	return &secretsclient.Secret{
		Path:      svcResp.SecretID,
		Data:      dataMap,
		Metadata:  svcResp.Metadata,
		Version:   int(svcResp.Version),
		CreatedAt: svcResp.CreatedAt,
	}, nil
}

// handleGetData backs Client.GetWithBytes. It returns the service response
// untouched: its Data is the proto's bytes field, so the stored payload
// reaches the client as a []byte — never decoded into a map of strings — and
// the client, which takes ownership of it, wipes it.
func (h *secretsHandler) handleGetData(ctx context.Context, req interface{}) (interface{}, error) {
	path, ok := stringFieldByName(req, "Path")
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleGetData",
			"invalid request type, expected struct with Path field")
	}
	version, _ := intFieldByName(req, "Version")
	if version < 0 {
		version = 0
	}

	svcResp, err := h.client.GetSecret(ctx, &service.GetSecretRequest{
		SecretID: path,
		Version:  uint64(version),
	})
	if err != nil {
		return nil, err
	}
	if svcResp == nil {
		// A typed nil would reach the client as a non-nil interface.
		return nil, nil
	}
	return svcResp, nil
}

// handleList lists secrets under a prefix. The SDK client sends an unexported
// listSecretsRequest{Prefix}.
func (h *secretsHandler) handleList(ctx context.Context, req interface{}) (interface{}, error) {
	prefix, ok := stringFieldByName(req, "Prefix")
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleList",
			"invalid request type, expected struct with Prefix field")
	}

	svcResp, err := h.client.ListSecrets(ctx, &service.ListSecretsRequest{Prefix: prefix})
	if err != nil {
		return nil, err
	}

	paths := make([]string, 0, len(svcResp.Secrets))
	for _, s := range svcResp.Secrets {
		paths = append(paths, s.SecretID)
	}
	return &secretsclient.ListSecretsResponse{Paths: paths}, nil
}

// handleDelete deletes a secret. The SDK client sends an unexported
// deleteSecretRequest{Path} and accepts a nil response.
func (h *secretsHandler) handleDelete(ctx context.Context, req interface{}) (interface{}, error) {
	path, ok := stringFieldByName(req, "Path")
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleDelete",
			"invalid request type, expected struct with Path field")
	}

	if _, err := h.client.DeleteSecret(ctx, &service.DeleteSecretRequest{SecretID: path}); err != nil {
		return nil, err
	}
	// The Delete SDK client accepts a nil response.
	return nil, nil
}

// handleListVersions lists all versions of a secret. The SDK client accepts the
// *service.ListSecretVersionsResponse type directly.
func (h *secretsHandler) handleListVersions(ctx context.Context, req interface{}) (interface{}, error) {
	secretID, ok := stringFieldByName(req, "SecretID")
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleListVersions",
			"invalid request type, expected struct with SecretID field")
	}
	return h.client.ListSecretVersions(ctx, &service.ListSecretVersionsRequest{SecretID: secretID})
}

// handleRotate rotates a secret to a new value. The SDK client accepts the
// *service.RotateSecretResponse type directly.
func (h *secretsHandler) handleRotate(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*secretsclient.RotateSecretRequest)
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleRotate",
			"invalid request type, expected *secrets.RotateSecretRequest")
	}
	return h.client.RotateSecret(ctx, &service.RotateSecretRequest{
		SecretID: sdkReq.SecretID,
		NewData:  sdkReq.NewData,
		Metadata: sdkReq.Metadata,
	})
}

// handleRollback rolls a secret back to a previous version. The SDK client
// accepts the *service.RollbackSecretResponse type directly.
func (h *secretsHandler) handleRollback(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*secretsclient.RollbackSecretRequest)
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleRollback",
			"invalid request type, expected *secrets.RollbackSecretRequest")
	}
	return h.client.RollbackSecret(ctx, &service.RollbackSecretRequest{
		SecretID:      sdkReq.SecretID,
		TargetVersion: uint64(sdkReq.TargetVersion),
	})
}

// handleUpdateStatus enables or disables a secret. The SDK client accepts the
// *service.UpdateSecretStatusResponse type directly (or a nil response).
func (h *secretsHandler) handleUpdateStatus(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*secretsclient.UpdateSecretStatusRequest)
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleUpdateStatus",
			"invalid request type, expected *secrets.UpdateSecretStatusRequest")
	}
	return h.client.UpdateSecretStatus(ctx, &service.UpdateSecretStatusRequest{
		SecretID: sdkReq.SecretID,
		Status:   service.SecretStatus(sdkReq.Status),
	})
}

// handleGetVersion retrieves one version of a secret, payload included. The
// SDK client accepts the *service.GetSecretVersionResponse type directly.
func (h *secretsHandler) handleGetVersion(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*secretsclient.GetSecretVersionRequest)
	if !ok || sdkReq == nil {
		return nil, errors.NewInvalidInput("secretsHandler.handleGetVersion",
			"invalid request type, expected non-nil *secrets.GetSecretVersionRequest")
	}
	if sdkReq.Version <= 0 {
		return nil, errors.NewInvalidInput("secretsHandler.handleGetVersion",
			"version must be positive")
	}
	resp, err := pb.NewSecretsManagementClient(h.conn).GetSecretVersion(ctx, &pb.GetSecretVersionRequest{
		SecretId: sdkReq.SecretID,
		Version:  uint64(sdkReq.Version),
	})
	if err != nil {
		return nil, convertGRPCError(err, "secretsHandler.handleGetVersion")
	}
	ver := resp.GetVersion()
	if ver == nil {
		return nil, errors.NewNotFound("secretsHandler.handleGetVersion", "secret version not found")
	}
	return &secretsclient.SecretVersionInfo{
		SecretID:  ver.GetSecretId(),
		Version:   sdkReq.Version,
		Data:      resp.GetData(),
		Metadata:  ver.GetMetadata(),
		CreatedAt: time.Unix(ver.GetCreatedAt(), 0),
		CreatedBy: ver.GetCreatedBy(),
	}, nil
}

// handleSetRotationPolicy sets a secret's automatic rotation policy. The SDK
// client accepts the *service.SetRotationPolicyResponse type directly.
func (h *secretsHandler) handleSetRotationPolicy(ctx context.Context, req interface{}) (interface{}, error) {
	const op = "secretsHandler.handleSetRotationPolicy"
	sdkReq, ok := req.(*secretsclient.SetRotationPolicyRequest)
	if !ok || sdkReq == nil {
		return nil, errors.NewInvalidInput(op,
			"invalid request type, expected non-nil *secrets.SetRotationPolicyRequest")
	}
	policy, err := rotationPolicyToProto(op, sdkReq.Policy)
	if err != nil {
		return nil, err
	}
	if _, err := pb.NewSecretsManagementClient(h.conn).SetRotationPolicy(ctx, &pb.SetRotationPolicyRequest{
		SecretId: sdkReq.SecretID,
		Policy:   policy,
	}); err != nil {
		return nil, convertGRPCError(err, op)
	}
	return nil, nil
}

// rotationPolicyToProto converts an SDK rotation policy to its wire form,
// refusing what the wire or the server cannot honour: an interval that is
// not a whole number of seconds (the proto carries seconds, so it would be
// stored shortened), a retention count outside int32, and an enabled policy,
// which the server stores but no executor performs yet (ROADMAP: rotation
// policies are performed, not only stored, #723).
func rotationPolicyToProto(op string, p *secretsclient.RotationPolicy) (*pb.SecretRotationPolicy, error) {
	if p == nil {
		return nil, errors.NewInvalidInput(op, "rotation policy is required")
	}
	if p.Enabled {
		return nil, errors.NewUnimplemented(op,
			"enabled rotation policies are not performed by the server yet; store the policy disabled")
	}
	if p.Interval < 0 || p.Interval%time.Second != 0 {
		return nil, errors.NewInvalidInput(op,
			"rotation interval must be a non-negative whole number of seconds")
	}
	if p.RetainVersions < 0 || p.RetainVersions > math.MaxInt32 {
		return nil, errors.NewInvalidInput(op,
			"retain versions must be between 0 and 2147483647")
	}
	retain, err := int32ToProto(op, "retain versions", p.RetainVersions)
	if err != nil {
		return nil, err
	}
	var next int64
	if !p.NextRotation.IsZero() {
		next = p.NextRotation.Unix()
	}
	return &pb.SecretRotationPolicy{
		Enabled:         p.Enabled,
		IntervalSeconds: int64(p.Interval / time.Second),
		NextRotation:    next,
		RetainVersions:  retain,
		RotationLambda:  p.RotationLambda,
	}, nil
}

// handleGetRotationPolicy retrieves a secret's rotation policy. The SDK client
// sends an unexported getRotationPolicyRequest{SecretID} and accepts the
// *service.GetRotationPolicyResponse type directly.
func (h *secretsHandler) handleGetRotationPolicy(ctx context.Context, req interface{}) (interface{}, error) {
	secretID, ok := stringFieldByName(req, "SecretID")
	if !ok {
		return nil, errors.NewInvalidInput("secretsHandler.handleGetRotationPolicy",
			"invalid request type, expected struct with SecretID field")
	}
	resp, err := pb.NewSecretsManagementClient(h.conn).GetRotationPolicy(ctx, &pb.GetRotationPolicyRequest{SecretId: secretID})
	if err != nil {
		return nil, convertGRPCError(err, "secretsHandler.handleGetRotationPolicy")
	}
	p := resp.GetPolicy()
	if p == nil {
		return nil, errors.NewNotFound("secretsHandler.handleGetRotationPolicy", "rotation policy not found")
	}
	out := &secretsclient.RotationPolicy{
		Enabled:        p.GetEnabled(),
		Interval:       time.Duration(p.GetIntervalSeconds()) * time.Second,
		RetainVersions: int(p.GetRetainVersions()),
		RotationLambda: p.GetRotationLambda(),
	}
	if p.GetNextRotation() != 0 {
		out.NextRotation = time.Unix(p.GetNextRotation(), 0)
	}
	return out, nil
}
