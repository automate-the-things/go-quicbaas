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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// iamServiceMethodNames returns the full method name of every method of every
// service in api/proto/iam/iam.proto, from the generated file descriptor.
func iamServiceMethodNames(t *testing.T) []string {
	t.Helper()
	services := iampb.File_api_proto_iam_iam_proto.Services()
	require.Equal(t, 6, services.Len(), "iam.proto declares six services")
	var names []string
	for i := 0; i < services.Len(); i++ {
		svc := services.Get(i)
		methods := svc.Methods()
		require.NotZero(t, methods.Len(), "%s has no methods", svc.FullName())
		for j := 0; j < methods.Len(); j++ {
			names = append(names, "/"+string(svc.FullName())+"/"+string(methods.Get(j).Name()))
		}
	}
	return names
}

// TestIAMServiceEveryMethodClassified pins that every iam.proto method is in
// exactly one of publicGRPCMethods, grpcMethodPermissions and
// iamServiceRefusedMethods: none is refused only because nothing named it.
func TestIAMServiceEveryMethodClassified(t *testing.T) {
	methods := iamServiceMethodNames(t)
	assert.NotEmpty(t, methods)
	for _, method := range methods {
		count := 0
		var lists []string
		if publicGRPCMethods[method] {
			count++
			lists = append(lists, "publicGRPCMethods")
		}
		if _, ok := grpcMethodPermissions[method]; ok {
			count++
			lists = append(lists, "grpcMethodPermissions")
		}
		if _, ok := iamServiceRefusedMethods[method]; ok {
			count++
			lists = append(lists, "iamServiceRefusedMethods")
		}
		assert.Equal(t, 1, count,
			"%s must be in exactly one of publicGRPCMethods, grpcMethodPermissions and iamServiceRefusedMethods; found in %v",
			method, lists)
	}
}

// TestIAMServiceRefusedMethodsExistAndHaveReasons pins that every refused
// entry names a real iam.proto method and says why it stays refused.
func TestIAMServiceRefusedMethodsExistAndHaveReasons(t *testing.T) {
	known := make(map[string]bool)
	for _, method := range iamServiceMethodNames(t) {
		known[method] = true
	}
	for method, reason := range iamServiceRefusedMethods {
		assert.True(t, known[method], "%s is not a method of iam.proto", method)
		assert.NotEmpty(t, reason, "%s has no reason", method)
	}
}

// TestIAMServiceRefusedMethodsAreRefusedByRequestFieldPermissions pins that
// the unified server's module, which reads RequestFieldPermissions after the
// method's declared grant passed, refuses every refused method, whatever the
// request.
func TestIAMServiceRefusedMethodsAreRefusedByRequestFieldPermissions(t *testing.T) {
	for method := range iamServiceRefusedMethods {
		perms, ok, err := RequestFieldPermissions(method, nil)
		assert.True(t, ok, "%s must be decided by RequestFieldPermissions", method)
		assert.Empty(t, perms, "%s must demand no further permission", method)
		var unmapped *UnmappedMethodError
		assert.ErrorAs(t, err, &unmapped, "%s must be refused", method)
	}
}

// TestIAMServiceRefusedMethodsAreDeniedUnmapped pins that every refused
// iam.proto method carries no grant and is not public, so the default-deny
// gate refuses it.
func TestIAMServiceRefusedMethodsAreDeniedUnmapped(t *testing.T) {
	for method := range iamServiceRefusedMethods {
		_, _, ok := grpcResourceAndAction(method)
		assert.False(t, ok, "%s must carry no grant", method)
		assert.False(t, isPublicGRPCMethod(method), "%s must not be public", method)
	}
}
