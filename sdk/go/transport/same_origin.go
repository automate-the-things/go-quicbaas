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

package transport

import (
	"net/url"
	"strings"
)

// SameOrigin reports whether a and b name the same origin: the same scheme
// and host name, both without case, and the same port, the scheme's default
// port filled in where a URL names none. The REST and MCP transports use it
// to keep every redirect of an object request on the origin of the hop it
// came from.
func SameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && redirectHostPort(a) == redirectHostPort(b)
}
