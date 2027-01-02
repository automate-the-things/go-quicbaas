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

package grpc

import (
	"context"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// roleBindingIAMServer keeps one tenant's user role bindings the way the
// server does: a blank binding tenant is the request's tenant, a duplicate
// add is AlreadyExists, an absent remove NotFound, a foreign binding tenant
// PermissionDenied. It records the last request it saw.
type roleBindingIAMServer struct {
	iampb.UnimplementedIAMServiceServer

	mu       sync.Mutex
	bindings map[string][]*iampb.UserRoleBinding // key: user id
	lastAdd  *iampb.AddUserRoleBindingRequest
	lastRm   *iampb.RemoveUserRoleBindingRequest
	lastList *iampb.ListUserRoleBindingsRequest
}

func (s *roleBindingIAMServer) ListUserRoleBindings(_ context.Context, req *iampb.ListUserRoleBindingsRequest) (*iampb.ListUserRoleBindingsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastList = req
	have, ok := s.bindings[req.UserId]
	if !ok {
		return nil, status.Error(codes.NotFound, "user not found")
	}
	return &iampb.ListUserRoleBindingsResponse{RoleBindings: have}, nil
}

func (s *roleBindingIAMServer) bound(tenant, bindingTenant string) (string, error) {
	if bindingTenant == "" {
		return tenant, nil
	}
	if bindingTenant != tenant {
		return "", status.Error(codes.PermissionDenied, "cross-tenant binding")
	}
	return bindingTenant, nil
}

func (s *roleBindingIAMServer) AddUserRoleBinding(_ context.Context, req *iampb.AddUserRoleBindingRequest) (*iampb.AddUserRoleBindingResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastAdd = req
	tenant, err := s.bound(req.TenantId, req.BindingTenantId)
	if err != nil {
		return nil, err
	}
	have, ok := s.bindings[req.UserId]
	if !ok {
		return nil, status.Error(codes.NotFound, "user not found")
	}
	for _, b := range have {
		if b.RoleId == req.RoleId && b.TenantId == tenant {
			return nil, status.Error(codes.AlreadyExists, "role binding already bound")
		}
	}
	s.bindings[req.UserId] = append(have, &iampb.UserRoleBinding{RoleId: req.RoleId, TenantId: tenant})
	return &iampb.AddUserRoleBindingResponse{Success: true}, nil
}

func (s *roleBindingIAMServer) RemoveUserRoleBinding(_ context.Context, req *iampb.RemoveUserRoleBindingRequest) (*iampb.RemoveUserRoleBindingResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastRm = req
	tenant, err := s.bound(req.TenantId, req.BindingTenantId)
	if err != nil {
		return nil, err
	}
	have, ok := s.bindings[req.UserId]
	if !ok {
		return nil, status.Error(codes.NotFound, "user not found")
	}
	for i, b := range have {
		if b.RoleId == req.RoleId && b.TenantId == tenant {
			s.bindings[req.UserId] = append(have[:i:i], have[i+1:]...)
			return &iampb.RemoveUserRoleBindingResponse{Success: true}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "role binding not bound")
}

func newRoleBindingTransport(t *testing.T) (*roleBindingIAMServer, *Transport) {
	t.Helper()
	backend := &roleBindingIAMServer{bindings: map[string][]*iampb.UserRoleBinding{
		"30001": {{RoleId: "viewer", TenantId: "acme"}},
		"30002": nil,
	}}
	srv := newHandlerServer(t, func(s *grpc.Server) {
		iampb.RegisterIAMServiceServer(s, backend)
	})
	return backend, &Transport{cfg: &transport.Config{Timeout: 5 * time.Second}, conn: srv.dial(t)}
}

func TestUserRoleBindingClient_GRPC_ListAddRemove(t *testing.T) {
	backend, tr := newRoleBindingTransport(t)
	c := iam.NewUserRoleBindingClient(tr)
	ctx := context.Background()

	got, err := c.List(ctx, "acme", "30001")
	if err != nil {
		t.Fatalf("List() = %v", err)
	}
	if len(got) != 1 || got[0].RoleID != "viewer" || got[0].TenantID != "acme" {
		t.Fatalf("List() = %+v, want [viewer@acme]", got)
	}
	if backend.lastList.TenantId != "acme" || backend.lastList.UserId != "30001" {
		t.Fatalf("list request = %+v", backend.lastList)
	}

	if err := c.Add(ctx, "acme", "30001", iam.RoleBinding{RoleID: "editor"}); err != nil {
		t.Fatalf("Add() = %v", err)
	}
	if backend.lastAdd.RoleId != "editor" || backend.lastAdd.BindingTenantId != "" || backend.lastAdd.TenantId != "acme" {
		t.Fatalf("add request = %+v", backend.lastAdd)
	}
	err = c.Add(ctx, "acme", "30001", iam.RoleBinding{RoleID: "editor", TenantID: "acme"})
	if errors.Code(err) != errors.CodeAlreadyExists {
		t.Fatalf("duplicate Add() = %v, want AlreadyExists", err)
	}
	if backend.lastAdd.BindingTenantId != "acme" {
		t.Fatalf("add binding tenant = %q, want acme", backend.lastAdd.BindingTenantId)
	}

	got, err = c.List(ctx, "acme", "30001")
	if err != nil || len(got) != 2 || got[1].RoleID != "editor" || got[1].TenantID != "acme" {
		t.Fatalf("List() after Add = %+v, %v", got, err)
	}

	if err := c.Remove(ctx, "acme", "30001", iam.RoleBinding{RoleID: "viewer"}); err != nil {
		t.Fatalf("Remove() = %v", err)
	}
	if backend.lastRm.RoleId != "viewer" || backend.lastRm.UserId != "30001" {
		t.Fatalf("remove request = %+v", backend.lastRm)
	}
	if err := c.Remove(ctx, "acme", "30001", iam.RoleBinding{RoleID: "viewer"}); !errors.IsNotFound(err) {
		t.Fatalf("absent Remove() = %v, want NotFound", err)
	}

	got, err = c.List(ctx, "acme", "30001")
	if err != nil || len(got) != 1 || got[0].RoleID != "editor" {
		t.Fatalf("List() after Remove = %+v, %v", got, err)
	}
}

func TestUserRoleBindingClient_GRPC_EmptyListIsNonNil(t *testing.T) {
	_, tr := newRoleBindingTransport(t)
	got, err := iam.NewUserRoleBindingClient(tr).List(context.Background(), "acme", "30002")
	if err != nil {
		t.Fatalf("List() = %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("List() = %#v, want a non-nil empty list", got)
	}
}

func TestUserRoleBindingClient_GRPC_Errors(t *testing.T) {
	_, tr := newRoleBindingTransport(t)
	c := iam.NewUserRoleBindingClient(tr)
	ctx := context.Background()

	if _, err := c.List(ctx, "acme", "39999"); !errors.IsNotFound(err) {
		t.Fatalf("unknown user List() = %v, want NotFound", err)
	}
	if err := c.Add(ctx, "acme", "30001", iam.RoleBinding{RoleID: "editor", TenantID: "other"}); !errors.IsForbidden(err) {
		t.Fatalf("foreign binding tenant Add() = %v, want Forbidden", err)
	}
	if err := c.Remove(ctx, "acme", "30001", iam.RoleBinding{RoleID: "viewer", TenantID: "other"}); !errors.IsForbidden(err) {
		t.Fatalf("foreign binding tenant Remove() = %v, want Forbidden", err)
	}
}

// TestIAMHandler_UserRoleBindings_UserIDRequired checks the handler refuses a
// request without user_id before any call reaches the server.
func TestIAMHandler_UserRoleBindings_UserIDRequired(t *testing.T) {
	backend, tr := newRoleBindingTransport(t)
	h := newIAMHandler(tr.conn)
	for _, method := range []string{"ListRoleBindings", "AddRoleBinding", "RemoveRoleBinding"} {
		_, err := h.handleRequest(context.Background(), "quicbaas.IAM.User", method,
			map[string]interface{}{"tenant_id": "acme", "role_id": "editor"})
		if !errors.IsInvalidInput(err) {
			t.Fatalf("%s without user_id = %v, want InvalidInput", method, err)
		}
		if _, err := h.handleRequest(context.Background(), "quicbaas.IAM.User", method, "not-a-map"); !errors.IsInvalidInput(err) {
			t.Fatalf("%s with a bad request = %v, want InvalidInput", method, err)
		}
	}
	if backend.lastList != nil || backend.lastAdd != nil || backend.lastRm != nil {
		t.Fatal("no request may reach the server without user_id")
	}
}

// TestIAMHandler_UserRoleBindings_ReplyShape pins the reply maps the SDK
// client decodes.
func TestIAMHandler_UserRoleBindings_ReplyShape(t *testing.T) {
	_, tr := newRoleBindingTransport(t)
	h := newIAMHandler(tr.conn)
	ctx := context.Background()

	resp, err := h.handleRequest(ctx, "quicbaas.IAM.User", "ListRoleBindings",
		map[string]interface{}{"tenant_id": "acme", "user_id": "30002"})
	if err != nil {
		t.Fatalf("ListRoleBindings = %v", err)
	}
	m, ok := resp.(map[string]interface{})
	if !ok {
		t.Fatalf("ListRoleBindings reply = %T, want a map", resp)
	}
	list, ok := m["role_bindings"].([]map[string]interface{})
	if !ok || list == nil || len(list) != 0 {
		t.Fatalf("role_bindings = %#v, want a non-nil empty list", m["role_bindings"])
	}

	resp, err = h.handleRequest(ctx, "quicbaas.IAM.User", "AddRoleBinding",
		map[string]interface{}{"tenant_id": "acme", "user_id": "30002", "role_id": "editor"})
	if err != nil {
		t.Fatalf("AddRoleBinding = %v", err)
	}
	if m, ok := resp.(map[string]interface{}); !ok || m["success"] != true {
		t.Fatalf("AddRoleBinding reply = %#v, want success true", resp)
	}

	resp, err = h.handleRequest(ctx, "quicbaas.IAM.User", "ListRoleBindings",
		map[string]interface{}{"tenant_id": "acme", "user_id": "30002"})
	if err != nil {
		t.Fatalf("ListRoleBindings = %v", err)
	}
	list = resp.(map[string]interface{})["role_bindings"].([]map[string]interface{})
	if len(list) != 1 || list[0]["roleID"] != "editor" || list[0]["tenantID"] != "acme" {
		t.Fatalf("role_bindings = %#v, want [{roleID editor tenantID acme}]", list)
	}

	resp, err = h.handleRequest(ctx, "quicbaas.IAM.User", "RemoveRoleBinding",
		map[string]interface{}{"tenant_id": "acme", "user_id": "30002", "role_id": "editor"})
	if err != nil {
		t.Fatalf("RemoveRoleBinding = %v", err)
	}
	if m, ok := resp.(map[string]interface{}); !ok || m["success"] != true {
		t.Fatalf("RemoveRoleBinding reply = %#v, want success true", resp)
	}
}
