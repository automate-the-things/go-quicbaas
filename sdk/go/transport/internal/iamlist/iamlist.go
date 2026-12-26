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

// Package iamlist maps the SDK's page size and page token onto a limit and an
// offset. The REST and MCP servers serve the IAM user, role and tenant lists
// by limit and offset with no usable total, so both transports share this one
// mapping: they ask for one row more than the page and say from it whether
// another page follows.
package iamlist

import (
	"encoding/json"
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const (
	// DefaultPageSize is the page size of a request that names none.
	DefaultPageSize = 100

	// MaxPageSize caps the page size, so that a page and its lookahead row
	// fit the servers' limit of 1000.
	MaxPageSize = 999
)

// Page is one window of a list.
type Page struct {
	// Size is the number of entries the page holds at most.
	Size int
	// Offset is the position of the page's first entry in the list.
	Offset int
}

// FromRequest reads the page a list request asks for from its page_size and
// page_token. A nil request is the first page of the default size. The token
// is the decimal offset of the page's first entry; any other token is refused
// with an invalid input error for op.
func FromRequest(op string, request map[string]interface{}) (Page, error) {
	page := Page{Size: pageSize(request["page_size"])}

	raw := request["page_token"]
	token, ok := raw.(string)
	if !ok && raw != nil {
		return Page{}, errors.NewInvalidInput(op, "invalid page token")
	}
	if token == "" {
		return page, nil
	}
	offset, err := strconv.ParseInt(token, 10, 32)
	if err != nil || offset < 0 {
		return Page{}, errors.NewInvalidInput(op, "invalid page token")
	}
	page.Offset = int(offset)
	return page, nil
}

// pageSize returns the page size v names: the default for none or for one of
// 0 or less, and at most MaxPageSize.
func pageSize(v interface{}) int {
	var size float64
	switch n := v.(type) {
	case int:
		size = float64(n)
	case int32:
		size = float64(n)
	case int64:
		size = float64(n)
	case float64:
		size = n
	case json.Number:
		// A number that does not parse leaves 0, which means the default.
		size, _ = n.Float64()
	}
	switch {
	case size >= MaxPageSize:
		return MaxPageSize
	case size >= 1:
		return int(size)
	default:
		return DefaultPageSize
	}
}

// Limit is the number of rows to ask the server for: the page and one
// lookahead row.
func (p Page) Limit() int {
	return p.Size + 1
}

// Trim cuts the rows under key in a server reply to the page and describes the
// page in a pagination object, in place of the server's limit, offset and
// total_count, which describe the lookahead window. It returns a copy; resp is
// not changed. A reply without a list under key is returned as it is.
func (p Page) Trim(resp interface{}, key string) interface{} {
	reply, ok := resp.(map[string]interface{})
	if !ok {
		return resp
	}
	rows, ok := reply[key].([]interface{})
	if !ok {
		return resp
	}

	hasMore := len(rows) > p.Size
	pagination := map[string]interface{}{
		"page_size": float64(p.Size),
		"has_more":  hasMore,
	}
	if hasMore {
		rows = rows[:p.Size:p.Size]
		pagination["next_page_token"] = strconv.Itoa(p.Offset + p.Size)
	}

	trimmed := make(map[string]interface{}, len(reply)+1)
	for k, v := range reply {
		switch k {
		case "limit", "offset", "total_count":
		default:
			trimmed[k] = v
		}
	}
	trimmed[key] = rows
	trimmed["pagination"] = pagination
	return trimmed
}
