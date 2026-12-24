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

package iam

import (
	"context"
	"testing"
	"time"
)

const (
	appCreatedWire = "2026-01-02T03:04:05Z"
	appUpdatedWire = "2026-02-03T04:05:06Z"
	appOtherWire   = "2020-05-06T07:08:09Z"
)

// appTimestampCalls runs each AppClient method that returns applications and
// yields the one application of its reply.
var appTimestampCalls = map[string]func(AppClient) (*Application, error){
	"Register": func(c AppClient) (*Application, error) {
		return c.Register(context.Background(), "acme", &RegisterAppRequest{
			Name:       "svc",
			GrantTypes: []GrantType{GrantTypeClientCredentials},
		})
	},
	"Get": func(c AppClient) (*Application, error) {
		return c.Get(context.Background(), "acme", "app_1")
	},
	"Update": func(c AppClient) (*Application, error) {
		return c.Update(context.Background(), "acme", "app_1", &UpdateAppRequest{Name: "svc"})
	},
	"List": func(c AppClient) (*Application, error) {
		resp, err := c.List(context.Background(), "acme")
		if err != nil || len(resp.Applications) != 1 {
			return nil, err
		}
		return &resp.Applications[0], nil
	},
}

// checkAppTimestamps calls method against a transport that replies with fields
// and checks the times of the application read from it.
func checkAppTimestamps(t *testing.T, method string, fields map[string]interface{}) {
	t.Helper()
	fields["client_id"] = "app_1"
	var reply interface{} = fields
	if method == "List" {
		reply = map[string]interface{}{"applications": []interface{}{fields}}
	}
	mt := &mockTransport{
		requestFunc: func(context.Context, string, string, interface{}) (interface{}, error) {
			return reply, nil
		},
	}

	app, err := appTimestampCalls[method](NewAppClient(mt))
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	if app == nil {
		t.Fatalf("%s: reply carries no application", method)
	}
	if got := app.CreatedAt.Format(time.RFC3339); got != appCreatedWire {
		t.Errorf("CreatedAt = %s, want %s", got, appCreatedWire)
	}
	if got := app.UpdatedAt.Format(time.RFC3339); got != appUpdatedWire {
		t.Errorf("UpdatedAt = %s, want %s", got, appUpdatedWire)
	}
}

// TestAppClient_ReadsCreatedAndUpdated covers the REST reply, which names the
// times created and updated.
func TestAppClient_ReadsCreatedAndUpdated(t *testing.T) {
	for method := range appTimestampCalls {
		t.Run(method, func(t *testing.T) {
			checkAppTimestamps(t, method, map[string]interface{}{
				"created": appCreatedWire,
				"updated": appUpdatedWire,
			})
		})
	}
}

// TestAppClient_KeepsCreatedAtAndUpdatedAt verifies a present created_at or
// updated_at key is never overwritten.
func TestAppClient_KeepsCreatedAtAndUpdatedAt(t *testing.T) {
	for method := range appTimestampCalls {
		t.Run(method, func(t *testing.T) {
			checkAppTimestamps(t, method, map[string]interface{}{
				"created_at": appCreatedWire,
				"updated_at": appUpdatedWire,
				"created":    appOtherWire,
				"updated":    appOtherWire,
			})
		})
	}
}
