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

package mcp

import (
	"context"
	"math"
	"reflect"
	"testing"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// kmsUntaggedDelete is a delete request that names only its key for JSON.
type kmsUntaggedDelete struct {
	KeyID             string `json:"key_id"`
	PendingWindowDays interface{}
	Force             interface{}
}

// A window or force without a JSON tag must reach the tool: dropped, the key
// would be destroyed at once.
func TestKMSMCP_DeleteKey_SendsUntaggedOptions(t *testing.T) {
	window := map[string]interface{}{"key_id": "key-1", "pending_window_days": float64(7)}
	for name, tt := range map[string]struct {
		req  interface{}
		want map[string]interface{}
	}{
		"unset":   {kmsUntaggedDelete{KeyID: "key-1"}, map[string]interface{}{"key_id": "key-1"}},
		"int":     {&kmsUntaggedDelete{KeyID: "key-1", PendingWindowDays: 7}, window},
		"uint64":  {kmsUntaggedDelete{KeyID: "key-1", PendingWindowDays: uint64(7)}, window},
		"float64": {kmsUntaggedDelete{KeyID: "key-1", PendingWindowDays: float64(7)}, window},
		"force":   {kmsUntaggedDelete{KeyID: "key-1", Force: true}, map[string]interface{}{"key_id": "key-1", "force": true}},
		"other tag": {struct {
			KeyID string `json:"key_id"`
			Days  int    `json:"pendingWindowDays"`
		}{"key-1", 7}, window},
		"map": {map[string]interface{}{"key_id": "key-1", "PendingWindowDays": 7}, window},
	} {
		t.Run(name, func(t *testing.T) {
			called := false
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: "quicbaas_kms_delete_key",
				assertArgs: func(t *testing.T, args map[string]interface{}) {
					called = true
					if !reflect.DeepEqual(args, tt.want) {
						t.Errorf("tool arguments = %v, want %v", args, tt.want)
					}
				},
				result: map[string]interface{}{"key_id": "key-1", "status": "deleted"},
			})
			defer cleanup()

			if _, err := tr.Request(context.Background(), kmsServiceName, "DeleteKey", tt.req); err != nil {
				t.Fatalf("DeleteKey: %v", err)
			}
			if !called {
				t.Error("the tool was not called")
			}
		})
	}
}

func TestKMSMCP_DeleteKey_RefusesUnreadableOptions(t *testing.T) {
	for name, req := range map[string]interface{}{
		"string window": kmsUntaggedDelete{KeyID: "key-1", PendingWindowDays: "7"},
		"bool window":   &kmsUntaggedDelete{KeyID: "key-1", PendingWindowDays: true},
		"fraction":      kmsUntaggedDelete{KeyID: "key-1", PendingWindowDays: 0.5},
		"not a number":  kmsUntaggedDelete{KeyID: "key-1", PendingWindowDays: math.NaN()},
		"too large":     kmsUntaggedDelete{KeyID: "key-1", PendingWindowDays: uint64(math.MaxUint64)},
		"string force":  kmsUntaggedDelete{KeyID: "key-1", Force: "true"},
		"int force":     &kmsUntaggedDelete{KeyID: "key-1", Force: 1},
	} {
		t.Run(name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool:   "quicbaas_kms_delete_key",
				assertArgs: refuseKMSCall,
			})
			defer cleanup()

			if _, err := tr.Request(context.Background(), kmsServiceName, "DeleteKey", req); !sdkerrors.IsInvalidInput(err) {
				t.Errorf("err = %v, want InvalidInput", err)
			}
		})
	}
}
