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

package embedded

import (
	"context"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/batch"
	healthclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/health"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/operations"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/rbac"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/timeseries"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// =============================================================================
// KV Handlers
// =============================================================================

func handlePut(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.PutRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.KV", "Put", "*service.PutRequest", typeNameOf(req))
	}
	return svc.Put(ctx, r)
}

func handleGet(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.GetRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.KV", "Get", "*service.GetRequest", typeNameOf(req))
	}
	return svc.Get(ctx, r)
}

func handleDelete(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.DeleteRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.KV", "Delete", "*service.DeleteRequest", typeNameOf(req))
	}
	return svc.Delete(ctx, r)
}

func handleListEntityTypes(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.ListEntityTypesRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.KV", "ListEntityTypes", "*service.ListEntityTypesRequest", typeNameOf(req))
	}
	return svc.ListEntityTypes(ctx, r)
}

func handleList(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.ListRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.KV", "List", "*service.ListRequest", typeNameOf(req))
	}
	stream := make(chan *service.ListResponse, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- svc.List(ctx, r, stream)
	}()
	// The service sends at most one page; the caller follows NextPageToken.
	var result *service.ListResponse
	for resp := range stream {
		result = resp
	}
	if err := <-errCh; err != nil {
		return nil, err
	}
	if result == nil {
		result = &service.ListResponse{}
	}
	return result, nil
}

// =============================================================================
// Batch Handlers
// =============================================================================

func handleBatchPut(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.BatchPutRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Batch", "Put", "*service.BatchPutRequest", typeNameOf(req))
	}
	return svc.BatchPut(ctx, r)
}

func handleBatchGet(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.BatchGetRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Batch", "Get", "*service.BatchGetRequest", typeNameOf(req))
	}
	return svc.BatchGet(ctx, r)
}

func handleBatchDelete(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.BatchDeleteRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Batch", "Delete", "*service.BatchDeleteRequest", typeNameOf(req))
	}
	return svc.BatchDelete(ctx, r)
}

// batchExecuteOpTypes maps the SDK batch operation types to the service ones.
// A type missing here maps to the zero BatchExecuteOpType, which the service
// refuses as an invalid operation.
var batchExecuteOpTypes = map[batch.OpType]service.BatchExecuteOpType{
	batch.OpPut:    service.BatchExecutePut,
	batch.OpDelete: service.BatchExecuteDelete,
}

func handleBatchExecute(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*batch.BatchRequest)
	if !ok || r == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.Batch", "Execute", "*batch.BatchRequest", typeNameOf(req))
	}
	ops := make([]*service.BatchExecuteOperation, len(r.Operations))
	for i, op := range r.Operations {
		ops[i] = &service.BatchExecuteOperation{
			Type:       batchExecuteOpTypes[op.Type],
			EntityType: op.EntityType,
			Key:        op.Key,
			Value:      op.Value,
		}
	}
	resp, err := svc.BatchExecute(ctx, &service.BatchExecuteRequest{Operations: ops})
	if err != nil {
		return nil, err
	}
	results := make([]batch.BatchResult, len(resp.Results))
	for i, result := range resp.Results {
		results[i] = batch.BatchResult{Success: result.Succeeded}
	}
	return &batch.BatchResponse{Results: results}, nil
}

// =============================================================================
// Backup Handlers
// =============================================================================

func handleCreateBackup(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.CreateBackupRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Backup", "Create", "*service.CreateBackupRequest", typeNameOf(req))
	}
	return svc.CreateBackup(ctx, r)
}

func handleListBackups(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.ListBackupsRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Backup", "List", "*service.ListBackupsRequest", typeNameOf(req))
	}
	return svc.ListBackups(ctx, r)
}

func handleRestoreBackup(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.RestoreBackupRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Backup", "Restore", "*service.RestoreBackupRequest", typeNameOf(req))
	}
	return svc.RestoreBackup(ctx, r)
}

func handleDeleteBackup(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.DeleteBackupRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Backup", "Delete", "*service.DeleteBackupRequest", typeNameOf(req))
	}
	return svc.DeleteBackup(ctx, r)
}

func handleVerifyBackup(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.VerifyBackupRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Backup", "Verify", "*service.VerifyBackupRequest", typeNameOf(req))
	}
	return svc.VerifyBackup(ctx, r)
}

// =============================================================================
// Auth Handlers
// =============================================================================

func handleLogin(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	// Accept *service.ExtendedLoginRequest, the type the auth client sends and
	// the gRPC and REST transports take. Demanding *service.LoginRequest
	// failed every in-process call (go-quicbaas#1544).
	r, ok := req.(*service.ExtendedLoginRequest)
	if !ok || r == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.Auth", "Login", "*service.ExtendedLoginRequest", typeNameOf(req))
	}
	// service.LoginRequest carries only the username. Refuse an MFA code or a
	// tenant rather than drop it: forwarding without them would log in
	// without the factor or outside the requested tenant.
	if r.MFACode != "" || r.TenantID != "" {
		return nil, errors.NewInvalidInput("embedded.quicbaas.Auth.Login",
			"mfa code and tenant id are not supported by the service login")
	}
	resp, err := svc.Login(ctx, &service.LoginRequest{Username: r.Username})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		// Nothing to convert; the auth client reports a nil response.
		return nil, nil
	}
	// Answer with the *service.ExtendedLoginResponse the auth client asserts.
	// ExpiresAt is Unix seconds.
	return &service.ExtendedLoginResponse{
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
		ExpiresAt:    time.Unix(resp.ExpiresAt, 0),
	}, nil
}

func handleLogout(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.LogoutRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Auth", "Logout", "*service.LogoutRequest", typeNameOf(req))
	}
	return svc.Logout(ctx, r)
}

func handleRefreshToken(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.RefreshTokenRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Auth", "RefreshToken", "*service.RefreshTokenRequest", typeNameOf(req))
	}
	return svc.RefreshToken(ctx, r)
}

func handleValidateToken(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.ValidateTokenRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Auth", "ValidateToken", "*service.ValidateTokenRequest", typeNameOf(req))
	}
	resp, err := svc.ValidateToken(ctx, r)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		// No claims to convert; the auth client reports a nil response.
		return nil, nil
	}
	// Answer with *service.TokenClaims, the type the gRPC and REST transports
	// produce and the auth client asserts. Returning the service's
	// *service.ValidateTokenResponse unchanged failed that assertion on every
	// in-process call (go-quicbaas#955). ExpiresAt is Unix seconds.
	return &service.TokenClaims{
		Valid:     resp.Valid,
		UserID:    resp.UserID,
		Username:  resp.Username,
		TenantID:  resp.TenantID,
		Roles:     resp.Roles,
		ExpiresAt: time.Unix(resp.ExpiresAt, 0),
	}, nil
}

func handleIntrospectToken(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.IntrospectTokenRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Auth", "IntrospectToken", "*service.IntrospectTokenRequest", typeNameOf(req))
	}
	return svc.IntrospectToken(ctx, r)
}

// =============================================================================
// RBAC Handlers
// =============================================================================

// The rbac SDK client sends its own request types and reads its own response
// types, exactly as the REST and gRPC transports accept and return them. Each
// role handler maps the client's request onto the service request and the
// service's answer back; roles and decisions stay go-qrdb's.

func handleCreateAuthRole(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *rbac.CreateRoleRequest:
		resp, err := svc.CreateAuthRole(ctx, &service.AuthCreateRoleRequest{RoleName: r.RoleName, Permissions: r.Permissions})
		if err != nil || resp == nil {
			return nil, err
		}
		return &rbac.CreateRoleResponse{RoleID: resp.RoleID, Timestamp: resp.Timestamp}, nil
	case *service.AuthCreateRoleRequest:
		return svc.CreateAuthRole(ctx, r)
	default:
		return nil, NewInvalidRequestTypeError("quicbaas.RBAC", "CreateRole", "*rbac.CreateRoleRequest", typeNameOf(req))
	}
}

func handleDeleteAuthRole(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *rbac.DeleteRoleRequest:
		resp, err := svc.DeleteAuthRole(ctx, &service.AuthDeleteRoleRequest{RoleName: r.RoleName})
		if err != nil || resp == nil {
			return nil, err
		}
		return &rbac.DeleteRoleResponse{Success: resp.Success, Message: resp.Message}, nil
	case *service.AuthDeleteRoleRequest:
		return svc.DeleteAuthRole(ctx, r)
	default:
		return nil, NewInvalidRequestTypeError("quicbaas.RBAC", "DeleteRole", "*rbac.DeleteRoleRequest", typeNameOf(req))
	}
}

func handleListAuthRoles(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *rbac.ListRolesRequest:
		resp, err := svc.ListAuthRoles(ctx, &service.AuthListRolesRequest{Limit: r.Limit, Offset: r.Offset})
		if err != nil || resp == nil {
			return nil, err
		}
		roles := make([]*rbac.RoleInfo, 0, len(resp.Roles))
		for _, role := range resp.Roles {
			if role == nil {
				continue
			}
			roles = append(roles, &rbac.RoleInfo{
				RoleID:      role.RoleID,
				RoleName:    role.RoleName,
				Permissions: role.Permissions,
				CreatedAt:   role.CreatedAt,
			})
		}
		return &rbac.ListRolesResponse{Roles: roles, TotalCount: resp.TotalCount}, nil
	case *service.AuthListRolesRequest:
		return svc.ListAuthRoles(ctx, r)
	default:
		return nil, NewInvalidRequestTypeError("quicbaas.RBAC", "ListRoles", "*rbac.ListRolesRequest", typeNameOf(req))
	}
}

func handleAssignRole(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *rbac.AssignRoleRequest:
		resp, err := svc.AssignRole(ctx, &service.AuthAssignRoleRequest{Username: r.Username, RoleName: r.RoleName})
		if err != nil || resp == nil {
			return nil, err
		}
		return &rbac.AssignRoleResponse{Success: resp.Success, Message: resp.Message}, nil
	case *service.AuthAssignRoleRequest:
		return svc.AssignRole(ctx, r)
	default:
		return nil, NewInvalidRequestTypeError("quicbaas.RBAC", "AssignRole", "*rbac.AssignRoleRequest", typeNameOf(req))
	}
}

func handleRevokeRole(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *rbac.RevokeRoleRequest:
		resp, err := svc.RevokeRole(ctx, &service.AuthRevokeRoleRequest{Username: r.Username, RoleName: r.RoleName})
		if err != nil || resp == nil {
			return nil, err
		}
		return &rbac.RevokeRoleResponse{Success: resp.Success, Message: resp.Message}, nil
	case *service.AuthRevokeRoleRequest:
		return svc.RevokeRole(ctx, r)
	default:
		return nil, NewInvalidRequestTypeError("quicbaas.RBAC", "RevokeRole", "*rbac.RevokeRoleRequest", typeNameOf(req))
	}
}

// =============================================================================
// Health Handlers
// =============================================================================

// handleHealth handles the Check endpoint. This endpoint is only used by
// callers that send the service-level *service.HealthRequest directly (the
// SDK health client does not expose a Check method).
func handleHealth(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.HealthRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Health", "Check", "*service.HealthRequest", typeNameOf(req))
	}
	return svc.Health(ctx, r)
}

// handleLiveness handles the Liveness endpoint. It accepts both the service-level
// *service.LivenessRequest and the SDK client's unexported livenessRequest (which
// has no fields). The response is always converted to *healthclient.HealthResponse
// so the SDK client can type-assert successfully.
func handleLiveness(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	var svcReq *service.LivenessRequest
	if r, ok := req.(*service.LivenessRequest); ok {
		svcReq = r
	} else {
		// Accept the SDK client's unexported livenessRequest type.
		// The SDK type has no fields, so we create a zero-value service request.
		svcReq = &service.LivenessRequest{}
	}

	svcResp, err := svc.Liveness(ctx, svcReq)
	if err != nil {
		return nil, err
	}

	return convertLivenessToSDK(svcResp), nil
}

// handleReadiness handles the Readiness endpoint. It accepts both the service-level
// *service.ReadinessRequest and the SDK client's unexported readinessRequest (which
// has no fields). The response is always converted to *healthclient.HealthResponse
// so the SDK client can type-assert successfully.
func handleReadiness(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	var svcReq *service.ReadinessRequest
	if r, ok := req.(*service.ReadinessRequest); ok {
		svcReq = r
	} else {
		// Accept the SDK client's unexported readinessRequest type.
		// The SDK type has no fields, so we create a zero-value service request.
		svcReq = &service.ReadinessRequest{}
	}

	svcResp, err := svc.Readiness(ctx, svcReq)
	if err != nil {
		return nil, err
	}

	return convertReadinessToSDK(svcResp), nil
}

// convertLivenessToSDK converts a service LivenessResponse to the SDK
// health client's HealthResponse type.
func convertLivenessToSDK(resp *service.LivenessResponse) *healthclient.HealthResponse {
	status := "dead"
	if resp.Alive {
		status = "alive"
	}
	return &healthclient.HealthResponse{
		Healthy: resp.Alive,
		Status:  status,
	}
}

// convertReadinessToSDK converts a service ReadinessResponse to the SDK
// health client's HealthResponse type.
func convertReadinessToSDK(resp *service.ReadinessResponse) *healthclient.HealthResponse {
	status := "not ready"
	if resp.Ready {
		status = "ready"
	}
	details := map[string]interface{}{}
	if resp.Reason != "" {
		details["reason"] = resp.Reason
	}
	return &healthclient.HealthResponse{
		Healthy: resp.Ready,
		Status:  status,
		Details: details,
	}
}

// =============================================================================
// TimeSeries Handlers
// =============================================================================

func handleAggregate(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.AggregateRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "Aggregate", "*service.AggregateRequest", typeNameOf(req))
	}
	return svc.Aggregate(ctx, r)
}

func handleWritePoint(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.WritePointRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "WritePoint", "*service.WritePointRequest", typeNameOf(req))
	}
	return svc.WritePoint(ctx, r)
}

// handleTSWrite serves the SDK time-series client's Write call. The client
// sends *timeseries.WriteRequest, converted here to the service point the
// WritePoint verb writes; a *service.WritePointRequest is served as WritePoint.
func handleTSWrite(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *timeseries.WriteRequest:
		if r == nil {
			return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "Write", "*timeseries.WriteRequest", typeNameOf(req))
		}
		return svc.WritePoint(ctx, &service.WritePointRequest{
			Metric:    r.Metric,
			Tags:      r.Tags,
			Value:     r.Value,
			Timestamp: r.Timestamp,
		})
	case *service.WritePointRequest:
		return handleWritePoint(ctx, svc, r)
	default:
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "Write", "*timeseries.WriteRequest", typeNameOf(req))
	}
}

func handleWriteBatch(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.WriteBatchRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "WriteBatch", "*service.WriteBatchRequest", typeNameOf(req))
	}
	return svc.WriteBatch(ctx, r)
}

// handleTSQuery runs a time-series query on the service. An aggregation
// interval that is not a whole number of seconds is refused, because the
// service takes the interval in seconds.
func handleTSQuery(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *timeseries.QueryRequest:
		if r == nil {
			break
		}
		in := &service.TSQueryRequest{
			Metric:    r.Metric,
			Tags:      r.Tags,
			StartTime: r.Start,
			EndTime:   r.End,
		}
		if r.Aggregate != timeseries.AggregateNone {
			if r.Interval%time.Second != 0 {
				return nil, errors.NewInvalidInput("quicbaas.TimeSeries.Query", "aggregation interval must be a whole number of seconds")
			}
			in.Aggregation = r.Aggregate.String()
			in.IntervalSec = int64(r.Interval / time.Second)
		}
		resp, err := svc.TSQuery(ctx, in)
		if err != nil {
			return nil, err
		}
		out := &timeseries.QueryResponse{Series: []timeseries.Point{}}
		if resp != nil {
			for _, p := range resp.Points {
				if p != nil {
					out.Series = append(out.Series, timeseries.Point{Timestamp: p.Timestamp, Value: p.Value})
				}
			}
		}
		return out, nil
	case *service.TSQueryRequest:
		if r != nil {
			return svc.TSQuery(ctx, r)
		}
	}
	return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "Query", "*timeseries.QueryRequest", typeNameOf(req))
}

func handleDeleteSeries(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.TSDeleteRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "DeleteSeries", "*service.TSDeleteRequest", typeNameOf(req))
	}
	return svc.DeleteSeries(ctx, r)
}

func handleGetRetentionPolicy(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.TSGetRetentionPolicyRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "GetRetentionPolicy", "*service.TSGetRetentionPolicyRequest", typeNameOf(req))
	}
	return svc.GetRetentionPolicy(ctx, r)
}

// handleTSSetRetention serves the SDK's typed SetRetentionRequest
// (sdk/go/client/timeseries) through the service's SetRetentionPolicy.
func handleTSSetRetention(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*timeseries.SetRetentionRequest)
	if !ok || r == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "SetRetention", "*timeseries.SetRetentionRequest", typeNameOf(req))
	}
	if _, err := svc.SetRetentionPolicy(ctx, &service.TSSetRetentionPolicyRequest{
		Metric: r.Metric,
		Policy: &service.TSRetentionPolicy{
			Duration:    r.Policy.Duration,
			Resolution:  r.Policy.Resolution,
			Aggregation: r.Policy.Aggregation.WireName(),
		},
	}); err != nil {
		return nil, err
	}
	return nil, nil
}

// handleTSGetRetention serves the SDK's typed GetRetentionRequest through
// the service's GetRetentionPolicy and returns the policy typed; a metric
// without a policy has a nil Policy. A zero policy from the server is
// reported as nil by the client (timeseries.Client.GetRetention).
func handleTSGetRetention(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*timeseries.GetRetentionRequest)
	if !ok || r == nil {
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "GetRetention", "*timeseries.GetRetentionRequest", typeNameOf(req))
	}
	resp, err := svc.GetRetentionPolicy(ctx, &service.TSGetRetentionPolicyRequest{Metric: r.Metric})
	if err != nil {
		return nil, err
	}
	out := &timeseries.GetRetentionResponse{Metric: r.Metric}
	if resp == nil {
		return out, nil
	}
	if resp.Metric != "" {
		out.Metric = resp.Metric
	}
	if p := resp.Policy; p != nil {
		out.Policy = &timeseries.RetentionPolicy{
			Duration:    p.Duration,
			Resolution:  p.Resolution,
			Aggregation: timeseries.ParseAggregateFunction(p.Aggregation),
		}
	}
	return out, nil
}

func handleSetRetentionPolicy(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.TSSetRetentionPolicyRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "SetRetentionPolicy", "*service.TSSetRetentionPolicyRequest", typeNameOf(req))
	}
	return svc.SetRetentionPolicy(ctx, r)
}

func handleListMetrics(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	r, ok := req.(*service.TSListMetricsRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.TimeSeries", "ListMetrics", "*service.TSListMetricsRequest", typeNameOf(req))
	}
	return svc.ListMetrics(ctx, r)
}

// =============================================================================
// Operations Handlers
// =============================================================================

// The operations handlers serve the SDK operations client, which sends the
// *operations.*Request types (as the gRPC transport accepts them) and
// type-asserts *operations.*Response results. A *service.*Request passed by
// an embedder calling the transport directly is served unchanged.

func handleMigrateData(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *operations.MigrateDataRequest:
		if r == nil {
			break
		}
		resp, err := svc.MigrateData(ctx, &service.MigrateDataRequest{
			SourceShard: r.SourceShard,
			TargetShard: r.TargetShard,
			EntityTypes: r.EntityTypes,
			Concurrency: r.Concurrency,
		})
		if err != nil || resp == nil {
			return nil, err
		}
		return &operations.MigrateDataResponse{
			MigrationID:       resp.MigrationID,
			Status:            resp.Status,
			EstimatedDuration: resp.EstimatedDuration,
		}, nil
	case *service.MigrateDataRequest:
		return svc.MigrateData(ctx, r)
	}
	return nil, NewInvalidRequestTypeError("quicbaas.Operations", "MigrateData", "*operations.MigrateDataRequest", typeNameOf(req))
}

func handleGetMigrationProgress(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *operations.GetMigrationProgressRequest:
		if r == nil {
			break
		}
		resp, err := svc.GetMigrationProgress(ctx, &service.GetMigrationProgressRequest{MigrationID: r.MigrationID})
		if err != nil || resp == nil {
			return nil, err
		}
		return &operations.GetMigrationProgressResponse{
			MigrationID:   resp.MigrationID,
			Progress:      resp.Progress,
			Status:        resp.Status,
			ItemsMigrated: resp.ItemsMigrated,
			TotalItems:    resp.TotalItems,
			ETA:           resp.ETA,
		}, nil
	case *service.GetMigrationProgressRequest:
		return svc.GetMigrationProgress(ctx, r)
	}
	return nil, NewInvalidRequestTypeError("quicbaas.Operations", "GetMigrationProgress", "*operations.GetMigrationProgressRequest", typeNameOf(req))
}

func handleReplaceNode(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *operations.ReplaceNodeRequest:
		if r == nil {
			break
		}
		resp, err := svc.ReplaceNode(ctx, &service.ReplaceNodeRequest{
			ShardID:    r.ShardID,
			OldNodeID:  r.OldNodeID,
			NewNodeID:  r.NewNodeID,
			NewAddress: r.NewAddress,
		})
		if err != nil || resp == nil {
			return nil, err
		}
		return &operations.ReplaceNodeResponse{JobID: resp.JobID, Status: resp.Status}, nil
	case *service.ReplaceNodeRequest:
		return svc.ReplaceNode(ctx, r)
	}
	return nil, NewInvalidRequestTypeError("quicbaas.Operations", "ReplaceNode", "*operations.ReplaceNodeRequest", typeNameOf(req))
}

func handleUpgradeNode(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *operations.UpgradeNodeRequest:
		if r == nil {
			break
		}
		// NodeID 0 is the "upgrade all nodes" sentinel and is passed through.
		resp, err := svc.UpgradeNode(ctx, &service.UpgradeNodeRequest{NodeID: r.NodeID, TargetVersion: r.TargetVersion})
		if err != nil || resp == nil {
			return nil, err
		}
		return &operations.UpgradeNodeResponse{JobID: resp.JobID, Status: resp.Status}, nil
	case *service.UpgradeNodeRequest:
		return svc.UpgradeNode(ctx, r)
	}
	return nil, NewInvalidRequestTypeError("quicbaas.Operations", "UpgradeNode", "*operations.UpgradeNodeRequest", typeNameOf(req))
}

func handleGetUpgradeStatus(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	switch r := req.(type) {
	case *operations.GetUpgradeStatusRequest:
		if r == nil {
			break
		}
		resp, err := svc.GetUpgradeStatus(ctx, &service.GetUpgradeStatusRequest{JobID: r.JobID})
		if err != nil || resp == nil {
			return nil, err
		}
		return &operations.GetUpgradeStatusResponse{
			JobID:          resp.JobID,
			Progress:       resp.Progress,
			Status:         resp.Status,
			CurrentVersion: resp.CurrentVersion,
			TargetVersion:  resp.TargetVersion,
		}, nil
	case *service.GetUpgradeStatusRequest:
		return svc.GetUpgradeStatus(ctx, r)
	}
	return nil, NewInvalidRequestTypeError("quicbaas.Operations", "GetUpgradeStatus", "*operations.GetUpgradeStatusRequest", typeNameOf(req))
}
