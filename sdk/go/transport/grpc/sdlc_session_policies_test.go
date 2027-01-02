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
	"encoding/json"
	"reflect"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// TestSDLCGRPC_ARebindKeepsTheSessionPolicies binds the telemetry, the deny
// rules and the security scan, reads them back and binds what was read; the
// server must still hold all three.
func TestSDLCGRPC_ARebindKeepsTheSessionPolicies(t *testing.T) {
	fake := &bindingStoreServer{}
	conn := newHandlerServer(t, func(s *grpc.Server) { pb.RegisterSDLCServiceServer(s, fake) }).dial(t)
	ctx := context.Background()
	want := map[string]any{
		"telemetry":        map[string]any{"endpoint": "https://otel.example.test:4318", "protocol": "http/json"},
		"managed_settings": map[string]any{"deny": []any{"WebFetch", "Bash(curl:*)"}},
		"security_scan":    map[string]any{"weekly": true, "labels": []any{"security"}},
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	binding := sdlc.ProjectBinding{ProjectID: "p1"}
	if err := json.Unmarshal(raw, &binding); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"bind", "rebind"} {
		if _, err := handleSDLCBind(ctx, conn, &sdlc.BindRequest{TenantID: "t", ProjectID: "p1", Binding: binding}); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		read, err := handleSDLCBinding(ctx, conn, &sdlc.GetBindingRequest{TenantID: "t", ProjectID: "p1"})
		if err != nil {
			t.Fatalf("Binding after the %s: %v", step, err)
		}
		binding = *read.(*sdlc.ProjectBinding)
		if raw, err = json.Marshal(binding); err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		for name, policy := range want {
			if !reflect.DeepEqual(got[name], policy) {
				t.Errorf("%s after the %s = %v, want %v", name, step, got[name], policy)
			}
		}
	}
}

// TestSDLCGRPC_ABindingWithoutTheSessionPoliciesSendsNoMessage: an empty
// policy is an unset message, and an unset message reads as no policy.
func TestSDLCGRPC_ABindingWithoutTheSessionPoliciesSendsNoMessage(t *testing.T) {
	wire := sdlcBindingToProto(&sdlc.ProjectBinding{ProjectID: "p1"})
	if wire.GetTelemetry() != nil || wire.GetManagedSettings() != nil || wire.GetSecurityScan() != nil {
		t.Fatalf("an empty policy was sent: %v", wire)
	}
	raw, err := json.Marshal(sdlcBindingFromProto(wire))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"telemetry", "managed_settings", "security_scan"} {
		if _, ok := got[name]; ok {
			t.Errorf("a binding without policies names %s: %s", name, raw)
		}
	}
}
