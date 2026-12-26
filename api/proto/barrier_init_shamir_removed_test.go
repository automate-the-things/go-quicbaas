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

package proto

import (
	"strings"
	"testing"
)

// TestBarrierService_HasNoShamirInitialize pins the removal of the system
// init-shamir verb from the go-quicbaas Barrier service (#1830, owner ruling
// 142 (a)): the service declares no BarrierShamirInitialize RPC and the file
// neither its request nor its response message. The rekey verb that answered
// with that response is gone from the service too.
func TestBarrierService_HasNoShamirInitialize(t *testing.T) {
	for _, m := range Barrier_ServiceDesc.Methods {
		if strings.Contains(m.MethodName, "ShamirInitialize") {
			t.Errorf("Barrier service still serves %s", m.MethodName)
		}
	}
	svc := File_api_proto_barrier_proto.Services().ByName("Barrier")
	if svc == nil {
		t.Fatal("barrier.proto declares no Barrier service")
	}
	if md := svc.Methods().ByName("BarrierShamirInitialize"); md != nil {
		t.Errorf("Barrier service declares %s", md.FullName())
	}
	if md := svc.Methods().ByName("BarrierRekey"); md != nil {
		t.Errorf("Barrier service declares %s", md.FullName())
	}
	if msg := File_api_proto_barrier_proto.Messages().ByName("BarrierShamirInitializeRequest"); msg != nil {
		t.Errorf("barrier.proto still declares %s", msg.FullName())
	}
	if msg := File_api_proto_barrier_proto.Messages().ByName("BarrierShamirInitializeResponse"); msg != nil {
		t.Errorf("barrier.proto still declares %s", msg.FullName())
	}
}
