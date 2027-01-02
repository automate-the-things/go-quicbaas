//go:build rest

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
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// TestSDLCBinding_ARebindKeepsTheSessionPolicies puts the telemetry, the deny
// rules and the security scan, reads them back and puts what was read.
func TestSDLCBinding_ARebindKeepsTheSessionPolicies(t *testing.T) {
	server, _ := setupSDLCServer(t)
	seedBindableProject("p1")
	binding := restBinding("p1")
	binding.Telemetry = sdlc.SessionTelemetryPolicy{Endpoint: "https://otel.example.test:4318", Protocol: "http/json"}
	binding.ManagedSettings = sdlc.ManagedSettingsPolicy{Deny: []string{"WebFetch", "Bash(curl:*)"}}
	binding.SecurityScan = sdlc.SecurityScanPolicy{Weekly: true, Labels: []string{"security"}}

	var sent any = binding
	for _, step := range []string{"bind", "rebind"} {
		rec := sdlcCall(t, server, "tenant-a", http.MethodPut, "/api/v1/sdlc/projects/p1/binding", sent)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", step, rec.Body.String())
		rec = sdlcCall(t, server, "tenant-a", http.MethodGet, "/api/v1/sdlc/projects/p1/binding", nil)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", step, rec.Body.String())
		var read sdlc.ProjectBinding
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &read))
		assert.Equal(t, binding.Telemetry, read.Telemetry, step)
		assert.Equal(t, binding.ManagedSettings, read.ManagedSettings, step)
		assert.Equal(t, binding.SecurityScan, read.SecurityScan, step)
		sent = read
	}
}
