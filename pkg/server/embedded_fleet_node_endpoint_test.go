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

package server

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestFleetNodeMCPEndpoint: a wildcard bind is reached on the loopback of
// its own address family, and an IPv6 host is bracketed.
func TestFleetNodeMCPEndpoint(t *testing.T) {
	cases := []struct {
		host string
		want string
	}{
		{"", "https://127.0.0.1:8443/mcp"},
		{"0.0.0.0", "https://127.0.0.1:8443/mcp"},
		{"::", "https://[::1]:8443/mcp"},
		{"[::]", "https://[::1]:8443/mcp"},
		{"fd00::1", "https://[fd00::1]:8443/mcp"},
		{"[fd00::1]", "https://[fd00::1]:8443/mcp"},
		{"10.0.0.5", "https://10.0.0.5:8443/mcp"},
		{" node1.example ", "https://node1.example:8443/mcp"},
	}
	for _, tc := range cases {
		if got := fleetNodeMCPEndpoint(tc.host, 8443); got != tc.want {
			t.Errorf("fleetNodeMCPEndpoint(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestEmbeddedFleetNodeMCPEndpoint_UsesMCPBindAddress(t *testing.T) {
	cases := []struct {
		host        string
		bindAddress string
		want        string
	}{
		{"0.0.0.0", "10.0.0.5", "https://10.0.0.5:8443/mcp"},
		{"10.0.0.7", "", "https://10.0.0.7:8443/mcp"},
		{"0.0.0.0", " 127.0.0.1 ", "https://127.0.0.1:8443/mcp"},
		{"10.0.0.7", "::", "https://[::1]:8443/mcp"},
		{"0.0.0.0", "fd00::5", "https://[fd00::5]:8443/mcp"},
	}
	for _, tc := range cases {
		sc := &config.ServerConfig{Host: tc.host}
		sc.MCP.Port = 8443
		sc.MCP.BindAddress = tc.bindAddress
		if got := embeddedFleetNodeMCPEndpoint(sc); got != tc.want {
			t.Errorf("embeddedFleetNodeMCPEndpoint(host=%q, mcp.bind_address=%q) = %q, want %q",
				tc.host, tc.bindAddress, got, tc.want)
		}
	}
}
