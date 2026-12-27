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

package sealedwindow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// TestBarrierServiceDescHasNoShareManagementVerb pins R6 of #1650: the
// barrier service the server registers carries no Shamir share list,
// delete, delete-all or verify RPC. Those verbs backed no go-qrdb
// operation; barrier share management is go-qrdb's.
func TestBarrierServiceDescHasNoShareManagementVerb(t *testing.T) {
	forbidden := []string{"listshares", "deleteshare", "deleteallshares", "verifyshare"}
	for _, m := range pb.Barrier_ServiceDesc.Methods {
		name := strings.ToLower(m.MethodName)
		for _, f := range forbidden {
			assert.NotContainsf(t, name, f,
				"barrier RPC %q is a removed share-management verb", m.MethodName)
		}
	}
	for _, s := range pb.Barrier_ServiceDesc.Streams {
		name := strings.ToLower(s.StreamName)
		for _, f := range forbidden {
			assert.NotContainsf(t, name, f,
				"barrier stream %q is a removed share-management verb", s.StreamName)
		}
	}
}
