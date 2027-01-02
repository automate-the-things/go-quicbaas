//go:build mcp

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
	"reflect"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// TestSDLCTools_ARebindKeepsTheSessionPolicies binds the telemetry, the deny
// rules and the security scan through MCP, reads them back and binds what was
// read.
func TestSDLCTools_ARebindKeepsTheSessionPolicies(t *testing.T) {
	registry, forge := newMCPSDLCRegistry(t)
	ctx := context.Background()
	sent := profiledToolBinding(t, forge)
	sent["telemetry"] = map[string]interface{}{"endpoint": "https://otel.example.test:4318", "protocol": "http/json"}
	sent["managed_settings"] = map[string]interface{}{"deny": []interface{}{"WebFetch", "Bash(curl:*)"}}
	sent["security_scan"] = map[string]interface{}{"weekly": true, "labels": []interface{}{"security"}}

	for _, step := range []string{"bind", "rebind"} {
		if _, err := registry.ExecuteTool(ctx, "sdlc_bind", map[string]interface{}{
			"tenant_id": "tenant-a", "project_id": "p1", "binding": sent,
		}); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		read, err := registry.ExecuteTool(ctx, "sdlc_binding", map[string]interface{}{"tenant_id": "tenant-a", "project_id": "p1"})
		if err != nil {
			t.Fatalf("sdlc_binding after the %s: %v", step, err)
		}
		got := read.(*sdlc.ProjectBinding)
		if want := (sdlc.SessionTelemetryPolicy{Endpoint: "https://otel.example.test:4318", Protocol: "http/json"}); got.Telemetry != want {
			t.Errorf("telemetry after the %s = %+v, want %+v", step, got.Telemetry, want)
		}
		if want := (sdlc.ManagedSettingsPolicy{Deny: []string{"WebFetch", "Bash(curl:*)"}}); !reflect.DeepEqual(got.ManagedSettings, want) {
			t.Errorf("managed_settings after the %s = %+v, want %+v", step, got.ManagedSettings, want)
		}
		if want := (sdlc.SecurityScanPolicy{Weekly: true, Labels: []string{"security"}}); !reflect.DeepEqual(got.SecurityScan, want) {
			t.Errorf("security_scan after the %s = %+v, want %+v", step, got.SecurityScan, want)
		}
		sent = asArgument(t, read)
	}
}

// TestSDLCBindingSchema_DescribesTheSessionPolicies: an agent that reads the
// tool's schema learns each policy and every field of it.
func TestSDLCBindingSchema_DescribesTheSessionPolicies(t *testing.T) {
	properties := sdlcBindingSchema["properties"].(map[string]interface{})
	for name, typ := range map[string]reflect.Type{
		"telemetry":        reflect.TypeFor[sdlc.SessionTelemetryPolicy](),
		"managed_settings": reflect.TypeFor[sdlc.ManagedSettingsPolicy](),
		"security_scan":    reflect.TypeFor[sdlc.SecurityScanPolicy](),
	} {
		block, ok := properties[name].(map[string]interface{})
		if !ok {
			t.Errorf("the binding schema lacks %q", name)
			continue
		}
		fields := block["properties"].(map[string]interface{})
		for i := range typ.NumField() {
			field, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			if _, ok := fields[field]; !ok {
				t.Errorf("%s lacks %q", name, field)
			}
		}
	}
}
