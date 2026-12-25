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

// query_handler.go adapts the Query client's Execute verb to
// GET /api/v1/query/{type}/{index}. The route matches one exact index value,
// so another operator is refused here; refuseQueryPaging refuses a Limit or a
// Cursor.

package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/query"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const (
	queryServiceName = "quicbaas.Query"
	queryExecuteOp   = "rest.Query.Execute"
)

// queryWireResponse is the route's reply.
type queryWireResponse struct {
	Results []struct {
		ID   uint64          `json:"id"`
		Data json.RawMessage `json:"data"`
	} `json:"results"`
}

// executeQuery sends a Query client request to the served route.
func (t *Transport) executeQuery(ctx context.Context, req interface{}) (interface{}, error) {
	endpoint, err := queryEndpoint(req)
	if err != nil {
		return nil, err
	}
	var reply queryWireResponse
	if err := t.doJSONRequestWithHeaders(ctx, http.MethodGet, endpoint, nil, &reply, namedTenantHeaders(ctx)); err != nil {
		return nil, err
	}
	resp := &query.QueryResponse{Results: make([]query.QueryResult, 0, len(reply.Results))}
	for _, entity := range reply.Results {
		data := []byte(entity.Data)
		if data == nil {
			data = []byte{}
		}
		resp.Results = append(resp.Results, query.QueryResult{Key: strconv.FormatUint(entity.ID, 10), Value: data})
	}
	return resp, nil
}

// queryEndpoint returns the path and query of a request, refusing what the
// route cannot carry.
func queryEndpoint(req interface{}) (string, error) {
	r, ok := req.(*query.QueryRequest)
	if !ok || r == nil {
		return "", errors.NewInvalidInput(queryExecuteOp, "invalid request type, expected *query.QueryRequest")
	}
	if r.Operator != query.OpEqual {
		return "", errors.NewUnimplemented(queryExecuteOp, "the REST query route cannot carry operator "+r.Operator.String())
	}
	if r.EntityType == "" {
		return "", errors.NewInvalidInput(queryExecuteOp, "entity type is required")
	}
	if r.Index == "" {
		return "", errors.NewInvalidInput(queryExecuteOp, "index is required")
	}
	value := queryValueText(r.Value)
	if value == "" {
		return "", errors.NewInvalidInput(queryExecuteOp, "value is required")
	}
	return "/api/v1/query/" + url.PathEscape(r.EntityType) + "/" + url.PathEscape(r.Index) +
		"?value=" + url.QueryEscape(value), nil
}

// queryValueText renders an index value as the text the route matches; a nil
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
