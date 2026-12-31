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
	"math"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	iamcore "github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/tenantsettings"
)

// handleCreateUser handles CreateUser requests.
// createUserHandle turns the handle a caller sent into the one the server
// accepts, mirroring mapUserCreateRequest in the REST SDK so a create over
// gRPC stores the same handle as over REST. The CLI sends the email as the
// handle: keep the part before "@" when there is one, then replace "." with
// "_". An empty handle stays empty, so the server derives it from the email.
func createUserHandle(username string) string {
	if idx := strings.Index(username, "@"); idx > 0 {
		username = username[:idx]
	}
	return strings.ReplaceAll(username, ".", "_")
}

func (h *iamHandler) handleCreateUser(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleCreateUser", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	requestData, _ := getMap(reqMap, "request")

	email, _ := getString(requestData, "email")
	username, _ := getString(requestData, "username")
	username = createUserHandle(username)
	displayName, _ := getString(requestData, "display_name")
	roles, _ := getStringSlice(requestData, "roles")
	metadata, _ := getStringMap(requestData, "metadata")
	authMethods, _ := getStringSlice(requestData, "auth_methods")
	lifecycle, _ := getString(requestData, "lifecycle")
	inviteExpiryHours, _ := getInt(requestData, "invite_expiry_hours")

	pbReq := &iampb.CreateUserRequest{
		TenantId:          tenantID,
		Email:             email,
		Username:          username,
		Name:              displayName,
		Roles:             roles,
		Attributes:        metadata,
		AuthMethods:       authMethods,
		Lifecycle:         lifecycle,
		InviteExpiryHours: int32(inviteExpiryHours),
	}

	// Use the handle as the display name when none was given. The handle
	// itself now travels in its own field; folding it into Name and sending
	// nothing else is what used to discard it, so a create of ("alice",
	// "Alice Smith") stored the display name as the handle and could not be
	// found as "alice".
	if pbReq.Name == "" {
		pbReq.Name = username
	}

	resp, err := client.CreateUser(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleCreateUser")
	}

	return convertProtoUserToSDK(resp), nil
}

// handleGetUser handles GetUser requests.
func (h *iamHandler) handleGetUser(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetUser", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")

	pbReq := &iampb.GetUserRequest{
		TenantId: tenantID,
		UserId:   userID,
	}

	resp, err := client.GetUser(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetUser")
	}

	return convertProtoUserToSDK(resp), nil
}

// handleGetUserByEmail handles User.GetByEmail requests. The server's GetUser
// resolves an id containing "@" by an exact, tenant-scoped email lookup
// (IAMServiceAdapter.GetUser), so this is the same RPC, and the same
// authorization, as User.Get.
func (h *iamHandler) handleGetUserByEmail(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetUserByEmail", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	email, _ := getString(reqMap, "email")
	if email == "" {
		return nil, errors.NewInvalidInput("handleGetUserByEmail", "email is required")
	}
	// GetUser treats an id without "@" as a numeric user ID, so a non-email
	// must never reach it: GetByEmail("30001") would return user 30001.
	if !strings.Contains(email, "@") {
		return nil, errors.NewInvalidInput("handleGetUserByEmail", "email must contain @")
	}

	resp, err := client.GetUser(ctx, &iampb.GetUserRequest{TenantId: tenantID, UserId: email})
	if err != nil {
		return nil, convertGRPCError(err, "handleGetUserByEmail")
	}

	return convertProtoUserToSDK(resp), nil
}

// handleFindUserByUsername handles User.FindByUsername requests through the
// tenant-scoped GetUserByUsername RPC, which carries GetUser's authorization.
func (h *iamHandler) handleFindUserByUsername(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleFindUserByUsername", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	username, _ := getString(reqMap, "username")
	if username == "" {
		return nil, errors.NewInvalidInput("handleFindUserByUsername", "username is required")
	}

	resp, err := client.GetUserByUsername(ctx, &iampb.GetUserByUsernameRequest{TenantId: tenantID, Username: username})
	if err != nil {
		return nil, convertGRPCError(err, "handleFindUserByUsername")
	}

	return convertProtoUserToSDK(resp), nil
}

// handleUpdateUser handles UpdateUser requests.
func (h *iamHandler) handleUpdateUser(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleUpdateUser", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")
	requestData, _ := getMap(reqMap, "request")

	email, _ := getString(requestData, "email")
	username, _ := getString(requestData, "username")
	displayName, _ := getString(requestData, "display_name")
	roles, _ := getStringSlice(requestData, "roles")
	metadata, _ := getStringMap(requestData, "metadata")
	lifecycle, _ := getString(requestData, "lifecycle")

	pbReq := &iampb.UpdateUserRequest{
		TenantId:   tenantID,
		UserId:     userID,
		Email:      email,
		Username:   username,
		Name:       displayName,
		Roles:      roles,
		Attributes: metadata,
		Lifecycle:  lifecycle,
	}
	// The wrapper is sent only when the caller supplied the field, so an
	// explicit empty list reaches the server as a clear rather than as silence.
	if raw, present := requestData["auth_methods"]; present && raw != nil {
		values, _ := getStringSlice(requestData, "auth_methods")
		if values == nil {
			values = []string{}
		}
		pbReq.AuthMethods = &iampb.AuthMethodsUpdate{Values: values}
	}

	resp, err := client.UpdateUser(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleUpdateUser")
	}

	return convertProtoUserToSDK(resp), nil
}

// handleApproveUser activates a pending account through the ApproveUser RPC,
// which carries REST's users:enable grant rather than UpdateUser's rights.
func (h *iamHandler) handleApproveUser(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleApproveUser", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")

	_, err := client.ApproveUser(ctx, &iampb.ApproveUserRequest{
		TenantId: tenantID,
		UserId:   userID,
	})
	if err != nil {
		return nil, convertGRPCError(err, "handleApproveUser")
	}

	return nil, nil
}

// handleDeleteUser handles DeleteUser requests.
func (h *iamHandler) handleDeleteUser(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleDeleteUser", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")

	pbReq := &iampb.DeleteUserRequest{
		TenantId: tenantID,
		UserId:   userID,
	}

	_, err := client.DeleteUser(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleDeleteUser")
	}

	// Return nil to indicate success.
	return nil, nil
}

// defaultListUsersPageSize is the page size of a user List that names none, the server's own default.
const defaultListUsersPageSize = 100

// maxListUsersPageSize keeps the lookahead request (pageSize+1) inside the int32 Limit.
const maxListUsersPageSize = math.MaxInt32 - 1

// handleListUsers handles ListUsers requests.
func (h *iamHandler) handleListUsers(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleListUsers", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	requestData, _ := getMap(reqMap, "request")

	pageSize, _ := getInt(requestData, "page_size")
	if pageSize <= 0 {
		pageSize = defaultListUsersPageSize
	}
	if pageSize > maxListUsersPageSize {
		pageSize = maxListUsersPageSize
	}
	roleID, _ := getString(requestData, "role_id")
	offset, err := iamPageOffset("handleListUsers", requestData)
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.ListUsersRequest{
		TenantId: tenantID,
		// One row past the page tells whether another page follows; the
		// server's Total counts only the rows it returned.
		Limit:  int32(pageSize + 1),
		Offset: offset,
		Role:   roleID,
	}

	resp, err := client.ListUsers(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleListUsers")
	}

	page := resp.Users
	hasMore := len(page) > pageSize
	if hasMore {
		page = page[:pageSize]
	}

	users := make([]iam.User, 0, len(page))
	for _, u := range page {
		if converted := convertProtoUserToSDK(u); converted != nil {
			users = append(users, *converted)
		}
	}

	// The server's total counts the whole matching listing (the production
	// adapter counts every page), so it is authoritative: a total equal to
	// the lookahead result's length is a real count, not the page's rows.
	total := int(resp.Total)
	pagination := iam.PaginationInfo{
		TotalCount: total,
		PageSize:   pageSize,
	}
	if hasMore {
		pagination.NextPageToken = strconv.Itoa(int(offset) + pageSize)
		pagination.HasMore = true
	}

	return &iam.ListUsersResponse{
		Users:      users,
		Pagination: pagination,
	}, nil
}

// iamPageOffset decodes the page_token (a decimal offset) the list calls carry.
func iamPageOffset(op string, m map[string]interface{}) (int32, error) {
	token, _ := getString(m, "page_token")
	if token == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(token, 10, 32)
	if err != nil || n < 0 {
		return 0, errors.NewInvalidInput(op, "invalid page token")
	}
	return int32(n), nil
}

// iamPagination builds the page info, with a next token while items remain.
func iamPagination(offset int32, pageSize, returned int, total int32) iam.PaginationInfo {
	p := iam.PaginationInfo{TotalCount: int(total), PageSize: pageSize}
	next := int(offset) + returned
	if returned > 0 && next < int(total) {
		p.NextPageToken = strconv.Itoa(next)
		p.HasMore = true
	}
	return p
}

// handleAssignRole handles AssignRole requests.
func (h *iamHandler) handleAssignRole(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleAssignRole", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")
	roleID, _ := getString(reqMap, "role_id")

	pbReq := &iampb.AssignRoleRequest{
		TenantId: tenantID,
		UserId:   userID,
		Role:     roleID,
	}

	_, err := client.AssignRole(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleAssignRole")
	}

	return nil, nil
}

// handleRevokeRole handles RevokeRole requests.
func (h *iamHandler) handleRevokeRole(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleRevokeRole", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")
	roleID, _ := getString(reqMap, "role_id")

	pbReq := &iampb.RevokeRoleRequest{
		TenantId: tenantID,
		UserId:   userID,
		Role:     roleID,
	}

	_, err := client.RevokeRole(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleRevokeRole")
	}

	return nil, nil
}

// tenantSettingsToProto maps the display_name and settings of a tenant create
// or update to the fields of the settings message. The scalars are optional:
// only what the caller set is sent, so an update leaves the rest unchanged,
// and nil is returned when nothing is set. An entry that is not a setting of
// its own is sent as a named network.
func tenantSettingsToProto(request map[string]interface{}) (*iampb.TenantSettings, error) {
	// getStringMap leaves out a value that is not a string: refuse it here.
	if raw, ok := request["settings"].(map[string]interface{}); ok {
		for key, value := range raw {
			if _, isString := value.(string); !isString {
				return nil, &tenantsettings.RefusedError{Setting: key, Reason: "the value is not a string"}
			}
		}
	}
	displayName, _ := getString(request, "display_name")
	settings, _ := getStringMap(request, "settings")
	values, err := tenantsettings.Parse(displayName, settings)
	if err != nil {
		return nil, err
	}
	if values.IsZero() {
		return nil, nil
	}
	return &iampb.TenantSettings{
		MaxUsers:      values.MaxUsers,
		MfaRequired:   values.MFARequired,
		DisplayName:   values.DisplayName,
		NamedNetworks: values.NamedNetworks,
	}, nil
}

// handleCreateTenant handles CreateTenant requests.
func (h *iamHandler) handleCreateTenant(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleCreateTenant", "invalid request type")
	}

	// The gRPC wire has no description or metadata: refuse them rather
	// than drop them silently (#3524).
	description, _ := getString(reqMap, "description")
	metadata, _ := getMap(reqMap, "metadata")
	if err := iamcore.CheckTenantFieldsStored(description != "", len(metadata) > 0, false); err != nil {
		return nil, err
	}

	id, _ := getString(reqMap, "id")
	name, _ := getString(reqMap, "name")
	isolationType, _ := getString(reqMap, "isolation_type")
	settings, err := tenantSettingsToProto(reqMap)
	if err != nil {
		return nil, err
	}

	engineQuotas, err := engineQuotasToProto(reqMap["engine_quotas"])
	if err != nil {
		return nil, err
	}
	engineEntitlements, err := engineEntitlementsToProto(reqMap["engine_entitlements"])
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.CreateTenantRequest{
		Id:                 id,
		Name:               name,
		Settings:           settings,
		IsolationType:      isolationType,
		EngineQuotas:       engineQuotas,
		EngineEntitlements: engineEntitlements,
	}

	resp, err := client.CreateTenant(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleCreateTenant")
	}

	return convertProtoTenantToSDK(resp), nil
}

// handleGetTenant handles GetTenant requests.
func (h *iamHandler) handleGetTenant(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetTenant", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")

	pbReq := &iampb.GetTenantRequest{
		Id: tenantID,
	}

	resp, err := client.GetTenant(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetTenant")
	}

	return convertProtoTenantToSDK(resp), nil
}

// handleUpdateTenant handles UpdateTenant requests.
func (h *iamHandler) handleUpdateTenant(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleUpdateTenant", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	requestData, _ := getMap(reqMap, "request")

	// The gRPC wire has no description, metadata or status: refuse them
	// rather than drop them silently (#1518).
	description, _ := getString(requestData, "description")
	metadata, _ := getMap(requestData, "metadata")
	if err := iamcore.CheckTenantFieldsStored(description != "", len(metadata) > 0, requestData["status"] != nil); err != nil {
		return nil, err
	}

	// display_name is the tenant's display name, not its name: it travels
	// in settings.display_name and the server leaves the name alone (#1518).
	settings, err := tenantSettingsToProto(requestData)
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.UpdateTenantRequest{Id: tenantID, Settings: settings}

	resp, err := client.UpdateTenant(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleUpdateTenant")
	}

	return convertProtoTenantToSDK(resp), nil
}

// handleDeleteTenant handles DeleteTenant requests.
func (h *iamHandler) handleDeleteTenant(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleDeleteTenant", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")

	pbReq := &iampb.DeleteTenantRequest{
		Id: tenantID,
	}

	_, err := client.DeleteTenant(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleDeleteTenant")
	}

	return nil, nil
}

func (h *iamHandler) handleProvisionTenant(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleProvisionTenant", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	if tenantID == "" {
		return nil, errors.NewInvalidInput("handleProvisionTenant", "tenant_id is required")
	}
	name, _ := getString(reqMap, "name")
	isolationType, _ := getString(reqMap, "isolation_type")
	adminUsername, _ := getString(reqMap, "admin_username")
	adminEnrollment, _ := getString(reqMap, "admin_enrollment")
	adminCSRPEM, _ := getString(reqMap, "admin_csr_pem")
	inviteExpiryHours, _ := getInt(reqMap, "invite_expiry_hours")

	resp, err := client.ProvisionTenant(ctx, &iampb.ProvisionTenantRequest{
		TenantId:          tenantID,
		Name:              name,
		IsolationType:     isolationType,
		AdminUsername:     adminUsername,
		AdminEnrollment:   adminEnrollment,
		AdminCsrPem:       adminCSRPEM,
		InviteExpiryHours: int32(inviteExpiryHours),
	})
	if err != nil {
		return nil, convertGRPCError(err, "handleProvisionTenant")
	}

	out := &iam.ProvisionTenantResponse{
		TenantID:            resp.TenantId,
		AdminUserID:         resp.AdminUserId,
		AdminUsername:       resp.AdminUsername,
		AdminRoleID:         resp.AdminRoleId,
		AdminPending:        resp.AdminPending,
		AdminCertPEM:        resp.AdminCertPem,
		AdminCertThumbprint: resp.AdminCertThumbprint,
		InviteToken:         resp.InviteToken,
	}
	if resp.InviteExpiresAt != nil {
		expiresAt := resp.InviteExpiresAt.AsTime()
		out.InviteExpiresAt = &expiresAt
	}
	if resp.Timestamp != nil {
		out.Timestamp = resp.Timestamp.AsTime()
	}
	return out, nil
}

// handleListTenants handles ListTenants requests.
func (h *iamHandler) handleListTenants(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleListTenants", "invalid request type")
	}

	pageSize, _ := getInt(reqMap, "page_size")
	offset, err := iamPageOffset("handleListTenants", reqMap)
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.ListTenantsRequest{
		Limit:  int32(pageSize),
		Offset: offset,
	}

	resp, err := client.ListTenants(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleListTenants")
	}

	tenants := make([]iam.Tenant, 0, len(resp.Tenants))
	for _, t := range resp.Tenants {
		if converted := convertProtoTenantToSDK(t); converted != nil {
			tenants = append(tenants, *converted)
		}
	}

	return &iam.ListTenantsResponse{
		Tenants:    tenants,
		Pagination: iamPagination(offset, pageSize, len(resp.Tenants), resp.Total),
	}, nil
}

// handleCreateRole handles CreateRole requests.
func (h *iamHandler) handleCreateRole(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleCreateRole", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	requestData, _ := getMap(reqMap, "request")

	id, _ := getString(requestData, "id")
	name, _ := getString(requestData, "name")
	description, _ := getString(requestData, "description")
	permissions, _ := getStringSlice(requestData, "permissions")

	pbReq := &iampb.CreateRoleRequest{
		TenantId:    tenantID,
		Id:          id,
		Name:        name,
		Description: description,
		Permissions: permissions,
	}

	resp, err := client.CreateRole(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleCreateRole")
	}

	return convertProtoRoleToSDK(resp), nil
}

// handleGetRole handles GetRole requests.
func (h *iamHandler) handleGetRole(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetRole", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	roleID, _ := getString(reqMap, "role_id")

	pbReq := &iampb.GetRoleRequest{
		TenantId: tenantID,
		RoleId:   roleID,
	}

	resp, err := client.GetRole(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetRole")
	}

	return convertProtoRoleToSDK(resp), nil
}

// handleGetRoleByName handles GetRoleByName requests.
func (h *iamHandler) handleGetRoleByName(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetRoleByName", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	name, _ := getString(reqMap, "name")

	pbReq := &iampb.GetRoleByNameRequest{
		TenantId: tenantID,
		Name:     name,
	}

	resp, err := client.GetRoleByName(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetRoleByName")
	}

	return convertProtoRoleToSDK(resp), nil
}

// handleUpdateRole handles UpdateRole requests.
func (h *iamHandler) handleUpdateRole(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleUpdateRole", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	roleID, _ := getString(reqMap, "role_id")
	requestData, _ := getMap(reqMap, "request")

	name, _ := getString(requestData, "name")
	if name == "" {
		name, _ = getString(requestData, "display_name")
	}
	description, _ := getString(requestData, "description")
	permissions, _ := getStringSlice(requestData, "permissions")

	pbReq := &iampb.UpdateRoleRequest{
		TenantId:    tenantID,
		RoleId:      roleID,
		Name:        name,
		Description: description,
		Permissions: permissions,
	}

	resp, err := client.UpdateRole(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleUpdateRole")
	}

	return convertProtoRoleToSDK(resp), nil
}

// handleDeleteRole handles DeleteRole requests.
func (h *iamHandler) handleDeleteRole(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleDeleteRole", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	roleID, _ := getString(reqMap, "role_id")

	pbReq := &iampb.DeleteRoleRequest{
		TenantId: tenantID,
		RoleId:   roleID,
	}

	_, err := client.DeleteRole(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleDeleteRole")
	}

	return nil, nil
}

// handleListRoles handles ListRoles requests.
func (h *iamHandler) handleListRoles(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleListRoles", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	requestData, _ := getMap(reqMap, "request")

	pageSize, _ := getInt(requestData, "page_size")
	offset, err := iamPageOffset("handleListRoles", requestData)
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.ListRolesRequest{
		TenantId: tenantID,
		Limit:    int32(pageSize),
		Offset:   offset,
	}

	resp, err := client.ListRoles(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleListRoles")
	}

	roles := make([]iam.Role, 0, len(resp.Roles))
	for _, r := range resp.Roles {
		if converted := convertProtoRoleToSDK(r); converted != nil {
			roles = append(roles, *converted)
		}
	}

	return &iam.ListRolesResponse{
		Roles:      roles,
		Pagination: iamPagination(offset, pageSize, len(resp.Roles), resp.Total),
	}, nil
}

// handleReconcileRoles handles ReconcileRoles requests.
func (h *iamHandler) handleReconcileRoles(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleReconcileRoles", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")

	pbReq := &iampb.ReconcileRolesRequest{
		TenantId: tenantID,
	}

	resp, err := client.ReconcileRoles(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleReconcileRoles")
	}

	return convertProtoReconcileRolesToSDK(resp), nil
}

// Conversion helpers.

// convertProtoUserToSDK converts a protobuf User to SDK User.
func convertProtoUserToSDK(u *iampb.User) *iam.User {
	if u == nil {
		return nil
	}

	resp := &iam.User{
		ID:          u.Id,
		TenantID:    u.TenantId,
		Email:       u.Email,
		Username:    u.Username,
		DisplayName: u.Name,
		Roles:       u.Roles,
		AuthMethods: u.AuthMethods,
		Lifecycle:   u.Lifecycle,
		InviteToken: u.InviteToken,
		InviteURL:   u.InviteUrl,
	}

	if u.InviteExpiresAt != nil {
		t := u.InviteExpiresAt.AsTime()
		resp.InviteExpiresAt = &t
	}

	if len(u.Attributes) > 0 {
		resp.Metadata = u.Attributes
	}

	if u.CreatedAt != nil {
		resp.CreatedAt = u.CreatedAt.AsTime()
	}
	if u.UpdatedAt != nil {
		resp.UpdatedAt = u.UpdatedAt.AsTime()
	}
	if u.LastAuth != nil {
		t := u.LastAuth.AsTime()
		resp.LastLoginAt = &t
	}

	return resp
}

// convertProtoTenantToSDK converts a protobuf Tenant to SDK Tenant.
func convertProtoTenantToSDK(t *iampb.Tenant) *iam.Tenant {
	if t == nil {
		return nil
	}

	resp := &iam.Tenant{
		ID:          t.Id,
		Name:        t.Name,
		DisplayName: t.GetSettings().GetDisplayName(),
	}

	if t.Settings != nil {
		resp.Settings = tenantsettings.Format(
			int(t.Settings.GetMaxUsers()), t.Settings.GetMfaRequired(), t.Settings.NamedNetworks)
	}

	if t.CreatedAt != nil {
		resp.CreatedAt = t.CreatedAt.AsTime()
	}
	if t.UpdatedAt != nil {
		resp.UpdatedAt = t.UpdatedAt.AsTime()
	}

	return resp
}

// convertProtoRoleToSDK converts a protobuf Role to SDK Role.
func convertProtoRoleToSDK(r *iampb.Role) *iam.Role {
	if r == nil {
		return nil
	}

	resp := &iam.Role{
		ID:                 r.Id,
		TenantID:           r.TenantId,
		Name:               r.Name,
		Description:        r.Description,
		Permissions:        r.Permissions,
		RetiredPermissions: r.RetiredPermissions,
	}

	if r.CreatedAt != nil {
		resp.CreatedAt = r.CreatedAt.AsTime()
	}
	if r.UpdatedAt != nil {
		resp.UpdatedAt = r.UpdatedAt.AsTime()
	}

	return resp
}

// convertProtoReconcileRolesToSDK converts a protobuf ReconcileRolesResponse
// to its SDK form. Only the roles that changed are carried, so an empty roles
// slice with Changed false is the ordinary no-drift answer.
func convertProtoReconcileRolesToSDK(r *iampb.ReconcileRolesResponse) *iam.ReconcileRolesResponse {
	if r == nil {
		return nil
	}

	roles := make([]iam.RoleReconcileResult, 0, len(r.Roles))
	for _, result := range r.Roles {
		if result == nil {
			continue
		}
		roles = append(roles, iam.RoleReconcileResult{
			RoleID:  result.RoleId,
			Name:    result.Name,
			Created: result.Created,
			Added:   result.Added,
			Removed: result.Removed,
		})
	}

	return &iam.ReconcileRolesResponse{
		TenantID: r.TenantId,
		Roles:    roles,
		Changed:  r.Changed,
	}
}

// protoTimestamp converts a time.Time to protobuf Timestamp.
func protoTimestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}
