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

package rest

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// kmsDeleteForm is a delete request whose window and force hold any type.
type kmsDeleteForm struct {
	KeyID             string
	PendingWindowDays interface{}
	Force             interface{}
}

// kmsDeleteReadable are the requests that must arrive with their window and
// force: dropped, the key would be destroyed at once.
func kmsDeleteReadable() map[string]struct {
	req   interface{}
	days  int
	force bool
} {
	seven := 7
	return map[string]struct {
		req   interface{}
		days  int
		force bool
	}{
		"no options":    {struct{ KeyID string }{"key-1"}, 0, false},
		"unset options": {kmsDeleteForm{KeyID: "key-1"}, 0, false},
		"nil pointer": {struct {
			KeyID             string
			PendingWindowDays *int
		}{"key-1", nil}, 0, false},
		"uint": {&struct {
			KeyID             string
			PendingWindowDays uint
			Force             bool
		}{"key-1", 7, true}, 7, true},
		"float64": {&struct {
			KeyID             string
			PendingWindowDays float64
		}{"key-1", 7}, 7, false},
		"int8":           {kmsDeleteForm{KeyID: "key-1", PendingWindowDays: int8(-1)}, -1, false},
		"uint64":         {kmsDeleteForm{KeyID: "key-1", PendingWindowDays: uint64(7)}, 7, false},
		"float32":        {kmsDeleteForm{KeyID: "key-1", PendingWindowDays: float32(-7)}, -7, false},
		"pointer":        {kmsDeleteForm{KeyID: "key-1", PendingWindowDays: &seven}, 7, false},
		"largest float":  {kmsDeleteForm{KeyID: "key-1", PendingWindowDays: float64(math.MaxInt32)}, math.MaxInt32, false},
		"smallest float": {kmsDeleteForm{KeyID: "key-1", PendingWindowDays: float64(math.MinInt32)}, math.MinInt32, false},
	}
}

// kmsDeleteUnreadable are the requests that must be refused before anything is
// sent.
func kmsDeleteUnreadable() map[string]interface{} {
	return map[string]interface{}{
		"string window":      kmsDeleteForm{KeyID: "key-1", PendingWindowDays: "7"},
		"bool window":        kmsDeleteForm{KeyID: "key-1", PendingWindowDays: true},
		"duration struct":    kmsDeleteForm{KeyID: "key-1", PendingWindowDays: struct{ Days int }{7}},
		"fraction":           kmsDeleteForm{KeyID: "key-1", PendingWindowDays: 0.5},
		"not a number":       kmsDeleteForm{KeyID: "key-1", PendingWindowDays: math.NaN()},
		"infinite":           kmsDeleteForm{KeyID: "key-1", PendingWindowDays: math.Inf(1)},
		"float too large":    kmsDeleteForm{KeyID: "key-1", PendingWindowDays: float64(math.MaxInt32) + 1},
		"int too large":      kmsDeleteForm{KeyID: "key-1", PendingWindowDays: int64(1) << 32},
		"int too small":      kmsDeleteForm{KeyID: "key-1", PendingWindowDays: int64(math.MinInt32) - 1},
		"unsigned too large": &kmsDeleteForm{KeyID: "key-1", PendingWindowDays: uint64(math.MaxUint64)},
		"string force":       kmsDeleteForm{KeyID: "key-1", Force: "true"},
		"int force":          &kmsDeleteForm{KeyID: "key-1", Force: 1},
	}
}

func TestKMSRESTHandler_DeleteKey_ReadableOptions(t *testing.T) {
	for name, tt := range kmsDeleteReadable() {
		t.Run(name, func(t *testing.T) {
			var got struct {
				PendingWindowDays int  `json:"pending_window_days"`
				Force             bool `json:"force"`
			}
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil && err != io.EOF {
					t.Errorf("decode: %v", err)
				}
				writeKMSTestJSON(w, http.StatusOK, kmsDeleteKeyWire{KeyID: "key-1", Status: "deleted"})
			}))
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			if _, err := tr.Request(context.Background(), "quicbaas.KMS", "DeleteKey", tt.req); err != nil {
				t.Fatalf("DeleteKey: %v", err)
			}
			if calls != 1 || got.PendingWindowDays != tt.days || got.Force != tt.force {
				t.Errorf("%d requests, last %+v; want 1 with window %d and force %v", calls, got, tt.days, tt.force)
			}
		})
	}
}

func TestKMSRESTHandler_DeleteKey_RefusesUnreadableOptions(t *testing.T) {
	for name, req := range kmsDeleteUnreadable() {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Error("a request left the client")
				writeKMSTestJSON(w, http.StatusOK, kmsDeleteKeyWire{KeyID: "key-1", Status: "deleted"})
			}))
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			if _, err := tr.Request(context.Background(), "quicbaas.KMS", "DeleteKey", req); !errors.IsInvalidInput(err) {
				t.Errorf("err = %v, want InvalidInput", err)
			}
		})
	}
}
