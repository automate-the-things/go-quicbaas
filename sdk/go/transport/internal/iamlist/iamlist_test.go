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

package iamlist

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

func TestFromRequest_PageSize(t *testing.T) {
	tests := []struct {
		name    string
		request map[string]interface{}
		want    int
	}{
		{"nil request", nil, DefaultPageSize},
		{"no page size", map[string]interface{}{}, DefaultPageSize},
		{"zero", map[string]interface{}{"page_size": 0}, DefaultPageSize},
		{"negative", map[string]interface{}{"page_size": -5}, DefaultPageSize},
		{"not a number", map[string]interface{}{"page_size": "7"}, DefaultPageSize},
		{"malformed json.Number", map[string]interface{}{"page_size": json.Number("x")}, DefaultPageSize},
		{"NaN", map[string]interface{}{"page_size": math.NaN()}, DefaultPageSize},
		{"at the cap", map[string]interface{}{"page_size": 999}, MaxPageSize},
		{"over the cap", map[string]interface{}{"page_size": 1000}, MaxPageSize},
		{"far over the cap", map[string]interface{}{"page_size": math.MaxFloat64}, MaxPageSize},
		{"int", map[string]interface{}{"page_size": int(7)}, 7},
		{"int32", map[string]interface{}{"page_size": int32(7)}, 7},
		{"int64", map[string]interface{}{"page_size": int64(7)}, 7},
		{"float64", map[string]interface{}{"page_size": float64(7)}, 7},
		{"json.Number", map[string]interface{}{"page_size": json.Number("7")}, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := FromRequest("op", tt.request)
			if err != nil {
				t.Fatalf("FromRequest: %v", err)
			}
			if want := (Page{Size: tt.want}); page != want {
				t.Fatalf("page = %+v, want %+v", page, want)
			}
			if page.Limit() != tt.want+1 {
				t.Fatalf("Limit() = %d, want %d", page.Limit(), tt.want+1)
			}
		})
	}
}

func TestFromRequest_PageToken(t *testing.T) {
	tests := []struct {
		name    string
		token   interface{}
		want    int
		wantErr bool
	}{
		{"empty", "", 0, false},
		{"zero", "0", 0, false},
		{"offset", "200", 200, false},
		{"largest", "2147483647", math.MaxInt32, false},
		{"not a decimal", "x", 0, true},
		{"negative", "-1", 0, true},
		{"too large", "2147483648", 0, true},
		{"not a string", 200, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := FromRequest("op", map[string]interface{}{"page_size": 10, "page_token": tt.token})
			if tt.wantErr {
				if !errors.IsInvalidInput(err) {
					t.Fatalf("error = %v, want an invalid input error", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("FromRequest: %v", err)
			}
			if want := (Page{Size: 10, Offset: tt.want}); page != want {
				t.Fatalf("page = %+v, want %+v", page, want)
			}
		})
	}
}

func TestPageTrim(t *testing.T) {
	page := Page{Size: 2, Offset: 4}
	tests := []struct {
		name string
		rows []interface{}
		want map[string]interface{}
	}{
		{"fewer than a page", []interface{}{"a"}, map[string]interface{}{
			"users":      []interface{}{"a"},
			"timestamp":  "now",
			"pagination": map[string]interface{}{"page_size": float64(2), "has_more": false},
		}},
		{"exactly a page", []interface{}{"a", "b"}, map[string]interface{}{
			"users":      []interface{}{"a", "b"},
			"timestamp":  "now",
			"pagination": map[string]interface{}{"page_size": float64(2), "has_more": false},
		}},
		{"a page and the lookahead row", []interface{}{"a", "b", "c"}, map[string]interface{}{
			"users":     []interface{}{"a", "b"},
			"timestamp": "now",
			"pagination": map[string]interface{}{
				"page_size": float64(2), "has_more": true, "next_page_token": "6",
			},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply := func() map[string]interface{} {
				return map[string]interface{}{
					"users":       append([]interface{}{}, tt.rows...),
					"timestamp":   "now",
					"limit":       float64(3),
					"offset":      float64(4),
					"total_count": float64(len(tt.rows)),
				}
			}
			in := reply()
			if got := page.Trim(in, "users"); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Trim = %v, want %v", got, tt.want)
			}
			if !reflect.DeepEqual(in, reply()) {
				t.Fatalf("Trim changed its input to %v", in)
			}
		})
	}
}

func TestPageTrim_ReturnsOtherRepliesUnchanged(t *testing.T) {
	page := Page{Size: 2}
	for name, resp := range map[string]interface{}{
		"nil":         nil,
		"not a map":   []interface{}{"a", "b", "c"},
		"missing key": map[string]interface{}{"roles": []interface{}{"a", "b", "c"}, "limit": float64(3)},
		"not a list":  map[string]interface{}{"users": "a", "limit": float64(3)},
	} {
		t.Run(name, func(t *testing.T) {
			if got := page.Trim(resp, "users"); !reflect.DeepEqual(got, resp) {
				t.Fatalf("Trim = %v, want %v", got, resp)
			}
		})
	}
}
