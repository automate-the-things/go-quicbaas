//go:build rest && mcp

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
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/user"
	qrdbv1 "github.com/jeremyhahn/go-qrdb/sdk/go/proto/qrdb/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// The worker's git signing helper (quicbaas-git-sign) reaches the session key
// through the SDK's MCP transport, which calls the tools the node derives from
// SSHService: export for the public half, sign for each commit.
var (
	sshKeyExportTool = derivedMCPToolName(pb.SSHService_ExportSSHPublicKey_FullMethodName)
	sshKeySignTool   = derivedMCPToolName(pb.SSHService_SignSSHDigest_FullMethodName)
)

// derivedMCPToolName is the name go-qrdb gives the MCP tool it derives from a
// full gRPC method name.
func derivedMCPToolName(fullMethod string) string {
	return strings.NewReplacer(".", "_", "/", "_").Replace(strings.TrimPrefix(fullMethod, "/"))
}

// signingHelperToolRegistry is the session's tool registry plus the two
// derived SSH tools the helper calls, each authorized by its method's
// declared permission, as the node authorizes a derived tool.
func signingHelperToolRegistry(t *testing.T) *middleware.MCPToolRegistry {
	t.Helper()
	registry := agentSessionToolRegistry(t)
	for _, fullMethod := range []string{pb.SSHService_ExportSSHPublicKey_FullMethodName, pb.SSHService_SignSSHDigest_FullMethodName} {
		service, method, _ := strings.Cut(strings.TrimPrefix(fullMethod, "/"), "/")
		d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
		if err != nil {
			t.Fatalf("find %s: %v", service, err)
		}
		md := d.(protoreflect.ServiceDescriptor).Methods().ByName(protoreflect.Name(method))
		if md == nil {
			t.Fatalf("%s has no method %s", service, method)
		}
		perm, _ := proto.GetExtension(md.Options(), qrdbv1.E_Permission).(string)
		if perm == "" {
			t.Fatalf("%s declares no permission", fullMethod)
		}
		registry.Register(derivedMCPToolName(fullMethod), permission.Permission(perm))
	}
	return registry
}

// TestAgentSession_SigningHelperIsRefusedWithoutKeysSign: a session on its
// floor cannot sign, so the helper's commit fails rather than signing with a
// key the session was never granted.
func TestAgentSession_SigningHelperIsRefusedWithoutKeysSign(t *testing.T) {
	cert := agentSessionPeerCert(t, agentSessionTenant, agentSessionCN)
	am := agentSessionMiddleware(map[string]*user.User{
		agentSessionTenant + "/" + agentSessionCN: enrolledAgentSessionUser(t, cert),
	})
	registry := signingHelperToolRegistry(t)
	ctx, _ := agentSessionCallContext(t, am, cert)

	for _, tool := range []string{sshKeyExportTool, sshKeySignTool} {
		err := am.AuthorizeMCP(ctx, registry, tool)
		var denied *rbac.PermissionDeniedError
		if !errors.As(err, &denied) {
			t.Fatalf("%s: AuthorizeMCP = %v, want a *rbac.PermissionDeniedError", tool, err)
		}
	}
}

// TestAgentSession_SigningHelperIsAdmittedWithKeysSign: a session granted the
// key permissions reaches both tools the helper calls.
func TestAgentSession_SigningHelperIsAdmittedWithKeysSign(t *testing.T) {
	cert := agentSessionPeerCert(t, agentSessionTenant, agentSessionCN)
	am := agentSessionMiddleware(map[string]*user.User{
		agentSessionTenant + "/" + agentSessionCN: enrolledAgentSessionUser(t, cert),
	}, permission.Permission("keys:get"), permission.Permission("keys:sign"))
	registry := signingHelperToolRegistry(t)
	ctx, _ := agentSessionCallContext(t, am, cert)

	for _, tool := range []string{sshKeyExportTool, sshKeySignTool} {
		if _, covered := registry.Lookup(tool); !covered {
			t.Fatalf("%s is not in the tool registry", tool)
		}
		if err := am.AuthorizeMCP(ctx, registry, tool); err != nil {
			t.Errorf("%s must be admitted for a session granted keys:get and keys:sign: %v", tool, err)
		}
	}
}
