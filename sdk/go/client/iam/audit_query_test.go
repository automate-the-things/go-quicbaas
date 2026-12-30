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

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A caller can hand a transport its own map, so NewAuditQuery reads names and
// numbers, and skips what is not set.
func TestNewAuditQueryReadsFilters(t *testing.T) {
	start := time.Date(2026, 3, 4, 5, 6, 7, 89, time.FixedZone("", 2*3600))
	startUTC := start.UTC()
	for name, tc := range map[string]struct {
		filter map[string]interface{}
		want   AuditQuery
	}{
		"no filter":        {nil, AuditQuery{}},
		"unset values":     {map[string]interface{}{"username": "", "actions": []string{}, "order_desc": false, "severity": nil, "start_time": time.Time{}}, AuditQuery{}},
		"details":          {map[string]interface{}{"include_details": true}, AuditQuery{}},
		"numbers":          {map[string]interface{}{"event_type": 0, "outcome": AuditOutcomeDenied, "limit": 10, "offset": 20}, AuditQuery{EventTypes: []string{"authentication"}, Outcomes: []string{"denied"}, Limit: 10, Offset: 20}},
		"names":            {map[string]interface{}{"event_types": []string{"mfa", "gdpr", "mfa"}, "categories": []string{"iam", "kms"}, "outcomes": []string{"success"}}, AuditQuery{EventTypes: []string{"mfa", "gdpr"}, Categories: []string{"iam", "kms"}, Outcomes: []string{"success"}}},
		"time":             {map[string]interface{}{"start_time": start}, AuditQuery{StartTime: &startUTC}},
		"event type name":  {map[string]interface{}{"action": "system"}, AuditQuery{EventTypes: []string{"system"}}},
		"type over action": {map[string]interface{}{"action": "system", "event_type": "mfa"}, AuditQuery{EventTypes: []string{"mfa"}}},
		"other action":     {map[string]interface{}{"action": "role.assign"}, AuditQuery{Action: "role.assign"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := NewAuditQuery("test", tc.filter)
			require.NoError(t, err)
			tc.want.transport = "test"
			require.Equal(t, &tc.want, got)
		})
	}
}

func TestNewAuditQueryRefusesUnknownFilters(t *testing.T) {
	for _, field := range []string{"username", "email", "resource_type", "correlation_id", "no_such_filter"} {
		t.Run(field, func(t *testing.T) {
			_, err := NewAuditQuery("test", map[string]interface{}{field: "x"})
			var refused *AuditFilterUnsupportedError
			require.ErrorAs(t, err, &refused)
			require.Equal(t, AuditFilterUnsupportedError{Field: field, Transport: "test"}, *refused)
			require.ErrorContains(t, err, field)
		})
	}
}

func TestNewAuditQueryRefusesInvalidValues(t *testing.T) {
	for name, tc := range map[string]struct {
		field string
		value interface{}
	}{
		"tenant number":        {"tenant_id", 7},
		"unknown event type":   {"event_type", 99},
		"empty name in a list": {"event_types", []string{"mfa", ""}},
		"category number":      {"category", 1},
		"unknown outcome":      {"outcome", -1},
		"time text":            {"start_time", "yesterday"},
		"time number":          {"end_time", 12},
		"negative offset":      {"offset", -1},
		"fraction":             {"limit", 1.5},
		"over 32 bits":         {"limit", int64(1) << 32},
		"limit text":           {"limit", "10"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewAuditQuery("test", map[string]interface{}{tc.field: tc.value})
			require.ErrorContains(t, err, "invalid value for filter "+tc.field)
		})
	}

	_, err := NewAuditQuery("test", map[string]interface{}{"tenant_id": func() {}})
	require.Error(t, err)
}
