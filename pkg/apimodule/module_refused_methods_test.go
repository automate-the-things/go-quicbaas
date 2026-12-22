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
	"/quicbaas.iam.v1.IAMService/CreateRole",
	"/quicbaas.iam.v1.IAMService/GetRole",
	"/quicbaas.iam.v1.IAMService/UpdateRole",
	"/quicbaas.iam.v1.IAMService/DeleteRole",
	"/quicbaas.iam.v1.IAMService/ListRoles",
	"/quicbaas.iam.v1.IAMService/AssignRole",
	"/quicbaas.iam.v1.IAMService/RevokeRole",
	"/quicbaas.iam.v1.IAMService/CheckAdminPermission",
	"/quicbaas.iam.v1.IAMService/EndImpersonation",
	"/quicbaas.iam.v1.IAMService/GetActiveImpersonations",
	"/quicbaas.iam.v1.IAMService/RequestExport",
	"/quicbaas.iam.v1.IAMService/GetExportStatus",
	"/quicbaas.iam.v1.IAMService/GenerateExport",
	"/quicbaas.iam.v1.IAMService/CancelDeletion",
	"/quicbaas.iam.v1.IAMService/ProcessDeletion",
	"/quicbaas.iam.v1.IAMService/GetDeletionStatus",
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
