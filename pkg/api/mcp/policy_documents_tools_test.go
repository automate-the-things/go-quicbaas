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
	"errors"
	"fmt"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// mcpPolicyDocs is a documents.Servicer that records the tenant it was
// called with and answers err when set.
type mcpPolicyDocs struct {
	err    error
	tenant string
	docs   map[string]policy.Document
}

func (f *mcpPolicyDocs) Put(_ context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	f.tenant = tenant
	if f.err != nil {
		return policy.SignedDocument{}, f.err
	}
	if f.docs == nil {
		f.docs = map[string]policy.Document{}
	}
	f.docs[string(doc.Kind)+"/"+doc.Name] = doc
	return policy.SignedDocument{Document: doc, KeyID: "policy-signing-" + tenant}, nil
}

func (f *mcpPolicyDocs) Get(_ context.Context, tenant string, kind policy.Kind, name string) (policy.Document, error) {
	f.tenant = tenant
	if f.err != nil {
		return policy.Document{}, f.err
	}
	d, ok := f.docs[string(kind)+"/"+name]
	if !ok {
		return policy.Document{}, policy.ErrNotFound
	}
	return d, nil
}

func policyDocsRegistry(t *testing.T, svc documents.Servicer) *ToolRegistry {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	r := NewToolRegistry(nil, log)
	r.SetPolicyDocumentService(svc)
	return r
}

// policyDocsResult decodes a tool result into a policyDocumentResult.
func policyDocsResult(t *testing.T, v interface{}) policyDocumentResult {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var out policyDocumentResult
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func TestPolicyDocumentTools_Registered(t *testing.T) {
	r := policyDocsRegistry(t, nil)
	names := map[string]bool{}
	for _, tool := range r.ListTools() {
		names[tool.Name] = true
	}
	assert.True(t, names[policyDocumentsPutTool])
	assert.True(t, names[policyDocumentsGetTool])
}

func TestPolicyDocumentTools_PutThenGet(t *testing.T) {
	fake := &mcpPolicyDocs{}
	r := policyDocsRegistry(t, fake)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	res, err := r.executePolicyDocumentTool(ctx, policyDocumentsPutTool, map[string]interface{}{
		"kind": "admission", "name": "default", "version": float64(3), "spec": map[string]interface{}{"intake": "open"},
	})
	require.NoError(t, err)
	put := policyDocsResult(t, res)
	assert.Equal(t, "acme", fake.tenant)
	assert.Equal(t, "acme", put.Tenant)
	assert.Equal(t, uint64(3), put.Version)
	assert.Equal(t, "policy-signing-acme", put.KeyID)

	res, err = r.executePolicyDocumentTool(ctx, policyDocumentsGetTool, map[string]interface{}{"kind": "admission", "name": "default"})
	require.NoError(t, err)
	got := policyDocsResult(t, res)
	assert.Empty(t, got.KeyID, "get carries no key id")
	assert.JSONEq(t, `{"intake":"open"}`, string(got.Spec))
}

// A version above 2^53 and MaxUint64 sent as decimal strings, and a spec sent
// as JSON text, are stored and answered exactly: no token passes through
// float64 on the way in or out.
func TestPolicyDocumentTools_ExactNumbers(t *testing.T) {
	for _, version := range []string{"9007199254740993", "18446744073709551615"} {
		t.Run(version, func(t *testing.T) {
			fake := &mcpPolicyDocs{}
			r := policyDocsRegistry(t, fake)
			ctx := tenantctx.WithTenant(context.Background(), "acme")
			spec := `{"limit":9007199254740993,"max":18446744073709551615}`
			res, err := r.executePolicyDocumentTool(ctx, policyDocumentsPutTool, map[string]interface{}{
				"kind": "spend", "name": "cap", "version": version, "spec": spec,
			})
			require.NoError(t, err)
			stored := fake.docs["spend/cap"]
			assert.Equal(t, version, fmt.Sprint(stored.Version))
			assert.Equal(t, spec, string(stored.Spec))
			for _, out := range []interface{}{res, func() interface{} {
				got, err := r.executePolicyDocumentTool(ctx, policyDocumentsGetTool, map[string]interface{}{"kind": "spend", "name": "cap"})
				require.NoError(t, err)
				return got
			}()} {
				text, err := json.Marshal(out)
				require.NoError(t, err)
				assert.Contains(t, string(text), `"version":`+version)
				assert.Contains(t, string(text), `"limit":9007199254740993`)
				assert.Contains(t, string(text), `"max":18446744073709551615`)
			}
		})
	}
	r := policyDocsRegistry(t, &mcpPolicyDocs{})
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for name, args := range map[string]map[string]interface{}{
		"float above 2^53": {"version": float64(1 << 60)},
		// 9007199254740993 decodes to exactly 2^53: as ambiguous as above.
		"float at 2^53":               {"version": float64(1 << 53)},
		"spec object integer at 2^53": {"spec": map[string]interface{}{"limit": float64(9007199254740993)}},
		"spec object nested integer":  {"spec": map[string]interface{}{"windows": []interface{}{map[string]interface{}{"max": float64(-(1 << 60))}}}},
		"version overflow":            {"version": "18446744073709551616"},
		"version not decimal":         {"version": "1e3"},
		"spec text not object":        {"spec": `[1]`},
		"spec text invalid":           {"spec": `{"a":`},
	} {
		args["kind"], args["name"] = "spend", "cap"
		if _, ok := args["spec"]; !ok {
			args["spec"] = `{}`
		}
		_, err := r.executePolicyDocumentTool(ctx, policyDocumentsPutTool, args)
		assert.True(t, errors.Is(err, policy.ErrInvalidDoc) || errors.Is(err, policy.ErrInvalidSpec), "%s: %v", name, err)
	}
}

// TestPolicyDocumentTools_ObjectSpecSafeNumbersPass pins that the object form
// still signs numbers a float64 holds exactly, nested ones included, and a
// json.Number literal unchanged.
func TestPolicyDocumentTools_ObjectSpecSafeNumbersPass(t *testing.T) {
	fake := &mcpPolicyDocs{}
	r := policyDocsRegistry(t, fake)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := r.executePolicyDocumentTool(ctx, policyDocumentsPutTool, map[string]interface{}{
		"kind": "spend", "name": "cap", "version": float64(1<<53 - 1),
		"spec": map[string]interface{}{
			"limit":   float64(1<<53 - 1),
			"ratio":   0.25,
			"exact":   json.Number("9007199254740993"),
			"windows": []interface{}{map[string]interface{}{"max": float64(7)}},
		},
	})
	require.NoError(t, err)
	stored := fake.docs["spend/cap"]
	assert.Equal(t, uint64(1<<53-1), stored.Version)
	assert.JSONEq(t, `{"limit":9007199254740991,"ratio":0.25,"exact":9007199254740993,"windows":[{"max":7}]}`, string(stored.Spec))
	// JSONEq compares through float64, where 9007199254740993 and its rounded
	// neighbour are equal: the exact literal is compared on its own.
	dec := json.NewDecoder(bytes.NewReader(stored.Spec))
	dec.UseNumber()
	var spec map[string]interface{}
	require.NoError(t, dec.Decode(&spec))
	assert.Equal(t, json.Number("9007199254740993"), spec["exact"])
	assert.Equal(t, json.Number("9007199254740991"), spec["limit"])
}

// TestPolicyDocumentTools_WireNumbersKeepTheirLiterals pins, from the wire
// bytes of a tools/call request, that a fractional token a float64 rounds to
// an integer below 2^53 is never read as that integer: the version is
// refused and a spec number is signed as the literal sent, so the evaluator
// judges the token the caller wrote.
func TestPolicyDocumentTools_WireNumbersKeepTheirLiterals(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	call := func(t *testing.T, args string) mcpgo.CallToolRequest {
		t.Helper()
		var req mcpgo.CallToolRequest
		wire := `{"method":"tools/call","params":{"name":"` + policyDocumentsPutTool + `","arguments":` + args + `}}`
		require.NoError(t, json.Unmarshal([]byte(wire), &req))
		return req
	}

	req := call(t, `{"kind":"spend","name":"cap","version":1.0000000000000001,"spec":{"max":5}}`)
	require.Equal(t, float64(1), req.GetArguments()["version"], "mcp-go alone rounds the token")
	fake := &mcpPolicyDocs{}
	r := policyDocsRegistry(t, fake)
	_, err := r.executePolicyDocumentTool(ctx, policyDocumentsPutTool, ToolArguments(policyDocumentsPutTool, req))
	assert.True(t, errors.Is(err, policy.ErrInvalidDoc) || errors.Is(err, policy.ErrInvalidSpec), "fractional version: %v", err)
	assert.Empty(t, fake.docs, "nothing is signed for a fractional version")

	req = call(t, `{"kind":"spend","name":"cap","version":1,"spec":{"max":1.0000000000000001,"exact":9007199254740993}}`)
	_, err = r.executePolicyDocumentTool(ctx, policyDocumentsPutTool, ToolArguments(policyDocumentsPutTool, req))
	require.NoError(t, err)
	stored := string(fake.docs["spend/cap"].Spec)
	assert.Contains(t, stored, `"max":1.0000000000000001`)
	assert.Contains(t, stored, `"exact":9007199254740993`)

	// Another tool keeps mcp-go's decoding.
	other := call(t, `{"n":1.0000000000000001}`)
	other.Params.Name = "quicbaas_cache_config_get"
	assert.Equal(t, float64(1), ToolArguments(other.Params.Name, other)["n"])
}

func TestPolicyDocumentTools_ArgumentRefusals(t *testing.T) {
	fake := &mcpPolicyDocs{}
	r := policyDocsRegistry(t, fake)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	cases := map[string]map[string]interface{}{
		"missing kind":     {"name": "x", "spec": map[string]interface{}{}},
		"missing name":     {"kind": "admission", "spec": map[string]interface{}{}},
		"missing spec":     {"kind": "admission", "name": "x"},
		"spec not object":  {"kind": "admission", "name": "x", "spec": "nope"},
		"negative version": {"kind": "admission", "name": "x", "version": float64(-1), "spec": map[string]interface{}{}},
		"fraction version": {"kind": "admission", "name": "x", "version": 1.5, "spec": map[string]interface{}{}},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := r.executePolicyDocumentTool(ctx, policyDocumentsPutTool, args)
			assert.Error(t, err)
		})
	}
	_, err := r.executePolicyDocumentTool(ctx, policyDocumentsGetTool, map[string]interface{}{"kind": "admission"})
	assert.Error(t, err, "get without a name")
	assert.Empty(t, fake.tenant, "the service is never reached")
}

func TestPolicyDocumentTools_NilServiceUnavailable(t *testing.T) {
	r := policyDocsRegistry(t, nil)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := r.executePolicyDocumentTool(ctx, policyDocumentsGetTool, map[string]interface{}{"kind": "admission", "name": "x"})
	var unavailable *PolicyDocumentServiceUnavailableError
	assert.True(t, errors.As(err, &unavailable), "got %v", err)
	assert.ErrorIs(t, err, documents.ErrUnavailable)
}

func TestPolicyDocumentTools_RefusesAnotherTenant(t *testing.T) {
	fake := &mcpPolicyDocs{}
	r := policyDocsRegistry(t, fake)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := r.executePolicyDocumentTool(ctx, policyDocumentsPutTool, map[string]interface{}{
		"tenant_id": "other", "kind": "admission", "name": "x", "spec": map[string]interface{}{},
	})
	assert.Error(t, err)
	_, err = r.executePolicyDocumentTool(ctx, policyDocumentsGetTool, map[string]interface{}{"tenant_id": "other", "kind": "admission", "name": "x"})
	assert.Error(t, err)
	assert.Empty(t, fake.tenant, "the service is never reached")
}

func TestPolicyDocumentTools_ServiceErrorsPassThrough(t *testing.T) {
	r := policyDocsRegistry(t, &mcpPolicyDocs{err: policy.ErrStaleVersion})
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := r.executePolicyDocumentTool(ctx, policyDocumentsPutTool, map[string]interface{}{"kind": "admission", "name": "x", "spec": map[string]interface{}{}})
	assert.ErrorIs(t, err, policy.ErrStaleVersion)
}

// TestPolicyDocumentTools_ErrorsAreClassified pins that a policy refusal
// leaves the tool handler with its MCP class, not as an internal failure: a
// caller can tell a document to create from a stale write, a bad request or
// an outage to retry.
func TestPolicyDocumentTools_ErrorsAreClassified(t *testing.T) {
	cases := []struct {
		err  error
		code int
	}{
		{policy.ErrNotFound, mcptransport.MCPResourceNotFound},
		{policy.ErrStaleVersion, mcptransport.MCPPreconditionFailed},
		{policy.ErrInvalidSpec, mcptransport.MCPInvalidInput},
		{policy.ErrUnknownKind, mcptransport.MCPInvalidInput},
		{policy.ErrWrongTenant, mcptransport.MCPPermissionDenied},
		{policy.ErrOwnedKind, mcptransport.MCPPermissionDenied},
		{policy.ErrSystemKind, mcptransport.MCPPermissionDenied},
		{documents.ErrUnavailable, mcptransport.MCPServiceUnavailable},
	}
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for _, tc := range cases {
		t.Run(tc.err.Error(), func(t *testing.T) {
			r := policyDocsRegistry(t, &mcpPolicyDocs{err: fmt.Errorf("wrapped: %w", tc.err)})
			_, err := r.executePolicyDocumentTool(ctx, policyDocumentsGetTool, map[string]interface{}{"kind": "intake", "name": "x"})
			require.Error(t, err)
			result := ToolErrorResult(nil, policyDocumentsGetTool, err)
			toolErr, ok := result.StructuredContent.(mcptransport.ToolError)
			require.True(t, ok, "structured content %T", result.StructuredContent)
			assert.Equal(t, tc.code, toolErr.Code)
			assert.NotEqual(t, mcptransport.JSONRPCInternalError, toolErr.Code)
		})
	}
	// The unavailable service, wired as nil, is classified the same way.
	_, err := policyDocsRegistry(t, nil).executePolicyDocumentTool(ctx, policyDocumentsGetTool, map[string]interface{}{"kind": "intake", "name": "x"})
	toolErr := ToolErrorResult(nil, policyDocumentsGetTool, err).StructuredContent.(mcptransport.ToolError)
	assert.Equal(t, mcptransport.MCPServiceUnavailable, toolErr.Code)
	// A version that is not a whole number is a bad request.
	_, err = policyDocsRegistry(t, &mcpPolicyDocs{}).executePolicyDocumentTool(ctx, policyDocumentsPutTool, map[string]interface{}{"kind": "intake", "name": "x", "version": -1.0, "spec": map[string]interface{}{}})
	toolErr = ToolErrorResult(nil, policyDocumentsPutTool, err).StructuredContent.(mcptransport.ToolError)
	assert.Equal(t, mcptransport.MCPInvalidInput, toolErr.Code)
}
