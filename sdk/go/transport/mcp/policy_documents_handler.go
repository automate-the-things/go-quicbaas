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
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// SupportsPolicyDocuments declares the policy documents service on the MCP
// transport.
func (t *Transport) SupportsPolicyDocuments() bool { return true }

var _ policydocuments.CapableTransport = (*Transport)(nil)

// isMCPPolicyDocumentsService reports whether the service name is the policy
// documents service.
func isMCPPolicyDocumentsService(service string) bool {
	svc := service
	if idx := strings.LastIndex(service, "."); idx >= 0 {
		svc = service[idx+1:]
	}
	return svc == "PolicyDocuments"
}

// policyDocumentArgs builds a tool's arguments. A put carries its version as
// a decimal string and its spec as the spec's JSON text: the MCP layer decodes
// a JSON number argument through float64, which would round a revision or a
// spec integer above 2^53 before it is signed.
func policyDocumentArgs(op string, verb promptVerb, req interface{}) (map[string]interface{}, error) {
	put, ok := req.(*policydocuments.PutRequest)
	if !ok {
		return verb.args(op, req)
	}
	if put == nil {
		return nil, errors.NewInvalidInput(op, "invalid request type")
	}
	args := map[string]interface{}{
		"kind":    put.Kind,
		"name":    put.Name,
		"version": strconv.FormatUint(put.Version, 10),
	}
	if put.TenantID != "" {
		args["tenant_id"] = put.TenantID
	}
	if len(put.Spec) > 0 {
		args["spec"] = string(put.Spec)
	}
	return args, nil
}

// policyDocumentVerbs is the closed policy documents tool set. The SDK
// request's JSON names are the tool's argument names, so the prompt verb
// shape applies unchanged.
var policyDocumentVerbs = map[string]promptVerb{
	"Put": newPromptVerb[policydocuments.PutRequest, policydocuments.Document]("quicbaas_policy_documents_put"),
	"Get": newPromptVerb[policydocuments.GetRequest, policydocuments.Document]("quicbaas_policy_documents_get"),
}

// requestPolicyDocument calls the tool behind a policy documents method and
// decodes its answer.
func (t *Transport) requestPolicyDocument(ctx context.Context, method string, req interface{}) (interface{}, error) {
	op := "mcp.policydocuments." + method
	verb, ok := policyDocumentVerbs[method]
	if !ok {
		return nil, errors.NewUnimplemented(op, "policy documents method is not exposed by the MCP tool set")
	}
	arguments, err := policyDocumentArgs(op, verb, req)
	if err != nil {
		return nil, err
	}
	// The result is decoded with exact numbers, so a version or spec integer
	// above 2^53 keeps its token when it is re-encoded below.
	result, err := t.callToolExact(ctx, verb.tool, arguments)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.NewInternal(op, "empty tool result")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, op, "failed to re-encode the tool result")
	}
	return verb.decode(op, raw)
}
