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

// Package origin compares the origins of the URLs the SDK's HTTP transports
// send to.
package origin

import (
	"net/url"
	"strings"
)

// Same reports whether a and b name the same origin: the same scheme and
// host name, both without case, and the same port, the scheme's default port
// filled in where a URL names none. A nil URL has no origin, so it is never
// the same as another.
func Same(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && HostPort(a) == HostPort(b)
}

// HostPort returns u's lower-cased host and its port, the scheme's default
// port when u names none.
func HostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return strings.ToLower(u.Hostname()) + ":" + port
}
