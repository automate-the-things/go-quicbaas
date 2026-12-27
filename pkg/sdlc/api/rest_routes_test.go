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

package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	quicbaaserrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// TestRESTHandlers_ServeEveryFactoryRoute: the module serves exactly the
// factory's routes of the core route table, so none answers 503 for want of a
// handler and none is served without a permission.
func TestRESTHandlers_ServeEveryFactoryRoute(t *testing.T) {
	var table, served []restapi.ModuleRoute
	for _, spec := range restapi.Routes() {
		factory := strings.HasPrefix(spec.Pattern, "/api/v1/sdlc/") || strings.HasPrefix(spec.Pattern, "/api/v1/orchestrator/attention")
		if !factory || strings.HasPrefix(spec.Pattern, sdlc.WebhookPathPrefix) {
			continue
		}
		assert.NotEmpty(t, spec.Resource, "%s %s has no permission", spec.Method, spec.Pattern)
		table = append(table, restapi.ModuleRoute{Method: spec.Method, Pattern: spec.Pattern})
	}
	for route, handler := range NewRESTHandlers(nilSDLCProvider{}).Routes() {
		assert.NotNil(t, handler, "%s %s", route.Method, route.Pattern)
		served = append(served, route)
	}
	require.NotEmpty(t, table)
	assert.ElementsMatch(t, table, served)
}

// TestRESTHandlers_WithoutAProviderAnswer503: a handler set built with no
// provider refuses instead of failing.
func TestRESTHandlers_WithoutAProviderAnswer503(t *testing.T) {
	rec := sdlcCall(t, NewRESTHandlers(nil), "tenant-a", http.MethodGet, "/api/v1/sdlc/forges", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}

// TestRespondSDLCError_ReferenceErrors: a save refused over a reference field
// names the field, as every other responder does.
func TestRespondSDLCError_ReferenceErrors(t *testing.T) {
	const field, kind, ref = "forge.token_secret_ref", quicbaaserrors.ReferenceKindSecret, "tok"
	for name, tc := range map[string]struct {
		err     error
		status  int
		code    string
		message string
	}{
		"not found": {&quicbaaserrors.ReferenceNotFoundError{Field: field, Kind: kind, Ref: ref},
			http.StatusBadRequest, "reference_not_found", `forge.token_secret_ref: secret "tok" does not exist`},
		"unavailable": {&quicbaaserrors.ReferenceUnavailableError{Field: field, Kind: kind, Ref: ref, Err: errors.New("barrier sealed")},
			http.StatusServiceUnavailable, "reference_unavailable", `forge.token_secret_ref: secret "tok" cannot be verified`},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			respondSDLCError(rec, httptest.NewRequest(http.MethodPut, "/", nil), tc.err)
			assert.Equal(t, tc.status, rec.Code)
			var body restapi.ErrorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, tc.code, body.Code)
			assert.Equal(t, tc.message, body.Error)
		})
	}
}
