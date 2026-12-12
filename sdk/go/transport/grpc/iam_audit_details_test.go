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
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// recordAuditSpy records whether RecordAuditEvent reached the wire.
type recordAuditSpy struct {
	iampb.AuditServiceClient
	calls int
}

func (s *recordAuditSpy) RecordAuditEvent(_ context.Context, _ *iampb.RecordAuditEventRequest, _ ...grpc.CallOption) (*iampb.RecordAuditEventResponse, error) {
	s.calls++
	return &iampb.RecordAuditEventResponse{EventId: "evt-1"}, nil
}

// TestAuditDetails_NonStringValueIsRefused: the proto carries Details as
// map<string,string>, so a bool or int value cannot travel. The conversion
// must refuse it, naming the key, instead of dropping it silently.
func TestAuditDetails_NonStringValueIsRefused(t *testing.T) {
	cases := map[string]interface{}{
		"flag":  true,
		"count": 42,
	}
	for key, val := range cases {
		t.Run(key, func(t *testing.T) {
			ev := &iam.AuditEvent{TenantID: "t1", Action: "a", Details: map[string]interface{}{key: val}}
			pb, err := convertSDKAuditEventToProto(ev)
			if err == nil {
				t.Fatalf("expected an error for %s=%v, got event %v", key, val, pb)
			}
			if !errors.IsInvalidInput(err) {
				t.Fatalf("expected InvalidInput, got %v", err)
			}
			if !strings.Contains(err.Error(), key) {
				t.Fatalf("error %q does not name key %q", err, key)
			}
		})
	}
}

func TestAuditDetails_StringValueConverts(t *testing.T) {
	ev := &iam.AuditEvent{TenantID: "t1", Action: "a", Details: map[string]interface{}{"reason": "rotation"}}
	pb, err := convertSDKAuditEventToProto(ev)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := pb.GetDetails()["reason"]; got != "rotation" {
		t.Fatalf("details[reason] = %q, want rotation", got)
	}
}

// TestRecordAuditEvent_NonStringDetailNeverReachesTheWire: the handler
// returns the conversion error before it sends the RPC.
func TestRecordAuditEvent_NonStringDetailNeverReachesTheWire(t *testing.T) {
	spy := &recordAuditSpy{}
	h := &iamHandler{}
	req := &recordAuditWireRequest{Event: &iam.AuditEvent{
		TenantID: "t1",
		Action:   "a",
		Details:  map[string]interface{}{"count": 7},
	}}
	resp, err := h.handleRecordAuditEvent(context.Background(), spy, req)
	if err == nil {
		t.Fatalf("expected an error, got %v", resp)
	}
	if !errors.IsInvalidInput(err) {
		t.Fatalf("expected InvalidInput, got %v", err)
	}
	if spy.calls != 0 {
		t.Fatalf("RecordAuditEvent was sent %d times; want 0", spy.calls)
	}
}
