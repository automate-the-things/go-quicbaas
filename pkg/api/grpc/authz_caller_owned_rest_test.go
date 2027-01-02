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

package grpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
)

// TestCallerOwnedMethods_RESTRoutesNeedOnlyASession keeps gRPC and REST in
// step: every caller-owned method has a REST route, and that route asks for a
// session and names no permission.
func TestCallerOwnedMethods_RESTRoutesNeedOnlyASession(t *testing.T) {
	routes := map[string]string{
		"/quicbaas.iam.v1.SessionService/ListSessions":        "GET /api/v1/iam/sessions",
		"/quicbaas.iam.v1.SessionService/GetSession":          "GET /api/v1/iam/sessions/{id}",
		"/quicbaas.iam.v1.SessionService/RevokeSession":       "DELETE /api/v1/iam/sessions/{id}",
		"/quicbaas.iam.v1.SessionService/RevokeAllSessions":   "DELETE /api/v1/iam/sessions",
		"/quicbaas.iam.v1.SessionService/RevokeOtherSessions": "POST /api/v1/iam/sessions/revoke-others",
		"/quicbaas.v1.QuicBaaS/Logout":                        "POST /api/v1/iam/logout",
	}
	specs := map[string]restapi.RouteSpec{}
	for _, spec := range restapi.Routes() {
		specs[spec.Method+" "+spec.Pattern] = spec
	}
	require.Len(t, routes, len(callerOwnedMethods), "every caller-owned method has its REST route here")
	for method, route := range routes {
		assert.True(t, callerOwnedMethods[method], "%s must be caller-owned", method)
		spec, ok := specs[route]
		require.True(t, ok, "%s: no REST route %s", method, route)
		assert.Equal(t, restapi.RouteAuthSession, spec.Auth, "%s: %s must need only a session", method, route)
		assert.Empty(t, spec.Resource+spec.Action, "%s: %s must name no permission", method, route)
	}
}
