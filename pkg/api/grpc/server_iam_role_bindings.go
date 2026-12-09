package grpc

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// userRoleBindingService serves a user's tenant-scoped go-qrdb role
// bindings. It is optional: an iamService that does not implement it answers
// the role-binding RPCs with Unimplemented.
type userRoleBindingService interface {
	ListUserRoleBindings(ctx context.Context, tenantID string, userID uint64) ([]qrdbsdk.RoleBinding, error)
	AddUserRoleBinding(ctx context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error
	RemoveUserRoleBinding(ctx context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error
}

var _ userRoleBindingService = (*IAMServiceAdapter)(nil)

const userRoleBindingOp = "grpc.IAM.role_binding"

func (s *IAMServer) userRoleBindings() (userRoleBindingService, error) {
	svc, ok := s.iamService.(userRoleBindingService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "user role bindings are not supported by this server")
	}
	return svc, nil
}

// userRoleBindingTarget checks the request's tenant is the caller's and
// parses the user id. It returns the caller-resolved tenant.
func userRoleBindingTarget(ctx context.Context, tenantID, userID string) (string, uint64, error) {
	if tenantID == "" {
		return "", 0, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	tenant, err := targetTenant(ctx, "grpc.IAM", tenantID)
	if err != nil {
		return "", 0, err
	}
	if userID == "" {
		return "", 0, status.Error(codes.InvalidArgument, "user_id is required")
	}
	uid, err := parseUserID("user_id", userID)
	if err != nil {
		return "", 0, err
	}
	return tenant, uid, nil
}

// userRoleBinding builds the binding a write names. The binding tenant must
// be blank (the caller's tenant) or the caller's tenant: no transport binds
// a role in another tenant.
func userRoleBinding(ctx context.Context, tenant, roleID, bindingTenantID string) (qrdbsdk.RoleBinding, error) {
	if roleID == "" {
		return qrdbsdk.RoleBinding{}, status.Error(codes.InvalidArgument, "role_id is required")
	}
	bound, err := tenantctx.Target(tenantctx.WithTenant(ctx, tenant), userRoleBindingOp, bindingTenantID)
	if err != nil {
		return qrdbsdk.RoleBinding{}, convertIAMError(err)
	}
	return qrdbsdk.RoleBinding{RoleID: roleID, TenantID: bound}, nil
}

// ListUserRoleBindings returns the user's role bindings (users:read).
func (s *IAMServer) ListUserRoleBindings(ctx context.Context, req *iampb.ListUserRoleBindingsRequest) (*iampb.ListUserRoleBindingsResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
	}).Debug("Processing ListUserRoleBindings request")

	tenant, userID, err := userRoleBindingTarget(ctx, req.TenantId, req.UserId)
	if err != nil {
		return nil, err
	}
	svc, err := s.userRoleBindings()
	if err != nil {
		return nil, err
	}
	bindings, err := svc.ListUserRoleBindings(ctx, tenant, userID)
	if err != nil {
		return nil, convertIAMError(err)
	}
	out := make([]*iampb.UserRoleBinding, 0, len(bindings))
	for _, b := range bindings {
		out = append(out, &iampb.UserRoleBinding{RoleId: b.RoleID, TenantId: b.TenantID})
	}
	return &iampb.ListUserRoleBindingsResponse{RoleBindings: out}, nil
}

// AddUserRoleBinding binds a role to the user. It carries no grant and is
// default-denied by the authorization gate until the owner rules on one.
func (s *IAMServer) AddUserRoleBinding(ctx context.Context, req *iampb.AddUserRoleBindingRequest) (*iampb.AddUserRoleBindingResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
		"role_id":   req.RoleId,
	}).Debug("Processing AddUserRoleBinding request")

	tenant, userID, err := userRoleBindingTarget(ctx, req.TenantId, req.UserId)
	if err != nil {
		return nil, err
	}
	b, err := userRoleBinding(ctx, tenant, req.RoleId, req.BindingTenantId)
	if err != nil {
		return nil, err
	}
	svc, err := s.userRoleBindings()
	if err != nil {
		return nil, err
	}
	if err := svc.AddUserRoleBinding(ctx, tenant, userID, b); err != nil {
		return nil, convertIAMError(err)
	}
	return &iampb.AddUserRoleBindingResponse{Success: true}, nil
}

// RemoveUserRoleBinding unbinds a role from the user. It carries no grant
// and is default-denied by the authorization gate until the owner rules on
// one.
func (s *IAMServer) RemoveUserRoleBinding(ctx context.Context, req *iampb.RemoveUserRoleBindingRequest) (*iampb.RemoveUserRoleBindingResponse, error) {
	s.logger.WithFields(map[string]interface{}{
		"tenant_id": req.TenantId,
		"user_id":   req.UserId,
		"role_id":   req.RoleId,
	}).Debug("Processing RemoveUserRoleBinding request")

	tenant, userID, err := userRoleBindingTarget(ctx, req.TenantId, req.UserId)
	if err != nil {
		return nil, err
	}
	b, err := userRoleBinding(ctx, tenant, req.RoleId, req.BindingTenantId)
	if err != nil {
		return nil, err
	}
	svc, err := s.userRoleBindings()
	if err != nil {
		return nil, err
	}
	if err := svc.RemoveUserRoleBinding(ctx, tenant, userID, b); err != nil {
		return nil, convertIAMError(err)
	}
	return &iampb.RemoveUserRoleBindingResponse{Success: true}, nil
}
