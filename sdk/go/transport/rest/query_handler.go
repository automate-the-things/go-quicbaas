// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

// handleQueryExecute serves query.Client.Execute over the server's
// GET /api/v1/query/{type}/{index}?value= route. The route matches one exact
// index value and serves no paging, so a request that needs more is refused
// before anything is sent. A retryable error is retried as configured.
func (t *Transport) handleQueryExecute(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*query.QueryRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(queryExecuteOp, "invalid request type, expected *query.QueryRequest")
	}
	endpoint, err := queryEndpoint(r)
	if err != nil {
		return nil, err
	}
	return t.retry(ctx, func() (interface{}, error) {
		var reply struct {
			Results []struct {
				ID   uint64          `json:"id"`
				Data json.RawMessage `json:"data"`
			} `json:"results"`
		}
		if err := t.doJSONRequestWithHeaders(ctx, http.MethodGet, endpoint, nil, &reply, namedTenantHeaders(ctx)); err != nil {
			return nil, err
		}
		results := make([]query.QueryResult, 0, len(reply.Results))
		for _, item := range reply.Results {
			results = append(results, query.QueryResult{
				Key:   strconv.FormatUint(item.ID, 10),
				Value: item.Data,
			})
		}
		return &query.QueryResponse{Results: results}, nil
	})
}

// queryEndpoint builds the route of r, refusing what the route cannot carry.
func queryEndpoint(r *query.QueryRequest) (string, error) {
	if r.Operator != query.OpEqual {
		return "", errors.NewUnimplemented(queryExecuteOp,
			"the REST query route matches by equality only: operator "+r.Operator.String()+" is not supported")
	}
	// Sending Limit or Cursor would drop them and report a single page as
	// complete.
	if r.Limit != 0 || r.Cursor != "" {
		return "", errors.NewUnimplemented(queryExecuteOp,
			"the REST query routes serve no paging: Limit and Cursor are not supported")
	}
	if r.EntityType == "" || r.Index == "" {
		return "", errors.NewInvalidInput(queryExecuteOp, "entity type and index are required")
	}
	value := queryValueString(r.Value)
	if value == "" {
		return "", errors.NewInvalidInput(queryExecuteOp, "value is required")
	}
	return "/api/v1/query/" + url.PathEscape(r.EntityType) + "/" + url.PathEscape(r.Index) +
		"?value=" + url.QueryEscape(value), nil
}

// queryValueString renders an index value as the text the route matches.
func queryValueString(v interface{}) string {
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
