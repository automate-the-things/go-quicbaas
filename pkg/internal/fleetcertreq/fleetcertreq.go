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

// Package fleetcertreq lets the server ask pkg/service for a certificate
// issued for client authentication alone. The choice lives in an unexported
// field of service.FleetNodeCertificateRequest; pkg/service installs the
// function that sets it, so no caller outside the module reaches it.
package fleetcertreq

// markClientAuthOnly is installed by pkg/service (SetClientAuthOnlyMarker).
var markClientAuthOnly func(req any) bool

// SetClientAuthOnlyMarker installs the function MarkClientAuthOnly calls.
// pkg/service installs it when it is initialised.
func SetClientAuthOnlyMarker(mark func(req any) bool) {
	markClientAuthOnly = mark
}

// MarkClientAuthOnly marks req, a *service.FleetNodeCertificateRequest, to be
// issued for client authentication only: clientAuth alone in its extended key
// usage and no DNS names. It reports false, leaving req unchanged, when req is
// not such a request or no marker is installed.
func MarkClientAuthOnly(req any) bool {
	if markClientAuthOnly == nil {
		return false
	}
	return markClientAuthOnly(req)
}
