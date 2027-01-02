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

package auditcategory

import "testing"

func TestForEventType(t *testing.T) {
	for eventType, want := range map[string]string{
		"authentication":    "authentication",
		"mfa":               "authentication",
		"session":           "authentication",
		"authorization":     "authorization",
		"policy_change":     "authorization",
		"user_management":   "administration",
		"role_management":   "administration",
		"tenant":            "administration",
		"application":       "administration",
		"key_use":           "security",
		"policy_management": "security",
		"data_access":       "security",
		"configuration":     "security",
		"system":            "security",
		"gdpr":              "security",
		"admin":             "security",
		"unknown":           "security",
		"":                  "security",
	} {
		if got := ForEventType(eventType); got != want {
			t.Errorf("ForEventType(%q) = %q, want %q", eventType, got, want)
		}
	}
}
