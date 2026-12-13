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

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// iamServiceMethodNames returns the full method name of every unary and
// streaming method of the generated IAMService descriptor.
func iamServiceMethodNames() []string {
	desc := iampb.IAMService_ServiceDesc
	prefix := "/" + desc.ServiceName + "/"
	names := make([]string, 0, len(desc.Methods)+len(desc.Streams))
	for _, m := range desc.Methods {
		names = append(names, prefix+m.MethodName)
	}
	for _, s := range desc.Streams {
		names = append(names, prefix+s.StreamName)
	}
	return names
}

// TestIAMServiceEveryMethodClassified pins that every IAMService method is in
// exactly one of publicGRPCMethods, grpcMethodPermissions and
// iamServiceRefusedMethods: none is refused only because nothing named it.
func TestIAMServiceEveryMethodClassified(t *testing.T) {
	methods := iamServiceMethodNames()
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
// entry names a real IAMService method and says why it stays refused.
func TestIAMServiceRefusedMethodsExistAndHaveReasons(t *testing.T) {
	known := make(map[string]bool)
	for _, method := range iamServiceMethodNames() {
		known[method] = true
	}
	for method, reason := range iamServiceRefusedMethods {
		assert.True(t, known[method], "%s is not a method of IAMService", method)
		assert.NotEmpty(t, reason, "%s has no reason", method)
	}
}

// TestIAMServiceRefusedMethodsAreDeniedUnmapped pins that every refused
// method carries no grant and is not public, so the default-deny gate
// refuses it.
func TestIAMServiceRefusedMethodsAreDeniedUnmapped(t *testing.T) {
	for method := range iamServiceRefusedMethods {
		_, _, ok := grpcResourceAndAction(method)
		assert.False(t, ok, "%s must carry no grant", method)
		assert.False(t, isPublicGRPCMethod(method), "%s must not be public", method)
	}
}
