//go:build mcp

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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	policyDocumentsPutTool = "quicbaas_policy_documents_put"
	policyDocumentsGetTool = "quicbaas_policy_documents_get"
)

// PolicyDocumentServiceUnavailableError is returned by every policy documents
// tool when no documents service is wired.
type PolicyDocumentServiceUnavailableError struct{}

func (e *PolicyDocumentServiceUnavailableError) Error() string {
	return "policy document service unavailable: not configured"
}

// Unwrap lets errors.Is match documents.ErrUnavailable.
func (e *PolicyDocumentServiceUnavailableError) Unwrap() error {
	return documents.ErrUnavailable
}

// errPolicyDocumentVersion is answered for a version that is not a
// non-negative whole number.
var errPolicyDocumentVersion = fmt.Errorf("%w: policy documents: version must be a non-negative integer", policy.ErrInvalidDoc)

// errPolicyDocumentSpec is answered for a spec that is not a JSON object.
var errPolicyDocumentSpec = fmt.Errorf("%w: policy documents: spec must be a JSON object", policy.ErrInvalidSpec)

func policyDocumentToolSchema(required []string, properties map[string]interface{}) map[string]interface{} {
	properties["tenant_id"] = map[string]interface{}{"type": "string", "description": "Tenant whose documents to act on; only the caller's own tenant is allowed. Optional."}
	properties["kind"] = map[string]interface{}{"type": "string", "description": "Policy kind, e.g. admission."}
	properties["name"] = map[string]interface{}{"type": "string", "description": "Document name."}
	return map[string]interface{}{"type": "object", "properties": properties, "required": append([]string{"kind", "name"}, required...)}
}

var policyDocumentToolDefinitions = []ToolDefinition{
	{Name: policyDocumentsPutTool, Description: "Sign a policy document with the tenant's own policy key and store it. A lower version than the stored one is refused.",
		InputSchema: policyDocumentToolSchema([]string{"spec"}, map[string]interface{}{
			"version": map[string]interface{}{"type": []string{"integer", "string"}, "minimum": 0, "description": "Document version: an integer, or a decimal string, which keeps a version above 2^53 exact."},
			"spec":    map[string]interface{}{"type": []string{"object", "string"}, "description": "The kind's JSON spec: an object, or a string holding the object's JSON text, which keeps its integer tokens exact."},
		})},
	{Name: policyDocumentsGetTool, Description: "Read a stored policy document back, verified.",
		InputSchema: policyDocumentToolSchema(nil, map[string]interface{}{})},
}

// registerPolicyDocumentTools registers the policy documents tools.
func (r *ToolRegistry) registerPolicyDocumentTools() {
	for _, tool := range policyDocumentToolDefinitions {
		r.addTool(tool)
	}
}

func isPolicyDocumentTool(name string) bool {
	return name == policyDocumentsPutTool || name == policyDocumentsGetTool
}


// ToolArguments answers a tool call's arguments for the registry. A policy
// document tool's arguments are decoded again from the wire bytes with every
// number kept as the literal sent (json.Number): mcp-go decodes them through
// float64, where 1.0000000000000001 already reads as 1 and passes any range
// check, so the version and spec are validated and signed from the original
// tokens. Other tools, and a call built in-process (no wire bytes), keep
// mcp-go's decoding.
func ToolArguments(name string, req mcpgo.CallToolRequest) map[string]interface{} {
	if isPolicyDocumentTool(name) && len(req.Params.RawArguments) > 0 {
		dec := json.NewDecoder(bytes.NewReader(req.Params.RawArguments))
		dec.UseNumber()
		var args map[string]interface{}
		if err := dec.Decode(&args); err == nil && args != nil {
			return args
		}
	}
	return req.GetArguments()
}

// SetPolicyDocumentService wires the signed policy documents service. Passing
// nil takes the tools offline.
func (r *ToolRegistry) SetPolicyDocumentService(svc documents.Servicer) {
	r.policyDocsMu.Lock()
	defer r.policyDocsMu.Unlock()
	r.policyDocs = svc
}

func (r *ToolRegistry) policyDocumentService() documents.Servicer {
	r.policyDocsMu.RLock()
	defer r.policyDocsMu.RUnlock()
	return r.policyDocs
}

// policyDocumentResult is a stored document; key_id is empty on get.
type policyDocumentResult struct {
	Tenant  string          `json:"tenant"`
	Kind    string          `json:"kind"`
	Name    string          `json:"name"`
	Version uint64          `json:"version"`
	Spec    json.RawMessage `json:"spec"`
	KeyID   string          `json:"key_id,omitempty"`
}

func policyDocumentToResult(d policy.Document) policyDocumentResult {
	return policyDocumentResult{Tenant: d.Tenant, Kind: string(d.Kind), Name: d.Name, Version: d.Version, Spec: d.Spec}
}

// executePolicyDocumentTool runs one policy documents tool for the caller's
// own tenant: naming another tenant is refused before the service is reached.
func (r *ToolRegistry) executePolicyDocumentTool(ctx context.Context, name string, args map[string]interface{}) (interface{}, error) {
	if !isPolicyDocumentTool(name) {
		return nil, api.NewUnknownToolError(name)
	}
	svc := r.policyDocumentService()
	if svc == nil {
		return nil, &PolicyDocumentServiceUnavailableError{}
	}
	tenantID, err := tenantctx.Target(ctx, "mcp.PolicyDocuments", getString(args, "tenant_id"))
	if err != nil {
		return nil, err
	}
	kind := getString(args, "kind")
	if kind == "" {
		return nil, api.NewRequiredFieldError("kind")
	}
	docName := getString(args, "name")
	if docName == "" {
		return nil, api.NewRequiredFieldError("name")
	}
	if name == policyDocumentsGetTool {
		doc, err := svc.Get(ctx, tenantID, policy.Kind(kind), docName)
		if err != nil {
			return nil, err
		}
		return marshalEntityResult(policyDocumentToResult(doc))
	}
	version, err := policyDocumentVersion(args["version"])
	if err != nil {
		return nil, err
	}
	rawSpec, ok := args["spec"]
	if !ok || rawSpec == nil {
		return nil, api.NewRequiredFieldError("spec")
	}
	spec, err := policyDocumentSpec(rawSpec)
	if err != nil {
		return nil, err
	}
	sd, err := svc.Put(ctx, tenantID, policy.Document{
		Kind:    policy.Kind(kind),
		Name:    docName,
		Tenant:  tenantID,
		Version: version,
		Spec:    spec,
	})
	if err != nil {
		return nil, err
	}
	out := policyDocumentToResult(sd.Document)
	out.KeyID = sd.KeyID
	return marshalEntityResult(out)
}

// policyDocumentVersion reads the optional version argument.
func policyDocumentVersion(v interface{}) (uint64, error) {
	switch n := v.(type) {
	case nil:
		return 0, nil
	case float64:
		// A float64 is exact only below 2^53: 2^53 itself is also what
		// 2^53+1 rounds to, so it is as ambiguous as any larger value. Such a
		// version must come as a decimal string or a json.Number.
		if n < 0 || n != math.Trunc(n) || n >= maxExactFloatInteger {
			return 0, errPolicyDocumentVersion
		}
		return uint64(n), nil
	case int:
		if n < 0 {
			return 0, errPolicyDocumentVersion
		}
		return uint64(n), nil
	case int64:
		if n < 0 {
			return 0, errPolicyDocumentVersion
		}
		return uint64(n), nil
	case uint64:
		return n, nil
	case string:
		return parsePolicyDocumentVersion(n)
	case json.Number:
		return parsePolicyDocumentVersion(n.String())
	default:
		return 0, errPolicyDocumentVersion
	}
}

// parsePolicyDocumentVersion parses a decimal uint64 version token.
func parsePolicyDocumentVersion(s string) (uint64, error) {
	u, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, errPolicyDocumentVersion
	}
	return u, nil
}

// policyDocumentSpec answers the spec argument's JSON text. A string holds
// the spec's JSON text as sent, so its integer tokens are kept exact; an
// object is re-encoded: its json.Number literals (the wire form, see
// ToolArguments) are written as sent, and a float64 is checked below.
// Either must be a JSON object.
func policyDocumentSpec(v interface{}) (json.RawMessage, error) {
	switch spec := v.(type) {
	case string:
		trimmed := strings.TrimSpace(spec)
		if !strings.HasPrefix(trimmed, "{") || !json.Valid([]byte(trimmed)) {
			return nil, errPolicyDocumentSpec
		}
		return json.RawMessage(trimmed), nil
	case map[string]interface{}:
		// The object form's numbers were decoded as float64 before they got
		// here: an integer at or beyond 2^53 may already be another integer
		// (9007199254740993 arrives as 9007199254740992), so it is refused
		// rather than signed. Such a spec must come as JSON text.
		if err := checkExactSpecNumbers(spec); err != nil {
			return nil, err
		}
		raw, err := json.Marshal(spec)
		if err != nil {
			return nil, errPolicyDocumentSpec
		}
		return raw, nil
	default:
		return nil, errPolicyDocumentSpec
	}
}

// maxExactFloatInteger is 2^53: the first integer a float64 cannot tell from
// its neighbour (2^53+1 rounds to it).
const maxExactFloatInteger = 1 << 53

// checkExactSpecNumbers walks a decoded spec, nested objects and arrays
// included, and refuses any float64 integer whose magnitude is 2^53 or more:
// the value the caller sent cannot be known, so it is never signed. A
// json.Number keeps its literal and passes.
func checkExactSpecNumbers(v interface{}) error {
	switch n := v.(type) {
	case float64:
		if n == math.Trunc(n) && math.Abs(n) >= maxExactFloatInteger {
			return fmt.Errorf("%w: the integer %s is beyond the exact range of a JSON number in the object form; send spec as JSON text", errPolicyDocumentSpec, strconv.FormatFloat(n, 'f', -1, 64))
		}
	case map[string]interface{}:
		for _, e := range n {
			if err := checkExactSpecNumbers(e); err != nil {
				return err
			}
		}
	case []interface{}:
		for _, e := range n {
			if err := checkExactSpecNumbers(e); err != nil {
				return err
			}
		}
	}
	return nil
}
