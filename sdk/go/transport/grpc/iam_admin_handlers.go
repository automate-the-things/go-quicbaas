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
	"maps"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/adminlimits"
)

// adminRoleFromString maps CLI role name strings to proto AdminRole enum values.
var adminRoleFromString = map[string]int{
	"super_admin":  1,
	"tenant_admin": 2,
	"user_admin":   3,
	"policy_admin": 5,
	"audit_admin":  6,
	"read_only":    7,
}

// assignmentLimits are the limits an admin assignment create and update share.
// A nil field was not in the request.
type assignmentLimits struct {
	denied    []string
	scopes    []*iampb.ResourceScope
	expiresAt *timestamppb.Timestamp
}

// assignmentLimitsFromMap reads the limits and the expiry of an admin
// assignment request.
func assignmentLimitsFromMap(op string, fields map[string]interface{}) (*assignmentLimits, error) {
	expiresAt, err := assignmentExpiryFromMap(op, fields)
	if err != nil {
		return nil, err
	}
	stored, err := adminlimits.FromRequest(op, fields)
	if err != nil {
		return nil, err
	}
	limits := &assignmentLimits{denied: stored.DeniedPermissions, expiresAt: expiresAt}
	for _, scope := range stored.ResourceScopes {
		limits.scopes = append(limits.scopes, &iampb.ResourceScope{
			ResourceType:    scope.ResourceType,
			ResourcePattern: scope.ResourcePattern,
		})
	}
	return limits, nil
}

// assignmentExpiryFromMap reads expires_at. It returns nil when the field is
// absent or the zero time, which is how the SDK encodes an expiry not set.
func assignmentExpiryFromMap(op string, fields map[string]interface{}) (*timestamppb.Timestamp, error) {
	var expiresAt time.Time
	switch v := fields["expires_at"].(type) {
	case nil:
		return nil, nil
	case time.Time:
		expiresAt = v
	case string:
		if v == "" {
			return nil, nil
		}
		parsed, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return nil, errors.NewInvalidInput(op, "expires_at is not an RFC 3339 time")
		}
		expiresAt = parsed
	default:
		return nil, errors.NewInvalidInput(op, "expires_at is not an RFC 3339 time")
	}
	if expiresAt.IsZero() {
		return nil, nil
	}
	return timestamppb.New(expiresAt), nil
}

// assignmentActiveFromMap reads the state an update asks for: the SDK's status,
// of which only active is an active assignment, or the server's own active. It
// returns nil when the request has neither.
func assignmentActiveFromMap(fields map[string]interface{}) *bool {
	if status, ok := getInt(fields, "status"); ok {
		active := iam.AdminAssignmentStatus(status) == iam.AdminAssignmentStatusActive
		return &active
	}
	if active, ok := getBool(fields, "active"); ok {
		return &active
	}
	return nil
}

// resolveAdminRole extracts the admin role from the request map, accepting
// either an integer enum value (from "admin_role" or "scope") or a string
// role name (from "role_id" or "admin_role").
func resolveAdminRole(reqMap map[string]interface{}) int {
	// Try integer first (direct enum value)
	if v, ok := getInt(reqMap, "admin_role"); ok && v > 0 {
		return v
	}
	if v, ok := getInt(reqMap, "scope"); ok && v > 0 {
		return v
	}
	// Try string role name
	for _, key := range []string{"role_id", "admin_role", "scope"} {
		if s, ok := getString(reqMap, key); ok && s != "" {
			if enumVal, found := adminRoleFromString[strings.ToLower(s)]; found {
				return enumVal
			}
		}
	}
	return 0
}

// handleCreateAdminAssignment handles CreateAdminAssignment requests.
func (h *iamHandler) handleCreateAdminAssignment(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleCreateAdminAssignment", "invalid request type")
	}

	userID, _ := getString(reqMap, "user_id")
	adminRole := resolveAdminRole(reqMap)
	tenantIDs, _ := getStringSlice(reqMap, "tenant_ids")
	permissions, _ := getStringSlice(reqMap, "permissions")
	grantedBy, _ := getString(reqMap, "granted_by")
	metadata, _ := getStringMap(reqMap, "metadata")
	limits, err := assignmentLimitsFromMap("handleCreateAdminAssignment", reqMap)
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.CreateAdminAssignmentRequest{
		UserId:            userID,
		AdminRole:         iampb.AdminRole(adminRole),
		TenantIds:         tenantIDs,
		Permissions:       permissions,
		DeniedPermissions: limits.denied,
		ResourceScopes:    limits.scopes,
		ExpiresAt:         limits.expiresAt,
		GrantedBy:         grantedBy,
		Metadata:          metadata,
	}

	resp, err := client.CreateAdminAssignment(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleCreateAdminAssignment")
	}

	return convertProtoAdminAssignmentToSDK(resp), nil
}

// handleGetAdminAssignment handles GetAdminAssignment requests.
func (h *iamHandler) handleGetAdminAssignment(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetAdminAssignment", "invalid request type")
	}

	id, _ := getString(reqMap, "id")
	if id == "" {
		id, _ = getString(reqMap, "assignment_id")
	}

	pbReq := &iampb.GetAdminAssignmentRequest{
		Id: id,
	}

	resp, err := client.GetAdminAssignment(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetAdminAssignment")
	}

	return convertProtoAdminAssignmentToSDK(resp), nil
}

// assignmentUpdateMask names the fields of req the caller set. Without the mask
// a server reads an absent active as false and deactivates the assignment.
func assignmentUpdateMask(req *iampb.UpdateAdminAssignmentRequest, activeSet bool) *fieldmaskpb.FieldMask {
	mask := &fieldmaskpb.FieldMask{}
	for _, field := range []struct {
		path string
		set  bool
	}{
		{"admin_role", req.AdminRole != iampb.AdminRole_ADMIN_ROLE_UNSPECIFIED},
		{"tenant_ids", len(req.TenantIds) > 0},
		{"permissions", len(req.Permissions) > 0},
		{"denied_permissions", len(req.DeniedPermissions) > 0},
		{"resource_scopes", len(req.ResourceScopes) > 0},
		{"expires_at", req.ExpiresAt != nil},
		{"active", activeSet},
		{"metadata", len(req.Metadata) > 0},
	} {
		if field.set {
			mask.Paths = append(mask.Paths, field.path)
		}
	}
	return mask
}

// handleUpdateAdminAssignment handles UpdateAdminAssignment requests.
func (h *iamHandler) handleUpdateAdminAssignment(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleUpdateAdminAssignment", "invalid request type")
	}

	id, _ := getString(reqMap, "id")
	if id == "" {
		id, _ = getString(reqMap, "assignment_id")
	}
	// The SDK request nests its fields under "update"; other callers send them
	// at the top level.
	fields := reqMap
	if update, ok := getMap(reqMap, "update"); ok {
		fields = make(map[string]interface{}, len(reqMap)+len(update))
		maps.Copy(fields, reqMap)
		maps.Copy(fields, update)
	}

	adminRole, _ := getInt(fields, "admin_role")
	tenantIDs, _ := getStringSlice(fields, "tenant_ids")
	permissions, _ := getStringSlice(fields, "permissions")
	metadata, _ := getStringMap(fields, "metadata")
	active := assignmentActiveFromMap(fields)
	limits, err := assignmentLimitsFromMap("handleUpdateAdminAssignment", fields)
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.UpdateAdminAssignmentRequest{
		Id:                id,
		AdminRole:         iampb.AdminRole(adminRole),
		TenantIds:         tenantIDs,
		Permissions:       permissions,
		DeniedPermissions: limits.denied,
		ResourceScopes:    limits.scopes,
		ExpiresAt:         limits.expiresAt,
		Active:            active != nil && *active,
		Metadata:          metadata,
	}
	pbReq.UpdateMask = assignmentUpdateMask(pbReq, active != nil)

	resp, err := client.UpdateAdminAssignment(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleUpdateAdminAssignment")
	}

	return convertProtoAdminAssignmentToSDK(resp), nil
}

// handleDeleteAdminAssignment handles DeleteAdminAssignment requests.
func (h *iamHandler) handleDeleteAdminAssignment(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleDeleteAdminAssignment", "invalid request type")
	}

	id, _ := getString(reqMap, "id")
	if id == "" {
		id, _ = getString(reqMap, "assignment_id")
	}

	pbReq := &iampb.DeleteAdminAssignmentRequest{
		Id: id,
	}

	_, err := client.DeleteAdminAssignment(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleDeleteAdminAssignment")
	}

	// Return nil to indicate success - the SDK client accepts nil response for delete.
	return nil, nil
}

// handleListAdminAssignments handles ListAdminAssignments requests.
func (h *iamHandler) handleListAdminAssignments(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleListAdminAssignments", "invalid request type")
	}

	// Check for nested "filter" field from SDK request.
	if filterMap, ok := getMap(reqMap, "filter"); ok {
		reqMap = filterMap
	}

	userID, _ := getString(reqMap, "user_id")
	if userID == "" {
		userID, _ = getString(reqMap, "admin_id")
	}
	tenantID, _ := getString(reqMap, "tenant_id")
	adminRole, _ := getInt(reqMap, "admin_role")
	activeOnly, _ := getBool(reqMap, "active_only")
	// The SDK sends a "status" field (int pointer) instead of "active_only".
	// AdminAssignmentStatusActive == 0, so when the status field is present
	// and equals 0, treat it as active-only filtering.
	if !activeOnly {
		if _, hasStatus := reqMap["status"]; hasStatus {
			statusVal, _ := getInt(reqMap, "status")
			if statusVal == 0 {
				activeOnly = true
			}
		}
	}
	pageSize, _ := getInt(reqMap, "page_size")
	if pageSize == 0 {
		pageSize, _ = getInt(reqMap, "limit")
	}

	pbReq := &iampb.ListAdminAssignmentsRequest{
		UserId:     userID,
		TenantId:   tenantID,
		AdminRole:  iampb.AdminRole(adminRole),
		ActiveOnly: activeOnly,
		Limit:      int32(pageSize),
	}

	resp, err := client.ListAdminAssignments(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleListAdminAssignments")
	}

	assignments := make([]iam.AdminAssignment, 0, len(resp.Assignments))
	for _, a := range resp.Assignments {
		if converted := convertProtoAdminAssignmentToSDK(a); converted != nil {
			assignments = append(assignments, *converted)
		}
	}

	return &iam.ListAdminAssignmentsResponse{
		Assignments: assignments,
		TotalCount:  int(resp.Total),
		HasMore:     len(assignments) > 0 && int(resp.Total) > len(assignments),
	}, nil
}

// handleCheckAdminPermission handles CheckAdminPermission requests.
func (h *iamHandler) handleCheckAdminPermission(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleCheckAdminPermission", "invalid request type")
	}

	// Check for nested "check" field from SDK request.
	if checkMap, ok := getMap(reqMap, "check"); ok {
		reqMap = checkMap
	}

	userID, _ := getString(reqMap, "user_id")
	if userID == "" {
		userID, _ = getString(reqMap, "admin_id")
	}
	permission, _ := getString(reqMap, "permission")
	tenantID, _ := getString(reqMap, "tenant_id")
	resourceType, _ := getString(reqMap, "resource_type")
	resourceID, _ := getString(reqMap, "resource_id")
	action, _ := getString(reqMap, "action")

	pbReq := &iampb.CheckAdminPermissionRequest{
		UserId:       userID,
		Permission:   permission,
		TenantId:     tenantID,
		ResourceType: resourceType,
		ResourceId:   resourceID,
	}

	resp, err := client.CheckAdminPermission(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleCheckAdminPermission")
	}

	// Map proto AdminRole to SDK AdminScope.
	scope := iam.AdminScopeGlobal
	if resp.AdminRole > 0 {
		scope = iam.AdminScope(resp.AdminRole)
	}

	denialReason := resp.Reason
	if denialReason == "" && !resp.Allowed {
		denialReason = "permission denied"
	}

	_ = action // action is used at the SDK level, not at the proto level

	return &iam.AdminCheckResponse{
		Allowed:      resp.Allowed,
		AssignmentID: resp.AssignmentId,
		Scope:        scope,
		DenialReason: denialReason,
	}, nil
}

// handleStartImpersonation handles StartImpersonation requests.
func (h *iamHandler) handleStartImpersonation(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleStartImpersonation", "invalid request type")
	}

	// Check for nested "impersonation" field from SDK request.
	if impMap, ok := getMap(reqMap, "impersonation"); ok {
		reqMap = impMap
	}

	// No admin_user_id: the acting admin is the authenticated caller,
	// resolved server-side from the verified principal, never forwarded
	// from the request (go-quicbaas#383).
	targetUserID, _ := getString(reqMap, "target_user_id")
	tenantID, _ := getString(reqMap, "tenant_id")
	reason, _ := getString(reqMap, "reason")
	durationSecs, _ := getInt(reqMap, "duration_seconds")

	// Also check for duration as a Go Duration value (nanoseconds).
	if durationSecs == 0 {
		if durationNs, ok := getInt(reqMap, "duration"); ok && durationNs > 0 {
			durationSecs = durationNs / int(time.Second)
		}
	}

	pbReq := &iampb.StartImpersonationRequest{
		TargetUserId: targetUserID,
		TenantId:     tenantID,
		Reason:       reason,
	}

	if durationSecs > 0 {
		pbReq.Duration = durationpb.New(time.Duration(durationSecs) * time.Second)
	}

	resp, err := client.StartImpersonation(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleStartImpersonation")
	}

	return convertProtoImpersonationSessionToSDK(resp), nil
}

// handleEndImpersonation handles EndImpersonation requests.
func (h *iamHandler) handleEndImpersonation(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleEndImpersonation", "invalid request type")
	}

	sessionID, _ := getString(reqMap, "session_id")

	pbReq := &iampb.EndImpersonationRequest{
		SessionId: sessionID,
	}

	_, err := client.EndImpersonation(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleEndImpersonation")
	}

	// Return nil to indicate success - the SDK client accepts nil response.
	return nil, nil
}

// handleGetActiveImpersonations handles GetActiveImpersonations requests.
func (h *iamHandler) handleGetActiveImpersonations(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		// Empty request is valid for listing all active impersonations.
		reqMap = make(map[string]interface{})
	}

	adminUserID, _ := getString(reqMap, "admin_user_id")

	pbReq := &iampb.GetActiveImpersonationsRequest{
		AdminUserId: adminUserID,
	}

	resp, err := client.GetActiveImpersonations(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetActiveImpersonations")
	}

	sessions := make([]iam.ImpersonationSession, 0, len(resp.Sessions))
	for _, s := range resp.Sessions {
		if converted := convertProtoImpersonationSessionToSDK(s); converted != nil {
			sessions = append(sessions, *converted)
		}
	}

	return &iam.ListImpersonationsResponse{
		Sessions:   sessions,
		TotalCount: len(sessions),
	}, nil
}

// assignmentConstraintsFromProto returns the stored limits of a as SDK
// constraints, nil when it has none.
func assignmentConstraintsFromProto(a *iampb.AdminAssignment) *iam.AdminConstraints {
	if len(a.DeniedPermissions) == 0 && len(a.ResourceScopes) == 0 {
		return nil
	}
	constraints := &iam.AdminConstraints{DeniedOperations: a.DeniedPermissions}
	for _, scope := range a.ResourceScopes {
		constraints.ResourceFilters = append(constraints.ResourceFilters, iam.ResourceFilter{
			Type:    scope.GetResourceType(),
			Pattern: scope.GetResourcePattern(),
		})
	}
	return constraints
}

// convertProtoAdminAssignmentToSDK converts a protobuf AdminAssignment to SDK AdminAssignment.
func convertProtoAdminAssignmentToSDK(a *iampb.AdminAssignment) *iam.AdminAssignment {
	if a == nil {
		return nil
	}

	resp := &iam.AdminAssignment{
		ID:          a.Id,
		AdminID:     a.UserId,
		TenantID:    "",
		Scope:       iam.AdminScope(a.AdminRole),
		Permissions: a.Permissions,
		RoleID:      "",
		Status:      iam.AdminAssignmentStatusActive,
		Active:      a.Active,
		RequiresMFA: false,
		CreatedBy:   a.GrantedBy,
		Metadata:    a.Metadata,
		Constraints: assignmentConstraintsFromProto(a),
	}

	// Set tenant ID from tenant IDs list if available.
	if len(a.TenantIds) > 0 {
		resp.TenantID = a.TenantIds[0]
	}

	// Set status based on active flag.
	if !a.Active {
		resp.Status = iam.AdminAssignmentStatusSuspended
	}

	if a.ExpiresAt != nil {
		resp.ExpiresAt = a.ExpiresAt.AsTime()
	}
	if a.GrantedAt != nil {
		resp.CreatedAt = a.GrantedAt.AsTime()
		resp.UpdatedAt = a.GrantedAt.AsTime()
	}
	if a.LastUsedAt != nil {
		resp.LastUsedAt = a.LastUsedAt.AsTime()
	}

	return resp
}

// convertProtoImpersonationSessionToSDK converts a protobuf ImpersonationSession to SDK ImpersonationSession.
func convertProtoImpersonationSessionToSDK(s *iampb.ImpersonationSession) *iam.ImpersonationSession {
	if s == nil {
		return nil
	}

	resp := &iam.ImpersonationSession{
		ID:           s.Id,
		AdminID:      s.AdminUserId,
		TargetUserID: s.TargetUserId,
		TenantID:     s.TenantId,
		Reason:       s.Reason,
		Active:       true,
	}

	if s.StartedAt != nil {
		resp.StartedAt = s.StartedAt.AsTime()
	}
	if s.ExpiresAt != nil {
		resp.ExpiresAt = s.ExpiresAt.AsTime()
	}
	if s.EndedAt != nil {
		resp.EndedAt = s.EndedAt.AsTime()
		resp.Active = false
	}

	return resp
}

// protoTimestampPtr converts a time.Time pointer to protobuf Timestamp.
func protoTimestampPtr(t *time.Time) *timestamppb.Timestamp {
	if t == nil || t.IsZero() {
		return nil
	}
	return timestamppb.New(*t)
}
