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

//go:build integration

package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestPlaintextCredentialsRefused drives the CLI as the system admin, whose
// bearer the CLI passes to the Go SDK, at an http:// address on rest and
// mcp. The SDK refuses to send the credential over plaintext before any
// request leaves the process (issue #3200), so the command fails with the
// plaintext refusal and never with a server answer such as a 401. A control
// run over https never names that refusal.
func TestPlaintextCredentialsRefused(t *testing.T) {
	binary := skipIfNoBinary(t)

	refused := []struct {
		name      string
		transport string
		address   string
	}{
		{"rest", "rest", "http://test-node1:8080"},
		{"mcp", "mcp", "http://test-node1:8888/mcp"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			output, err := runCommandAs(ctx, nil, binary,
				"credential", "list", "--transport", tc.transport, "--address", tc.address)
			if err == nil {
				t.Fatalf("credential list over %s succeeded, want a plaintext refusal: %s", tc.address, output)
			}
			if !strings.Contains(output, "plaintext") {
				t.Errorf("output does not name the plaintext refusal: %s", output)
			}
			if strings.Contains(output, "401") {
				t.Errorf("output carries a server 401, so the request left the process: %s", output)
			}
		})
	}

	t.Run("rest-https-control", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		output, _ := runCommandAs(ctx, nil, binary,
			"credential", "list", "--transport", "rest", "--address", "https://test-node1:8080")
		if strings.Contains(output, "plaintext") {
			t.Errorf("https control names the plaintext refusal: %s", output)
		}
	})
}
