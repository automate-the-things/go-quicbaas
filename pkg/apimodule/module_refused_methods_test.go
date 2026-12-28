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

package apimodule

import (
	"context"
	"fmt"
	"slices"
	"testing"

	authmw "github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// declaredRefusedIAMMethods are the IAMService methods that declare a
// permission only so the unified server can derive their REST route and MCP
// tool, and that stay refused on every transport.
var declaredRefusedIAMMethods = []string{
	"/quicbaas.iam.v1.IAMService/CheckAdminPermission",
	"/quicbaas.iam.v1.IAMService/EndImpersonation",
	"/quicbaas.iam.v1.IAMService/GetActiveImpersonations",
	"/quicbaas.iam.v1.IAMService/RequestExport",
	"/quicbaas.iam.v1.IAMService/GenerateExport",
	"/quicbaas.iam.v1.IAMService/ProcessDeletion",
}

// TestRegisterGRPC_EveryUnaryMethodDeclaresAPermissionOrIsPublic pins what
// the unified server needs to build: it derives a REST route and an MCP tool
// from every unary method the module registers, and refuses to start on one
// that declares no (qrdb.v1.permission) option and is not public.
func TestRegisterGRPC_EveryUnaryMethodDeclaresAPermissionOrIsPublic(t *testing.T) {
	for _, entry := range grpcRegistrations {
		for _, md := range entry.desc.Methods {
			full := "/" + entry.desc.ServiceName + "/" + md.MethodName
			_, declared := authmw.LookupGRPCFromDescriptor(full)
			assert.True(t, declared || slices.Contains(publicGRPCMethods, full),
				"%s declares no permission and is not public", full)
		}
	}
}

// servedIAMMethods are the IAMService role methods and the GDPR by-ID
// methods, each served under the grant its REST twin requires, which
// iam.proto declares.
var servedIAMMethods = map[string]string{
	"/quicbaas.iam.v1.IAMService/CreateRole": "tenants:create",
	"/quicbaas.iam.v1.IAMService/GetRole":    "tenants:read",
	"/quicbaas.iam.v1.IAMService/UpdateRole": "tenants:create",
	"/quicbaas.iam.v1.IAMService/DeleteRole": "tenants:delete",
	"/quicbaas.iam.v1.IAMService/ListRoles":  "tenants:read",
	"/quicbaas.iam.v1.IAMService/AssignRole": "roles:assign",
	"/quicbaas.iam.v1.IAMService/RevokeRole": "roles:unassign",

	"/quicbaas.iam.v1.IAMService/GetExportStatus":   "tenants:read",
	"/quicbaas.iam.v1.IAMService/CancelDeletion":    "users:delete",
	"/quicbaas.iam.v1.IAMService/GetDeletionStatus": "users:read",
}

// TestAuthorizeRequestFields_ServesTheRESTTwinMethods pins that each method
// declares its REST twin's grant and that the module adds no refusal after
// that grant passed, so the derived gRPC, REST and MCP entry points serve it.
func TestAuthorizeRequestFields_ServesTheRESTTwinMethods(t *testing.T) {
	m := &Module{}
	for full, grant := range servedIAMMethods {
		perm, declared := authmw.LookupGRPCFromDescriptor(full)
		assert.True(t, declared, "%s declares no permission", full)
		assert.Equal(t, grant, fmt.Sprint(perm), "%s declares its REST twin's grant", full)
		assert.NoError(t, m.authorizeRequestFields(context.Background(), full, nil), "%s is refused", full)
	}
}

// TestAuthorizeRequestFields_RefusesTheDeclaredRefusedMethods pins that a
// method which declares a permission but stays refused is refused by the
// module after the declared grant passed, whatever the caller holds: the
// derived gRPC, REST and MCP entry points all run this gate.
func TestAuthorizeRequestFields_RefusesTheDeclaredRefusedMethods(t *testing.T) {
	m := &Module{}
	for _, full := range declaredRefusedIAMMethods {
		_, declared := authmw.LookupGRPCFromDescriptor(full)
		assert.True(t, declared, "%s declares no permission", full)
		err := m.authorizeRequestFields(context.Background(), full, nil)
		assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s is not refused", full)
	}
}
