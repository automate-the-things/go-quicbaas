//go:build mcp

// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

const (
	deployJobTool   = "quicbaas_services_deploy_job"
	undeployJobTool = "quicbaas_services_undeploy_job"
	getJobTool      = "quicbaas_services_get_job"
	listJobsTool    = "quicbaas_services_list_jobs"
)

// jobToolRegistry serves the tools over a plane that runs jobs.
func jobToolRegistry(t *testing.T) (*ToolRegistry, *serviceplanetest.Runtime) {
	t.Helper()
	rt := serviceplanetest.NewRuntime(t)
	plane := rt.JobPlane(t, placement.New(placementtest.New()), "node-a")
	svc := service.NewServicesService(func(context.Context) (*serviceplane.Plane, error) { return plane, nil })
	return &ToolRegistry{service: &mockService{servicesSvc: svc}, logger: newTestLogger(t)}, rt
}

// jobArg is a signed job as an MCP client sends it: decoded JSON.
func jobArg(t *testing.T, sj *serviceplane.SignedJob) map[string]interface{} {
	t.Helper()
	raw, err := json.Marshal(sj)
	require.NoError(t, err)
	var m map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &m))
	return map[string]interface{}{"job": m}
}

func signedJobArg(t *testing.T, rt *serviceplanetest.Runtime, tenantID, name string) map[string]interface{} {
	t.Helper()
	return jobArg(t, rt.SignJob(t, serviceplanetest.JobManifest(tenantID, name)))
}

func TestServicesJob_TheFourTools(t *testing.T) {
	reg, rt := jobToolRegistry(t)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	other := tenantctx.WithTenant(context.Background(), "other")
	name := map[string]interface{}{"name": "report"}

	out, err := reg.ExecuteTool(ctx, listJobsTool, nil)
	require.NoError(t, err)
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(raw))

	out, err = reg.ExecuteTool(ctx, deployJobTool, signedJobArg(t, rt, "acme", "report"))
	require.NoError(t, err)
	rec := out.(*service.JobRecord)
	assert.Equal(t, "report", rec.Name)
	assert.Equal(t, "identity:acme/report", rec.Grants["identity"])
	assert.Equal(t, "report", rec.Manifest.Name)

	out, err = reg.ExecuteTool(ctx, getJobTool, name)
	require.NoError(t, err)
	assert.Equal(t, rec.Generation, out.(*service.JobRecord).Generation)
	out, err = reg.ExecuteTool(ctx, listJobsTool, nil)
	require.NoError(t, err)
	assert.Len(t, out.([]*service.JobRecord), 1)

	// Another tenant neither sees the job nor removes it.
	_, err = reg.ExecuteTool(other, getJobTool, name)
	assert.Equal(t, qberrors.ErrNotFound, qbCode(t, err))
	_, err = reg.ExecuteTool(other, undeployJobTool, name)
	assert.Equal(t, qberrors.ErrNotFound, qbCode(t, err))
	out, err = reg.ExecuteTool(other, listJobsTool, nil)
	require.NoError(t, err)
	assert.Empty(t, out)

	out, err = reg.ExecuteTool(ctx, undeployJobTool, name)
	require.NoError(t, err)
	assert.Equal(t, map[string]interface{}{"name": "report", "undeployed": true}, out)
	_, err = reg.ExecuteTool(ctx, getJobTool, name)
	assert.Equal(t, qberrors.ErrNotFound, qbCode(t, err))
}

func TestServicesJob_ToolRefusals(t *testing.T) {
	reg, rt := jobToolRegistry(t)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	for _, c := range []struct {
		tool string
		args map[string]interface{}
	}{
		{deployJobTool, map[string]interface{}{}},
		{deployJobTool, map[string]interface{}{"job": "not an object"}},
		{getJobTool, map[string]interface{}{}},
		{undeployJobTool, map[string]interface{}{}},
	} {
		_, err := reg.ExecuteTool(ctx, c.tool, c.args)
		assert.Equal(t, qberrors.ErrInvalidInput, qbCode(t, err), c.tool)
	}

	_, err := reg.ExecuteTool(ctx, deployJobTool, signedJobArg(t, rt, "other", "report"))
	assert.Equal(t, qberrors.ErrForbidden, qbCode(t, err))
	tampered := rt.SignJob(t, serviceplanetest.JobManifest("acme", "report"))
	tampered.Signature[0] ^= 0xff
	_, err = reg.ExecuteTool(ctx, deployJobTool, jobArg(t, tampered))
	assert.Equal(t, qberrors.ErrForbidden, qbCode(t, err))
	_, err = reg.ExecuteTool(ctx, deployJobTool, signedJobArg(t, rt, "acme", "report"))
	require.NoError(t, err)
	_, err = reg.ExecuteTool(ctx, deployJobTool, signedJobArg(t, rt, "acme", "report"))
	assert.Equal(t, qberrors.ErrAlreadyExists, qbCode(t, err))

	noPlacer := &ToolRegistry{service: &mockService{servicesSvc: service.NewServicesService(rt.Resolver(t))}, logger: newTestLogger(t)}
	_, err = noPlacer.ExecuteTool(ctx, deployJobTool, signedJobArg(t, rt, "acme", "report"))
	assert.Equal(t, qberrors.ErrPreconditionFailed, qbCode(t, err))
	unconfigured := &ToolRegistry{service: &mockService{}, logger: newTestLogger(t)}
	for _, tool := range []string{deployJobTool, undeployJobTool, getJobTool, listJobsTool} {
		_, err = unconfigured.ExecuteTool(ctx, tool, map[string]interface{}{"name": "report"})
		assert.Error(t, err, tool)
	}
}

// The SDK's MCP transport derives each tool's name from the service and the
// method, so the names registered here are the ones it calls.
func TestServicesJob_ToolNamesAreTheSDKs(t *testing.T) {
	for method, tool := range map[string]string{
		"DeployJob": deployJobTool, "UndeployJob": undeployJobTool, "GetJob": getJobTool, "ListJobs": listJobsTool,
	} {
		assert.Equal(t, mcptransport.ToolName("quicbaas.Services", method), tool)
		assert.True(t, isServicesTool(tool), tool)
	}
}

// Each caller holds one permission, and go-qrdb's RBAC authorizer decides the
// permission the tool is declared with, as the unified server's tool registry
// does before the tool runs.
func TestServicesJob_Permissions(t *testing.T) {
	quicbaaspermission.Register()
	reg, rt := jobToolRegistry(t)
	name := map[string]interface{}{"name": "report"}

	call := func(granted permission.Permission, tool string, args map[string]interface{}) bool {
		t.Helper()
		resource, action, ok := getToolQRDBPermission(tool)
		require.True(t, ok, "%s has no permission", tool)
		identity := &qrdbauth.Identity{Subject: "caller", TenantID: "acme", Roles: []string{"operator"}}
		ctx := tenant.WithTenantID(context.Background(), "acme")
		if err := rbac.New(&secretsVaultRoleServicer{granted: granted}).Authorize(ctx, identity, resource, action); err != nil {
			return false
		}
		_, err := reg.ExecuteTool(ctx, tool, args)
		require.NoError(t, err, tool)
		return true
	}
	const read, control, deploy = quicbaaspermission.ServiceRegistryRead, quicbaaspermission.ServicesControl, quicbaaspermission.ServicesDeploy

	assert.False(t, call(read, deployJobTool, signedJobArg(t, rt, "acme", "report")))
	assert.False(t, call(control, deployJobTool, signedJobArg(t, rt, "acme", "report")))
	require.True(t, call(deploy, deployJobTool, signedJobArg(t, rt, "acme", "report")))
	for _, tool := range []string{getJobTool, listJobsTool} {
		assert.False(t, call(read, tool, name), tool)
		assert.False(t, call(deploy, tool, name), tool)
		assert.True(t, call(control, tool, name), tool)
	}
	assert.False(t, call(control, undeployJobTool, name))
	assert.True(t, call(deploy, undeployJobTool, name))
}
