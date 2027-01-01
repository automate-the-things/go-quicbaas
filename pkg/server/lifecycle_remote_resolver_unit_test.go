//go:build !integration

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

// lifecycle_remote_resolver_unit_test.go covers ownListenHost: the host this
// server's listeners bind, and whether it names one host at all.

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// setAllBindAddresses enables REST, gRPC and MCP on one shared bind address.
func setAllBindAddresses(srv *Server, addr string) {
	srv.config.Server.REST.Enabled = true
	srv.config.Server.GRPC.Enabled = true
	srv.config.Server.MCP.Enabled = true
	srv.config.Server.REST.BindAddress = addr
	srv.config.Server.GRPC.BindAddress = addr
	srv.config.Server.MCP.BindAddress = addr
}

func TestOwnListenHost(t *testing.T) {
	for _, tc := range []struct {
		name     string
		host     string
		bind     string
		want     string
		wildcard bool
	}{
		{name: "an empty host is a wildcard", wildcard: true},
		{name: "the unspecified IPv4 host is a wildcard", host: "0.0.0.0", want: "0.0.0.0", wildcard: true},
		{name: "a named host stays", host: "central.example.com", want: "central.example.com"},
		{name: "a shared bind address wins over a wildcard host", host: "0.0.0.0", bind: "10.20.30.40", want: "10.20.30.40"},
		{name: "the unspecified IPv6 bind address is a wildcard", bind: "::", want: "::", wildcard: true},
		{name: "an IPv6 bind address is given bare", bind: "fd00::5", want: "fd00::5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := withTempServer(t)
			srv.config.Server.Host = tc.host
			if tc.bind != "" {
				setAllBindAddresses(srv, tc.bind)
			}
			host, wildcard := ownListenHost(&srv.config.Server)
			assert.Equal(t, tc.want, host)
			assert.Equal(t, tc.wildcard, wildcard)
		})
	}
}
