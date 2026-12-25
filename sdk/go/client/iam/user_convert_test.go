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

package iam

import "testing"

// TestConvertToUser_RefusesReplyWithoutID covers a reply that is no user: it is
// refused instead of read as an empty user.
func TestConvertToUser_RefusesReplyWithoutID(t *testing.T) {
	refused := map[string]map[string]interface{}{
		"user list": {
			"users":  []interface{}{map[string]interface{}{"id": "7", "email": "a@example.com"}},
			"limit":  float64(100),
			"offset": float64(0),
		},
		"empty map":        {},
		"empty id":         {"id": "", "email": "a@example.com"},
		"number id":        {"id": float64(7), "email": "a@example.com"},
		"nested, no id":    {"user": map[string]interface{}{"email": "a@example.com"}},
		"nested, outer id": {"id": "7", "user": map[string]interface{}{"email": "a@example.com"}},
	}
	for name, resp := range refused {
		t.Run(name, func(t *testing.T) {
			if user, ok := convertToUser(resp); ok || user != nil {
				t.Fatalf("convertToUser = %+v, %v, want nil, false", user, ok)
			}
		})
	}

	accepted := map[string]map[string]interface{}{
		"flat":   {"id": "7", "email": "a@example.com"},
		"nested": {"user": map[string]interface{}{"id": "7", "email": "a@example.com"}},
	}
	for name, resp := range accepted {
		t.Run(name, func(t *testing.T) {
			user, ok := convertToUser(resp)
			if !ok || user == nil {
				t.Fatalf("convertToUser = %+v, %v, want the user", user, ok)
			}
			if user.ID != "7" || user.Email != "a@example.com" {
				t.Errorf("user = %+v, want id 7 and a@example.com", user)
			}
		})
	}
}
