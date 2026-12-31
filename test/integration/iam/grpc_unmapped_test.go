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

//go:build integration

package iam_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// grpcUnmappedMethodRefusals are the texts with which the server refuses a
// gRPC method that has no permission mapping; the method name follows either.
// The qrdb auth middleware, which runs first, refuses with the first (go-qrdb
// pkg/auth/middleware/grpc.go); the server's own method authorizer refuses
// with the second (UnmappedMethodError in pkg/api/grpc/authz_interceptor.go).
var grpcUnmappedMethodRefusals = []string{
	"method not authorized (no permission mapping)",
	"no qrdb permission mapping for gRPC method",
}

// isGRPCUnmappedRefusal reports whether out carries either refusal text.
func isGRPCUnmappedRefusal(out string) bool {
	for _, refusal := range grpcUnmappedMethodRefusals {
		if strings.Contains(out, refusal) {
			return true
		}
	}
	return false
}

// expectRoleRefusedOnGRPC runs the iam role command args and asserts the gRPC
// method authorizer refuses it when the context's transport goes through that
// authorizer (gRPC and the Unix socket). The role CRUD, role assignment and
// user update RPCs carry no gRPC permission mapping on purpose, so gRPC
// refuses them. It returns true when it
// asserted the refusal (the caller ends the test there) and false, without
// running the command, on every other transport, which keeps its success path.
func expectRoleRefusedOnGRPC(t *testing.T, c *iamCLITestContext, args ...string) bool {
	t.Helper()
	if c.protocol != "grpc" && c.protocol != "unix" {
		return false
	}
	stderr, err := c.runExpectError(args...)
	require.Error(t, err, "[%s] %v: an unmapped gRPC method must be refused: %s", c.protocol, args, stderr)
	require.True(t, strings.Contains(stderr, "PermissionDenied") || strings.Contains(stderr, "FORBIDDEN"),
		"[%s] %v should be refused with PermissionDenied or FORBIDDEN: %s", c.protocol, args, stderr)
	require.True(t, isGRPCUnmappedRefusal(stderr),
		"[%s] %v should be refused for having no permission mapping: %s", c.protocol, args, stderr)
	return true
}

// crossScopeRefusal is the text of the refusal a tenant-local identity gets
// for a permission that only the system tenant may hold (tenants:create).
const crossScopeRefusal = "cross-scope permission requires system tenant"

// expectCrossScopeRefusal runs args through c and asserts that the call was
// refused because it takes a permission that only the system tenant may hold.
// A tenant session holds only tenant-local grants, so every transport refuses
// it alike.
func expectCrossScopeRefusal(t *testing.T, c *iamCLITestContext, args ...string) {
	t.Helper()
	stderr, err := c.runExpectError(args...)
	require.Error(t, err, "[%s] %v: a tenant session must be refused a system-tenant grant: %s", c.protocol, args, stderr)
	require.True(t, strings.Contains(stderr, "PermissionDenied") || strings.Contains(stderr, "FORBIDDEN"),
		"[%s] %v should be refused with PermissionDenied or FORBIDDEN: %s", c.protocol, args, stderr)
	require.Contains(t, stderr, crossScopeRefusal,
		"[%s] %v should be refused as a system-tenant permission: %s", c.protocol, args, stderr)
}

// expectCrossScopeRefusedOnGRPC runs call when protocol goes through the gRPC
// server (gRPC and the Unix socket) and asserts that it was refused because
// it takes a permission only the system tenant may hold. It returns true when
// it asserted the refusal (the caller ends the test there) and false, without
// running call, on every other protocol, which keeps its success path.
func expectCrossScopeRefusedOnGRPC(t *testing.T, protocol Protocol, call func() error) bool {
	t.Helper()
	if protocol != ProtocolGRPC && protocol != ProtocolUnixSocket {
		return false
	}
	err := call()
	require.Error(t, err, "[%s] a tenant caller must be refused a system-tenant grant", protocol)
	require.Equal(t, codes.PermissionDenied, status.Code(err),
		"[%s] the refusal should be PermissionDenied: %v", protocol, err)
	require.Contains(t, err.Error(), crossScopeRefusal,
		"[%s] the refusal should be for a system-tenant permission: %v", protocol, err)
	return true
}

// expectRefusedOnGRPC runs call when protocol goes through the gRPC method
// authorizer (gRPC and the Unix socket) and asserts that it was refused for
// having no permission mapping. It returns true when it asserted the refusal
// (the caller ends the test there) and false, without running call, on every
// other protocol, which keeps its success path.
func expectRefusedOnGRPC(t *testing.T, protocol Protocol, call func() error) bool {
	t.Helper()
	if protocol != ProtocolGRPC && protocol != ProtocolUnixSocket {
		return false
	}
	err := call()
	require.Error(t, err, "[%s] an unmapped gRPC method must be refused", protocol)
	require.Equal(t, codes.PermissionDenied, status.Code(err),
		"[%s] the refusal should be PermissionDenied: %v", protocol, err)
	require.True(t, isGRPCUnmappedRefusal(err.Error()),
		"[%s] the refusal should be for having no permission mapping: %v", protocol, err)
	return true
}

// expectMFARefusedOnGRPC runs call when protocol goes through the gRPC server
// (gRPC and the Unix socket) and asserts that the MFA RPC was refused: the
// integration node registers no MFAService (UNIMPLEMENTED), and the MFA
// methods carry no permission mapping. It returns true when it asserted the
// refusal and false, without running call, on every other protocol.
func expectMFARefusedOnGRPC(t *testing.T, protocol Protocol, call func() error) bool {
	t.Helper()
	if protocol != ProtocolGRPC && protocol != ProtocolUnixSocket {
		return false
	}
	err := call()
	require.Error(t, err, "[%s] the MFA RPC must be refused over gRPC", protocol)
	code := status.Code(err)
	require.True(t, code == codes.Unimplemented ||
		(code == codes.PermissionDenied && isGRPCUnmappedRefusal(err.Error())),
		"[%s] the MFA RPC should be UNIMPLEMENTED or refused for having no permission mapping: %v", protocol, err)
	return true
}
