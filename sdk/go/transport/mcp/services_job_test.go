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

package mcp_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

func sdkSignedJob(t *testing.T, rt *serviceplanetest.Runtime, tenant, name string) *servicesclient.SignedJob {
	t.Helper()
	sj := rt.SignJob(t, serviceplanetest.JobManifest(tenant, name))
	return &servicesclient.SignedJob{Payload: sj.Payload, KeyID: sj.KeyID, Signature: sj.Signature}
}

// jobServices serves the job verbs over a plane that runs jobs.
func jobServices(t *testing.T, rt *serviceplanetest.Runtime) service.ServicesService {
	t.Helper()
	plane := rt.JobPlane(t, placement.New(placementtest.New()), "node-a")
	return service.NewServicesService(func(context.Context) (*serviceplane.Plane, error) { return plane, nil })
}

// servicesTools is a services client's transport over the real tool registry:
// each call and its result cross as JSON.
type servicesTools struct {
	transport.Transport
	registry *mcpapi.ToolRegistry
}

func (s servicesTools) Request(ctx context.Context, svc, method string, req interface{}) (interface{}, error) {
	args, err := mcp.ServicesArguments(method, req)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	var sent map[string]interface{}
	if err := json.Unmarshal(raw, &sent); err != nil {
		return nil, err
	}
	result, err := s.registry.ExecuteTool(ctx, mcp.ToolName(svc, method), sent)
	if err != nil {
		return nil, err
	}
	if raw, err = json.Marshal(result); err != nil {
		return nil, err
	}
	var wire interface{}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, err
	}
	return mcp.ServicesResult(method, wire)
}

func TestServicesJob_TheFourVerbsOnTheRealTools(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	rt := serviceplanetest.NewRuntime(t)
	client := servicesclient.NewClient(servicesTools{registry: mcpapi.NewToolRegistry(&servicesQuicBaaS{
		MockQuicBaaS: testutil.NewMockQuicBaaS(), services: jobServices(t, rt),
	}, log)})
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	recs, err := client.ListJobs(ctx)
	if err != nil || recs == nil || len(recs) != 0 {
		t.Fatalf("list with no jobs = %v, %v", recs, err)
	}
	deployed, err := client.DeployJob(ctx, sdkSignedJob(t, rt, "acme", "report"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct{ Name string }
	if err := json.Unmarshal(deployed.Manifest, &m); err != nil || m.Name != "report" {
		t.Fatalf("manifest %s, %v", deployed.Manifest, err)
	}
	if deployed.Tenant != "acme" || deployed.Name != "report" || deployed.Generation == "" || deployed.SchedulerJob == 0 ||
		deployed.KeyID != serviceplanetest.KeyID || deployed.Grants["identity"] != "identity:acme/report" ||
		deployed.CreatedAt.IsZero() || deployed.UpdatedAt.IsZero() {
		t.Fatalf("deployed = %+v", deployed)
	}
	if got, err := client.GetJob(ctx, "report"); err != nil || !reflect.DeepEqual(got, deployed) {
		t.Fatalf("get = %+v, %v; want %+v", got, err, deployed)
	}
	if recs, err = client.ListJobs(ctx); err != nil || len(recs) != 1 || !reflect.DeepEqual(recs[0], deployed) {
		t.Fatalf("list = %+v, %v; want %+v", recs, err, deployed)
	}
	if _, err := client.DeployJob(ctx, sdkSignedJob(t, rt, "other", "audit")); err == nil {
		t.Fatal("deployed another tenant's job")
	}
	if err := client.UndeployJob(ctx, "report"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.GetJob(ctx, "report"); err == nil {
		t.Fatalf("get after undeploy = %v", err)
	}
	if err := client.UndeployJob(ctx, "report"); err == nil {
		t.Fatalf("undeploy twice = %v", err)
	}
}

func TestServicesJob_ArgumentAndResultErrors(t *testing.T) {
	for _, method := range []string{"DeployJob", "UndeployJob", "GetJob"} {
		if _, err := mcp.ServicesArguments(method, "wrong"); !sdkerrors.IsInvalidInput(err) {
			t.Fatalf("%s of a string = %v", method, err)
		}
	}
	if _, err := mcp.ServicesArguments("DeployJob", &servicesclient.DeployJobRequest{}); !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("deploy with no job = %v", err)
	}
	for _, method := range []string{"DeployJob", "GetJob", "ListJobs"} {
		if _, err := mcp.ServicesResult(method, "wrong"); sdkerrors.Code(err) != sdkerrors.CodeInternal {
			t.Fatalf("%s result of a string = %v", method, err)
		}
	}
}
