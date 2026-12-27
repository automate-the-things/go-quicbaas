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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// assignmentUpdateWire serializes an UpdateAdminAssignmentRequest field by
// field, so a test holds the bytes one version of the schema puts on the wire.
type assignmentUpdateWire []byte

func (w assignmentUpdateWire) text(field protowire.Number, value string) assignmentUpdateWire {
	return protowire.AppendString(protowire.AppendTag(w, field, protowire.BytesType), value)
}

// mask appends update_mask (field 10), whose paths are its field 1.
func (w assignmentUpdateWire) mask(paths ...string) assignmentUpdateWire {
	var mask []byte
	for _, path := range paths {
		mask = protowire.AppendString(protowire.AppendTag(mask, 1, protowire.BytesType), path)
	}
	return protowire.AppendBytes(protowire.AppendTag(w, 10, protowire.BytesType), mask)
}

// decode is what the server's codec does with the bytes.
func (w assignmentUpdateWire) decode(t *testing.T) *iampb.UpdateAdminAssignmentRequest {
	t.Helper()
	req := &iampb.UpdateAdminAssignmentRequest{}
	require.NoError(t, proto.Unmarshal(w, req))
	return req
}

// TestUpdateAdminAssignment_WireVersions: a client of the schema without
// update_mask sends active=false by leaving field 8 out, and that deactivates.
// A client that sends a mask changes what the mask names and nothing else.
func TestUpdateAdminAssignment_WireVersions(t *testing.T) {
	expiry := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	update := func(id string) assignmentUpdateWire { return assignmentUpdateWire{}.text(1, id) }
	readOnly := []string{"user:read"}
	denied := []string{"user:delete"}

	for _, tc := range []struct {
		name            string
		active          bool
		wire            func(id string) assignmentUpdateWire
		wantActive      bool
		wantPermissions []string
		wantDenied      []string
	}{
		{"old client deactivates", true,
			func(id string) assignmentUpdateWire { return update(id) }, false, nil, denied},
		{"old client activates", false,
			func(id string) assignmentUpdateWire {
				return protowire.AppendVarint(protowire.AppendTag(update(id), 8, protowire.VarintType), 1)
			}, true, nil, denied},
		{"old client changes the permissions of an inactive assignment", false,
			func(id string) assignmentUpdateWire { return update(id).text(4, "user:read") }, false, readOnly, denied},
		{"new client keeps an active assignment active", true,
			func(id string) assignmentUpdateWire { return update(id).text(4, "user:read").mask("permissions") }, true, readOnly, denied},
		{"new client keeps an inactive assignment inactive", false,
			func(id string) assignmentUpdateWire { return update(id).text(4, "user:read").mask("permissions") }, false, readOnly, denied},
		{"new client deactivates", true,
			func(id string) assignmentUpdateWire { return update(id).mask("active") }, false, nil, denied},
		{"a field the mask leaves out is not applied", true,
			func(id string) assignmentUpdateWire { return update(id).text(4, "user:read").mask("active") }, false, nil, denied},
		{"a named empty list clears", true,
			func(id string) assignmentUpdateWire { return update(id).mask("denied_permissions") }, true, nil, nil},
		{"a mask that names nothing changes nothing", true,
			func(id string) assignmentUpdateWire { return update(id).text(4, "user:read").mask() }, true, nil, denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAdminAssignmentTenantServer(t)
			id := seedTenantAssignment(t, srv, "1", "tenant-a")
			sysCtx := tenantctx.WithSystem(context.Background())
			_, err := srv.iamService.UpdateAdminAssignment(sysCtx, id, iam.UpdateAdminAssignmentOptions{
				Active:            &tc.active,
				ExpiresAt:         &expiry,
				DeniedPermissions: []iam.AdminPermission{"user:delete"},
			})
			require.NoError(t, err)

			_, err = srv.UpdateAdminAssignment(sysCtx, tc.wire(id).decode(t))
			require.NoError(t, err)

			stored, err := srv.GetAdminAssignment(sysCtx, &iampb.GetAdminAssignmentRequest{Id: id})
			require.NoError(t, err)
			assert.Equal(t, tc.wantActive, stored.GetActive())
			assert.ElementsMatch(t, tc.wantPermissions, stored.GetPermissions())
			assert.ElementsMatch(t, tc.wantDenied, stored.GetDeniedPermissions())
			assert.Equal(t, []string{"tenant-a"}, stored.GetTenantIds())
			assert.True(t, expiry.Equal(stored.GetExpiresAt().AsTime()))
		})
	}
}

// TestUpdateAdminAssignment_MaskRefusals: a mask the server cannot follow is
// refused, and nothing is stored.
func TestUpdateAdminAssignment_MaskRefusals(t *testing.T) {
	for _, path := range []string{"granted_by", "admin_role", "expires_at"} {
		t.Run(path, func(t *testing.T) {
			srv := newAdminAssignmentTenantServer(t)
			id := seedTenantAssignment(t, srv, "1", "tenant-a")
			sysCtx := tenantctx.WithSystem(context.Background())

			_, err := srv.UpdateAdminAssignment(sysCtx, assignmentUpdateWire{}.text(1, id).mask("active", path).decode(t))
			requireCode(t, err, codes.InvalidArgument)
			assert.Contains(t, err.Error(), path)

			stored, err := srv.GetAdminAssignment(sysCtx, &iampb.GetAdminAssignmentRequest{Id: id})
			require.NoError(t, err)
			assert.True(t, stored.GetActive())
		})
	}
}
