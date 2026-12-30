//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestServicesTools_RedeployAndUndeployRefusals: a redeploy without a
// release, with a release that cannot be encoded or is not a signed release,
// or of a service the tenant does not hold is refused; an undeploy without a
// name or of an unknown service is refused.
func TestServicesTools_RedeployAndUndeployRefusals(t *testing.T) {
	reg, rt := servicesToolRegistry(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")
	_, err := reg.executeServicesTool(acme, "quicbaas_services_deploy", manifestArg(t, rt.Sign(t, "acme", "web")))
	require.NoError(t, err)

	cases := []struct {
		name string
		ctx  context.Context
		tool string
		args map[string]interface{}
		code qberrors.ErrorCode
	}{
		{"redeploy without a release", acme, "quicbaas_services_redeploy", map[string]interface{}{}, qberrors.ErrInvalidInput},
		{"redeploy with a nil release", acme, "quicbaas_services_redeploy", map[string]interface{}{"release": nil}, qberrors.ErrInvalidInput},
		{"redeploy with an unencodable release", acme, "quicbaas_services_redeploy", map[string]interface{}{"release": make(chan int)}, qberrors.ErrInvalidInput},
		{"redeploy with a release that is not an object", acme, "quicbaas_services_redeploy", map[string]interface{}{"release": "not an object"}, qberrors.ErrInvalidInput},
		{"undeploy without a name", acme, "quicbaas_services_undeploy", map[string]interface{}{}, qberrors.ErrInvalidInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := reg.executeServicesTool(tc.ctx, tc.tool, tc.args)
			assert.Equal(t, tc.code, qbCode(t, err))
		})
	}

	other := tenantctx.WithTenant(context.Background(), "other")
	_, err = reg.executeServicesTool(other, "quicbaas_services_redeploy", releaseArg(t, rt.SignRelease(t, "other", "web")))
	assert.Error(t, err, "redeploy of a service the tenant does not hold")
	_, err = reg.executeServicesTool(acme, "quicbaas_services_undeploy", map[string]interface{}{"name": "missing"})
	assert.Error(t, err, "undeploy of an unknown service")
}
