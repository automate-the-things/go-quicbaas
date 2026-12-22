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

import "strings"

// dynamicSecretsServiceName is the SDK service identifier for the dynamic
// secrets surface.
const dynamicSecretsServiceName = "quicbaas.DynamicSecrets"

// isMCPDynamicSecretsService reports whether service targets the dynamic
// secrets surface. Its verbs are served on the node's derived tools
// (derived_services.go).
func isMCPDynamicSecretsService(service string) bool {
	return strings.HasPrefix(service, dynamicSecretsServiceName)
}
