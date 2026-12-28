//go:build rest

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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

func postTenant(handler *IAMHandler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.CreateTenant(w, req)
	return w
}

// TestCreateTenant_RefusesUnstoredFieldsWithTypedError proves a create that
// sets description, metadata or status answers 400 with the coded
// ErrTenantFieldNotStored refusal naming the field, as a tenant update does,
// and stores no tenant (#3524).
func TestCreateTenant_RefusesUnstoredFieldsWithTypedError(t *testing.T) {
	cases := map[string]string{
		"description": `{"id":"globex","name":"Globex","description":"d"}`,
		"metadata":    `{"id":"globex","name":"Globex","metadata":{"k":"v"}}`,
		"status":      `{"id":"globex","name":"Globex","status":"suspended"}`,
	}
	for field, body := range cases {
		t.Run(field, func(t *testing.T) {
			handler, tenants := newRealTenantManagerHandler(t)

			w := postTenant(handler, body)

			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var resp ErrorResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, iam.ErrTenantFieldNotStored.Code.String(), resp.Code)
			refusal := &iam.TenantFieldNotStoredError{Fields: []string{field}}
			assert.Contains(t, resp.Error, refusal.Error())
			_, err := tenants.GetTenant(context.Background(), "globex")
			assert.True(t, iam.IsTenantNotFound(err), "err = %v", err)
		})
	}
}

// TestCreateTenant_EmptyMetadataAndNullStatusAreNotRefused proves only a set
// field is refused: an empty metadata object and a null status are absent.
func TestCreateTenant_EmptyMetadataAndNullStatusAreNotRefused(t *testing.T) {
	handler, tenants := newRealTenantManagerHandler(t)

	w := postTenant(handler, `{"id":"globex","name":"Globex","description":"","metadata":{},"status":null}`)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	stored, err := tenants.GetTenant(context.Background(), "globex")
	require.NoError(t, err)
	assert.Equal(t, "Globex", stored.Name)
}
