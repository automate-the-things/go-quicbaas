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
	"encoding/json"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/prompt"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// SupportsPrompts declares the Prompts service on the MCP transport. Its
// verbs are served on the node's derived tools (derived_services.go).
func (t *Transport) SupportsPrompts() bool { return true }

var _ prompt.PromptsCapableTransport = (*Transport)(nil)

// isMCPPromptsService reports whether the service name is the Prompts service.
func isMCPPromptsService(service string) bool {
	svc := service
	if idx := strings.LastIndex(service, "."); idx >= 0 {
		svc = service[idx+1:]
	}
	return svc == "Prompts"
}

// promptVerb binds one SDK method to the hand-named tool that serves it (the
// policy documents tool set uses it). The SDK request's JSON names are the
// tool's argument names, so args encodes the request as-is; decode reads the
// result into the SDK answer type.
type promptVerb struct {
	tool   string
	args   func(op string, req interface{}) (map[string]interface{}, error)
	decode func(op string, raw []byte) (interface{}, error)
}

// newPromptVerb builds the verb for a request type Req answered by Resp.
func newPromptVerb[Req, Resp any](tool string) promptVerb {
	return promptVerb{tool: tool, args: promptArgs[Req], decode: decodePromptResult[Resp]}
}

// promptArgs asserts the request type and encodes it as tool arguments.
func promptArgs[Req any](op string, req interface{}) (map[string]interface{}, error) {
	r, ok := req.(*Req)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(op, "invalid request type")
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, op, "failed to encode the tool arguments")
	}
	var arguments map[string]interface{}
	if err := json.Unmarshal(raw, &arguments); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, op, "failed to encode the tool arguments")
	}
	return arguments, nil
}

// decodePromptResult reads a re-encoded tool result into Resp.
func decodePromptResult[Resp any](op string, raw []byte) (interface{}, error) {
	var out Resp
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, op, "failed to decode the tool result")
	}
	return &out, nil
}
