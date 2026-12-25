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

// query_handler.go adapts the Query client's Execute verb to the
// quicbaas_query MCP tool. The tool matches one exact index value, carries it
// as text and pages nothing, so a request that needs more is refused here.

package mcp

import (
	"context"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/query"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const (
	queryTool      = "quicbaas_query"
	queryExecuteOp = "mcp.query.Execute"
)

// isMCPQueryService reports whether the service name targets Query.
func isMCPQueryService(service string) bool {
	return trimServiceName(service) == "Query"
}

// executeQuery sends a Query client request to the served tool and joins the
// pages of its reply.
func (t *Transport) executeQuery(ctx context.Context, req interface{}) (interface{}, error) {
	args, err := queryToolArgs(req)
	if err != nil {
		return nil, err
	}
	result, err := t.callToolExact(ctx, queryTool, args)
	if err != nil {
		return nil, err
	}
	resp := &query.QueryResponse{Results: []query.QueryResult{}}
	// The tool answers null when nothing matches.
	if result == nil {
		return resp, nil
	}
	var pages []*service.QueryResponse
	if err := decodeToolResult(queryExecuteOp, result, &pages); err != nil {
		return nil, err
	}
	for _, page := range pages {
		if page == nil {
			continue
		}
		for _, entity := range page.Entities {
			if entity == nil {
				continue
			}
			if entity.ID >= maxExactID {
				return nil, errors.New(errors.CodeInternal, queryExecuteOp,
					fmt.Sprintf("the MCP tool rounds an entity ID of %d or more, so the key of a result would be wrong", maxExactID))
			}
			data := entity.Data
			if data == nil {
				data = []byte{}
			}
			resp.Results = append(resp.Results, query.QueryResult{Key: strconv.FormatUint(entity.ID, 10), Value: data})
		}
	}
	return resp, nil
}

// queryToolArgs converts a request to the tool's arguments, refusing what the
// tool cannot carry.
func queryToolArgs(req interface{}) (map[string]interface{}, error) {
	r, ok := req.(*query.QueryRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(queryExecuteOp, "invalid request type, expected *query.QueryRequest")
	}
	if r.Operator != query.OpEqual {
		return nil, errors.NewUnimplemented(queryExecuteOp, "the MCP query tool cannot carry operator "+r.Operator.String())
	}
	if r.Limit != 0 || r.Cursor != "" {
		return nil, errors.NewUnimplemented(queryExecuteOp,
			"the MCP query tool serves no paging: Limit and Cursor are not supported")
	}
	if r.EntityType == "" {
		return nil, errors.NewInvalidInput(queryExecuteOp, "entity type is required")
	}
	if r.Index == "" {
		return nil, errors.NewInvalidInput(queryExecuteOp, "index is required")
	}
	value := queryValueText(r.Value)
	if value == "" {
		return nil, errors.NewInvalidInput(queryExecuteOp, "value is required")
	}
	if !utf8.ValidString(value) {
		return nil, errors.NewInvalidInput(queryExecuteOp, "the value is not valid UTF-8, which the MCP tool requires")
	}
	return map[string]interface{}{"entityType": r.EntityType, "indexName": r.Index, "value": value}, nil
}

// queryValueText renders an index value as the text the tool matches; a nil
// value renders empty.
func queryValueText(v interface{}) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case []byte:
		return string(val)
	default:
		return fmt.Sprint(val)
	}
}
