// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"net"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// eventIngestHost returns the host the gRPC listener binds, which the
// event_ingest URL advertises. When the embedded node serves the network
// listeners it binds them all on NodeListenHost, which honours a
// per-protocol bind_address; otherwise the gRPC bind_address, or
// server.host when it is unset. A wildcard host is returned as is: the
// handler rewrites it per request.
func eventIngestHost(cfg *config.Config) string {
	// A configured DNS server.host is what peers resolve and what the
	// node's certificates name, so it wins over the bind address.
	if name := configuredPublicName(cfg); name != "" {
		return name
	}
	if cfg.NetworkServing() {
		if host, _, ok := cfg.Server.NodeListenHost(); ok {
			return host
		}
	}
	return cfg.Server.ResolveBindHost(strings.TrimSpace(cfg.Server.GRPC.BindAddress))
}

// configuredPublicName returns the operator-configured server.host when it
// is a routable DNS name: neither an unroutable placeholder (empty, a
// wildcard, loopback, localhost) nor an IP literal. Otherwise it returns "".
func configuredPublicName(cfg *config.Config) string {
	host := strings.TrimSpace(cfg.Server.Host)
	if unroutableAdvertisedHost(host) || net.ParseIP(host) != nil {
		return ""
	}
	return host
}

// formatEventIngestURL builds the "https://host:port" URL the REST
// agent-register handler advertises to enrolling daemons as the gRPC
// PushEvents target. An IPv6 host is bracketed. The host is the configured
// listener host verbatim; if it is a wildcard (0.0.0.0 / ::) the handler
// rewrites it per-request to the agent's view of the daemon (the request's
// Host header) so the daemon dials a target it can reach.
func formatEventIngestURL(host string, port int) string {
	return "https://" + net.JoinHostPort(host, strconv.Itoa(port))
}
