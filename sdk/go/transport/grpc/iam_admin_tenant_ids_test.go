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
	"reflect"
	"testing"

	"google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// recordingAdminAssignmentClient records the admin assignment requests that
// reach the wire.
type recordingAdminAssignmentClient struct {
	iampb.IAMServiceClient
	create *iampb.CreateAdminAssignmentRequest
	update *iampb.UpdateAdminAssignmentRequest
}

func (c *recordingAdminAssignmentClient) CreateAdminAssignment(_ context.Context, in *iampb.CreateAdminAssignmentRequest, _ ...grpc.CallOption) (*iampb.AdminAssignment, error) {
	c.create = in
	return &iampb.AdminAssignment{Id: "a1", UserId: in.UserId, TenantIds: in.TenantIds}, nil
}

func (c *recordingAdminAssignmentClient) UpdateAdminAssignment(_ context.Context, in *iampb.UpdateAdminAssignmentRequest, _ ...grpc.CallOption) (*iampb.AdminAssignment, error) {
	c.update = in
	return &iampb.AdminAssignment{Id: in.Id, TenantIds: in.TenantIds}, nil
}

func TestIAMHandler_AdminAssignment_CarriesTenantIDs(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		client := &recordingAdminAssignmentClient{}
		req := &iam.CreateAdminAssignmentRequest{AdminID: "1", RoleID: "tenant_admin", GrantedBy: "a", TenantIDs: []string{"t1"}}
		if _, err := (&iamHandler{}).handleCreateAdminAssignment(context.Background(), client, req); err != nil {
			t.Fatalf("handleCreateAdminAssignment() = %v", err)
		}
		if client.create == nil || !reflect.DeepEqual(client.create.TenantIds, []string{"t1"}) {
			t.Fatalf("tenant_ids did not reach the wire on create: %v", client.create)
		}
	})

	t.Run("update", func(t *testing.T) {
		client := &recordingAdminAssignmentClient{}
		req := map[string]interface{}{
			"assignment_id": "a1",
			"update":        map[string]interface{}{"tenant_ids": []interface{}{"t2"}},
		}
		if _, err := (&iamHandler{}).handleUpdateAdminAssignment(context.Background(), client, req); err != nil {
			t.Fatalf("handleUpdateAdminAssignment() = %v", err)
		}
		if client.update == nil || !reflect.DeepEqual(client.update.TenantIds, []string{"t2"}) {
			t.Fatalf("tenant_ids did not reach the wire on update: %v", client.update)
		}
	})
}
