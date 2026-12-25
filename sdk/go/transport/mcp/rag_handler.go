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

// rag_handler.go adapts the RAG client's Query and BuildContext verbs to the
// quicbaas_rag_query and quicbaas_rag_build_context MCP tools
// (pkg/api/mcp/rag_tools.go). The tool schema is string-typed where the SDK
// request is not: min_score and include_citations travel as strings and the
// build-context results as a JSON string, so the generic argument conversion
// cannot serve these verbs. The results decode into the client's typed
// responses, which the RAG client type-asserts on.

package mcp

import (
	"encoding/json"
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/rag"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// ragServiceName is the service name the RAG client sends.
const ragServiceName = "quicbaas.RAG"

// isMCPRAGService reports whether the service name targets RAG.
func isMCPRAGService(service string) bool {
	return service == ragServiceName || service == "RAG"
}

// ragVerbs are the RAG methods. Keep in sync with pkg/api/mcp/rag_mcp.go
// (handleRAGQuery, handleRAGBuildContext).
var ragVerbs = map[string]toolVerb{
	"Query": {
		tool:   "quicbaas_rag_query",
		args:   ragQueryArgs,
		check:  requireRAGResultCount,
		decode: decodeRAGQuery,
	},
	"BuildContext": {
		tool:   "quicbaas_rag_build_context",
		args:   ragBuildContextArgs,
		check:  requireRAGResultCount,
		decode: decodeRAGBuildContext,
	},
}

// newRAGUnsupportedError refuses a RAG method no MCP tool serves.
func newRAGUnsupportedError(method string) error {
	return errors.NewUnimplemented("mcp.rag."+method, "method not exposed by the RAG MCP tool set")
}

// ragQueryArgs builds the quicbaas_rag_query arguments. As over gRPC and
// REST, an omitted min_score takes the server's default and a sent 0
// disables the filter, so min_score is sent when the caller set it or gave a
// nonzero threshold.
func ragQueryArgs(req interface{}) (map[string]interface{}, error) {
	r, ok := req.(*rag.QueryRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("mcp.rag.Query", "request must be a *rag.QueryRequest")
	}
	args := map[string]interface{}{
		"query":             r.Query,
		"namespace":         r.Namespace,
		"include_citations": strconv.FormatBool(r.IncludeCitations),
	}
	if r.TopK != 0 {
		args["top_k"] = r.TopK
	}
	if r.MaxTokens != 0 {
		args["max_tokens"] = r.MaxTokens
	}
	if r.MinScoreSet || r.MinScore != 0 {
		args["min_score"] = strconv.FormatFloat(float64(r.MinScore), 'g', -1, 32)
	}
	if r.Template != "" {
		args["template"] = r.Template
	}
	if r.Model != "" {
		args["model"] = r.Model
	}
	return args, nil
}

// ragBuildContextArgs builds the quicbaas_rag_build_context arguments; the
// tool takes its results as a JSON array in a string.
func ragBuildContextArgs(req interface{}) (map[string]interface{}, error) {
	r, ok := req.(*rag.BuildContextRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("mcp.rag.BuildContext", "request must be a *rag.BuildContextRequest")
	}
	type resultInput struct {
		Content  string            `json:"content"`
		Score    float32           `json:"score"`
		Metadata map[string]string `json:"metadata,omitempty"`
	}
	results := make([]resultInput, len(r.Results))
	for i, in := range r.Results {
		results[i] = resultInput{Content: in.Content, Score: in.Score, Metadata: in.Metadata}
	}
	raw, err := json.Marshal(results)
	if err != nil {
		return nil, errors.NewInvalidInput("mcp.rag.BuildContext", "results do not encode as JSON: "+err.Error())
	}
	args := map[string]interface{}{
		"results":           string(raw),
		"include_citations": strconv.FormatBool(r.IncludeCitations),
	}
	if r.MaxTokens != 0 {
		args["max_tokens"] = r.MaxTokens
	}
	if r.Template != "" {
		args["template"] = r.Template
	}
	if r.TruncationStrategy != "" {
		args["truncation_strategy"] = r.TruncationStrategy
	}
	return args, nil
}

// requireRAGResultCount refuses a result without a numeric result_count, so a
// malformed result never reads as an empty context.
func requireRAGResultCount(op string, m map[string]interface{}) error {
	switch m["result_count"].(type) {
	case float64, json.Number:
		return nil
	}
	return errors.New(errors.CodeInternal, op, "tool result has no numeric result_count")
}

func decodeRAGQuery(m map[string]interface{}) interface{} {
	return &rag.QueryResponse{
		Context:     getResultString(m, "context"),
		Tokens:      int(getResultInt64(m, "tokens")),
		Truncated:   getResultBool(m, "truncated"),
		ResultCount: int(getResultInt64(m, "result_count")),
		Citations:   decodeRAGCitations(m),
	}
}

func decodeRAGBuildContext(m map[string]interface{}) interface{} {
	return &rag.BuildContextResponse{
		Context:     getResultString(m, "context"),
		Tokens:      int(getResultInt64(m, "tokens")),
		Truncated:   getResultBool(m, "truncated"),
		ResultCount: int(getResultInt64(m, "result_count")),
		Citations:   decodeRAGCitations(m),
	}
}

// decodeRAGCitations decodes the citations array; an absent array is nil.
func decodeRAGCitations(m map[string]interface{}) []rag.Citation {
	list, ok := m["citations"].([]interface{})
	if !ok {
		return nil
	}
	citations := make([]rag.Citation, 0, len(list))
	for _, item := range list {
		cm, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		citations = append(citations, rag.Citation{
			Index:     int(getResultInt64(cm, "index")),
			FilePath:  getResultString(cm, "file_path"),
			StartLine: int(getResultInt64(cm, "start_line")),
			EndLine:   int(getResultInt64(cm, "end_line")),
			Score:     float32(getResultFloat64(cm, "score")),
		})
	}
	return citations
}
