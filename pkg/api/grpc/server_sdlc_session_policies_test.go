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
	"google.golang.org/protobuf/proto"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// TestSDLCConverters_TheSessionPoliciesSurviveARebind: a bind replaces the
// record, so a converter that dropped the telemetry, the deny rules or the
// security scan would clear what an operator stored over another transport.
func TestSDLCConverters_TheSessionPoliciesSurviveARebind(t *testing.T) {
	binding := &sdlc.ProjectBinding{
		ProjectID:       "p1",
		Telemetry:       sdlc.SessionTelemetryPolicy{Endpoint: "https://otel.example.test:4318", Protocol: "http/json"},
		ManagedSettings: sdlc.ManagedSettingsPolicy{Deny: []string{"WebFetch", "Bash(curl:*)"}},
		SecurityScan:    sdlc.SecurityScanPolicy{Weekly: true, Labels: []string{"security"}},
	}
	raw, err := proto.Marshal(bindingToProto(binding))
	if err != nil {
		t.Fatal(err)
	}
	var wire pb.ProjectBinding
	if err := proto.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	back := bindingFromProto(&wire)
	assert.Equal(t, binding.Telemetry, back.Telemetry, "telemetry")
	assert.Equal(t, binding.ManagedSettings, back.ManagedSettings, "managed_settings")
	assert.Equal(t, binding.SecurityScan, back.SecurityScan, "security_scan")
}

// TestSDLCConverters_ABindingWithoutTheSessionPoliciesSendsNoMessage: an empty
// policy is an unset message, and an unset message reads as no policy.
func TestSDLCConverters_ABindingWithoutTheSessionPoliciesSendsNoMessage(t *testing.T) {
	wire := bindingToProto(&sdlc.ProjectBinding{ProjectID: "p1"})
	assert.Nil(t, wire.GetTelemetry())
	assert.Nil(t, wire.GetManagedSettings())
	assert.Nil(t, wire.GetSecurityScan())
	back := bindingFromProto(wire)
	assert.Zero(t, back.Telemetry)
	assert.Zero(t, back.ManagedSettings)
	assert.Zero(t, back.SecurityScan)
}
