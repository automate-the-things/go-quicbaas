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

import (
	"strings"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// tpmPolicyServiceName is the SDK service identifier for the go-xkms
// TPMPolicyService verbs.
const tpmPolicyServiceName = "quicbaas.TPMPolicy"

// isMCPTPMPolicyService reports whether service names the TPM-policy surface.
func isMCPTPMPolicyService(service string) bool {
	return strings.HasPrefix(service, tpmPolicyServiceName) || service == "TPMPolicy"
}

// newTPMPolicyUnsupportedError is the typed refusal for every TPM-policy
// verb on MCP. The server's xkms tool set registers no TPM-policy tools, so
// the transport fails fast instead of calling a tool that does not exist;
// REST, QUIC, gRPC and Unix serve these verbs.
func newTPMPolicyUnsupportedError(method string) error {
	return errors.NewUnimplemented("mcp.tpmPolicy."+method,
		"the MCP server registers no TPM-policy tools; use the REST, QUIC, gRPC or Unix transport")
}
