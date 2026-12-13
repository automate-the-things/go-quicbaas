package grpc

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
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

// userRoleBinding builds the binding a write names. The binding tenant is
// passed through as asked (blank is the user's tenant): whether the user may
// hold a binding in another tenant is go-qrdb's rule at the store.
func userRoleBinding(roleID, bindingTenantID string) (qrdbsdk.RoleBinding, error) {
	if roleID == "" {
		return qrdbsdk.RoleBinding{}, status.Error(codes.InvalidArgument, "role_id is required")
	}
	return qrdbsdk.RoleBinding{RoleID: roleID, TenantID: bindingTenantID}, nil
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

// AddUserRoleBinding binds a role to the user (roles:assign).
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
	b, err := userRoleBinding(req.RoleId, req.BindingTenantId)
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

// RemoveUserRoleBinding unbinds a role from the user (roles:unassign).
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
	b, err := userRoleBinding(req.RoleId, req.BindingTenantId)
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
