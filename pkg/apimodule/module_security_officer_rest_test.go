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

package apimodule

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// cacheClearPattern is the REST flush of the response cache every tenant
// shares.
const cacheClearPattern = "/api/v1/cache/clear"

// The flush route the module registers on the host's HTTP registrar reaches
// the backend for the Security Officer alone: the seeded Owner, whom the
// host's RBAC decision admits, is answered 403 by the registered handler.
func TestStandaloneModule_RegisteredRESTFlushNeedsTheSecurityOfficer(t *testing.T) {
	store := newSeededRoleStore(t)
	svc := testutil.NewMockQuicBaaS()
	svc.On("ClearCache", mock.Anything, mock.Anything).Return(&service.ClearCacheResponse{}, nil)
	restSrv, err := restapi.NewServer(svc, restapi.DefaultConfig(), newTestLogger(t))
	require.NoError(t, err)
	m, err := NewModule(func() service.QuicBaaS { return nil }, newTestLogger(t),
		WithRESTServer(func() *restapi.Server { return restSrv }),
		WithSecurityOfficerRoles(func() qrdbsdk.RoleNameResolver { return store }))
	require.NoError(t, err)

	registrar, recs := newCaptureRegistrar()
	m.RegisterHTTP(registrar)
	var route *captured
	for i := range *recs {
		if rec := &(*recs)[i]; rec.method == http.MethodPost && rec.pattern == cacheClearPattern {
			route = rec
		}
	}
	require.NotNil(t, route, "the module does not register %s", cacheClearPattern)
	require.Equal(t, quicbaaspermission.SharedStateManage, route.perm)

	flush := func(ctx context.Context) int {
		rec := httptest.NewRecorder()
		route.handler(rec, httptest.NewRequest(http.MethodPost, cacheClearPattern, nil).WithContext(ctx))
		return rec.Code
	}
	assert.Equal(t, http.StatusForbidden, flush(store.caller(t, qrdbsdk.RoleNameOwner)))
	svc.AssertNotCalled(t, "ClearCache", mock.Anything, mock.Anything)

	code := flush(store.caller(t, qrdbsdk.RoleNameSO))
	assert.NotEqual(t, http.StatusForbidden, code)
	assert.NotEqual(t, http.StatusServiceUnavailable, code)
	svc.AssertNumberOfCalls(t, "ClearCache", 1)
}
