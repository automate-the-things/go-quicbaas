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

package rest

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// TestIAMHandlerRequestDeletionGracePeriodDays pins the grace period the
// REST transport sends for a scheduled deletion: whole days rounded up so
// the window never ends early, nothing for a time not in the future (the
// server applies its default), and an explicit count left as given.
func TestIAMHandlerRequestDeletionGracePeriodDays(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deletion map[string]interface{}
		want     float64
		sent     bool
	}{
		{"scheduled seven days ahead", map[string]interface{}{
			"scheduled_for": time.Now().Add(7 * 24 * time.Hour).Format(time.RFC3339Nano),
		}, 7, true},
		{"scheduled half a day ahead", map[string]interface{}{
			"scheduled_for": time.Now().Add(12 * time.Hour).Format(time.RFC3339Nano),
		}, 1, true},
		{"scheduled in the past", map[string]interface{}{
			"scheduled_for": time.Now().Add(-time.Hour).Format(time.RFC3339Nano),
		}, 0, false},
		{"explicit count is kept", map[string]interface{}{
			"grace_period_days": 14,
			"scheduled_for":     time.Now().Add(7 * 24 * time.Hour).Format(time.RFC3339Nano),
		}, 14, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := newIAMRecorder(t)
			tr := newTestTransport(t, rec.server)
			_, err := tr.Request(context.Background(), iamGDPRServicePrefix, "RequestDeletion", map[string]interface{}{
				"tenant_id": "t1", "user_id": "u1", "deletion": tc.deletion,
			})
			if err != nil {
				t.Fatalf("RequestDeletion() = %v, want nil", err)
			}
			var body map[string]interface{}
			if err := json.Unmarshal(rec.gotBody, &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			got, sent := body["grace_period_days"]
			if sent != tc.sent {
				t.Fatalf("grace_period_days sent = %v, want %v (body %s)", sent, tc.sent, rec.gotBody)
			}
			if sent && got != tc.want {
				t.Fatalf("grace_period_days = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestIAMHandlerRequestDeletionRetainCategories pins that the typed SDK's
// retain_categories reaches the server as the preserve_categories it reads,
// and that an explicit preserve_categories wins.
func TestIAMHandlerRequestDeletionRetainCategories(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deletion map[string]interface{}
		want     []interface{}
	}{
		{"retain list renamed", map[string]interface{}{
			"retain_categories": []interface{}{"consents"},
		}, []interface{}{"consents"}},
		{"explicit preserve list wins", map[string]interface{}{
			"preserve_categories": []interface{}{"sessions"},
			"retain_categories":   []interface{}{"consents"},
		}, []interface{}{"sessions"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := newIAMRecorder(t)
			tr := newTestTransport(t, rec.server)
			_, err := tr.Request(context.Background(), iamGDPRServicePrefix, "RequestDeletion", map[string]interface{}{
				"tenant_id": "t1", "user_id": "u1", "deletion": tc.deletion,
			})
			if err != nil {
				t.Fatalf("RequestDeletion() = %v, want nil", err)
			}
			var body map[string]interface{}
			if err := json.Unmarshal(rec.gotBody, &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if _, ok := body["retain_categories"]; ok {
				t.Fatalf("retain_categories sent (body %s)", rec.gotBody)
			}
			got, ok := body["preserve_categories"].([]interface{})
			if !ok || len(got) != len(tc.want) || got[0] != tc.want[0] {
				t.Fatalf("preserve_categories = %v, want %v", body["preserve_categories"], tc.want)
			}
		})
	}
}
