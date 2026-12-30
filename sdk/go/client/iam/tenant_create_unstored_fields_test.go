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
	"context"
	"errors"
	"reflect"
	"testing"
)

// TestTenantClient_CreateRefusesUnstoredFields proves a create that sets
// Description or Metadata is refused whole before dispatch, naming the fields
// in a fixed order, so nothing is reported stored that is not (#3524).
func TestTenantClient_CreateRefusesUnstoredFields(t *testing.T) {
	cases := []struct {
		name   string
		req    *CreateTenantRequest
		fields []string
	}{
		{"description", &CreateTenantRequest{Name: "acme", Description: "d"}, []string{"description"}},
		{"metadata", &CreateTenantRequest{Name: "acme", Metadata: map[string]string{"k": "v"}}, []string{"metadata"}},
		{"both", &CreateTenantRequest{
			Name:        "acme",
			Metadata:    map[string]string{"k": "v"},
			Description: "d",
		}, []string{"description", "metadata"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			mt := &mockTransport{
				requestFunc: func(context.Context, string, string, interface{}) (interface{}, error) {
					calls++
					return &Tenant{}, nil
				},
			}

			_, err := NewTenantClient(mt).Create(context.Background(), tc.req)

			if !errors.Is(err, ErrTenantFieldNotStored) {
				t.Fatalf("err = %v, want ErrTenantFieldNotStored", err)
			}
			var refused *TenantFieldNotStoredError
			if !errors.As(err, &refused) || !reflect.DeepEqual(refused.Fields, tc.fields) {
				t.Fatalf("err = %v, want TenantFieldNotStoredError%v", err, tc.fields)
			}
			if calls != 0 {
				t.Fatalf("transport called %d time(s), want none", calls)
			}
		})
	}
}

// TestTenantClient_CreateEmptyMetadataStillDispatches proves an empty Metadata
// map is absent, so the create is not refused.
func TestTenantClient_CreateEmptyMetadataStillDispatches(t *testing.T) {
	calls := 0
	mt := &mockTransport{
		requestFunc: func(context.Context, string, string, interface{}) (interface{}, error) {
			calls++
			return &Tenant{ID: "acme", Name: "acme"}, nil
		},
	}

	_, err := NewTenantClient(mt).Create(context.Background(), &CreateTenantRequest{
		Name:     "acme",
		Metadata: map[string]string{},
	})

	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if calls != 1 {
		t.Fatalf("transport called %d time(s), want 1", calls)
	}
}
