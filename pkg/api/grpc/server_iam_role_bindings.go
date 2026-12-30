package grpc

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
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

// userRoleBinding builds the binding a write names in tenant, the user's.
// The binding tenant must be blank (the user's tenant) or the user's tenant:
// the write is authorized there only, so any other is refused with
// PermissionDenied before the grant recheck and any role lookup.
func userRoleBinding(tenant, roleID, bindingTenantID string) (qrdbsdk.RoleBinding, error) {
	if roleID == "" {
		return qrdbsdk.RoleBinding{}, status.Error(codes.InvalidArgument, "role_id is required")
	}
	if err := iam.CheckRoleBindingTenant(tenant, bindingTenantID); err != nil {
		return qrdbsdk.RoleBinding{}, convertIAMError(err)
	}
	return qrdbsdk.RoleBinding{RoleID: roleID, TenantID: bindingTenantID}, nil
}

// authorizeUserRoleBindingWrite rechecks the caller's stored grant of
// roles:action in the user's tenant before a binding write, as REST and MCP
// do: the interceptor checked only the token, which may still carry a grant
// revoked since it was issued.
func (s *IAMServer) authorizeUserRoleBindingWrite(ctx context.Context, tenant, action string) error {
	return s.authorizeStoredPermissions(ctx, qrdbsdk.IdentityFromContext(ctx), tenant, []string{"roles:" + action})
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

// AddUserRoleBinding binds a role to the user (roles:assign). The caller's
// stored roles:assign grant is rechecked.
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
	b, err := userRoleBinding(tenant, req.RoleId, req.BindingTenantId)
	if err != nil {
		return nil, err
	}
	svc, err := s.userRoleBindings()
	if err != nil {
		return nil, err
	}
	if err := s.authorizeUserRoleBindingWrite(ctx, tenant, "assign"); err != nil {
		return nil, err
	}
	// The caller must hold every permission the bound role grants (#2866),
	// as AssignRole: decided inside the write by a bounded service, or
	// before it otherwise.
	if bounded, ok := svc.(boundedRoleBinder); ok {
		if err := bounded.AddUserRoleBindingBounded(ctx, tenant, userID, b, s.roleGrantCheck(ctx, tenant)); err != nil {
			return nil, grantStatus(err)
		}
	} else {
		bindingTenant := b.TenantID
		if bindingTenant == "" {
			bindingTenant = tenant
		}
		defer iam.HoldRoleGrants([]string{b.RoleID})()
		if err := s.authorizeRoleIDsCeiling(ctx, bindingTenant, []string{b.RoleID}); err != nil {
			return nil, err
		}
		if err := svc.AddUserRoleBinding(ctx, tenant, userID, b); err != nil {
			return nil, convertIAMError(err)
		}
	}
	return &iampb.AddUserRoleBindingResponse{Success: true}, nil
}

// RemoveUserRoleBinding unbinds a role from the user (roles:unassign). The
// caller's stored roles:unassign grant is rechecked.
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
	b, err := userRoleBinding(tenant, req.RoleId, req.BindingTenantId)
	if err != nil {
		return nil, err
	}
	svc, err := s.userRoleBindings()
	if err != nil {
		return nil, err
	}
	if err := s.authorizeUserRoleBindingWrite(ctx, tenant, "unassign"); err != nil {
		return nil, err
	}
	if err := svc.RemoveUserRoleBinding(ctx, tenant, userID, b); err != nil {
		return nil, convertIAMError(err)
	}
	return &iampb.RemoveUserRoleBindingResponse{Success: true}, nil
}
