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

package embedded

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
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

func TestServicesJob_TheFourVerbsOnThePlane(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	tr, err := New(&servicesMock{mockQuicBaaS: &mockQuicBaaS{}, services: jobServices(t, rt)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	client := servicesclient.NewClient(tr)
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
	// In process, the deploy's times still carry the monotonic clock and the
	// local zone.
	deployed.CreatedAt, deployed.UpdatedAt = deployed.CreatedAt.UTC().Round(0), deployed.UpdatedAt.UTC().Round(0)
	if got, err := client.GetJob(ctx, "report"); err != nil || !reflect.DeepEqual(got, deployed) {
		t.Fatalf("get = %+v, %v; want %+v", got, err, deployed)
	}
	if recs, err = client.ListJobs(ctx); err != nil || len(recs) != 1 || !reflect.DeepEqual(recs[0], deployed) {
		t.Fatalf("list = %+v, %v; want %+v", recs, err, deployed)
	}
	// Another tenant neither sees the job nor removes it.
	other := tenantctx.WithTenant(context.Background(), "other")
	if _, err := client.GetJob(other, "report"); !sdkerrors.IsNotFound(err) {
		t.Fatalf("another tenant's get = %v", err)
	}
	if err := client.UndeployJob(other, "report"); !sdkerrors.IsNotFound(err) {
		t.Fatalf("another tenant's undeploy = %v", err)
	}
	if recs, err := client.ListJobs(other); err != nil || len(recs) != 0 {
		t.Fatalf("another tenant's list = %+v, %v", recs, err)
	}
	if _, err := client.DeployJob(other, sdkSignedJob(t, rt, "acme", "audit")); err == nil {
		t.Fatal("deployed another tenant's job")
	}
	if err := client.UndeployJob(ctx, "report"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.GetJob(ctx, "report"); !sdkerrors.IsNotFound(err) {
		t.Fatalf("get after undeploy = %v", err)
	}
	if err := client.UndeployJob(ctx, "report"); !sdkerrors.IsNotFound(err) {
		t.Fatalf("undeploy twice = %v", err)
	}
}

func TestServicesJob_RefusesWrongTypesAndNoService(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	served := &servicesMock{mockQuicBaaS: &mockQuicBaaS{}, services: jobServices(t, serviceplanetest.NewRuntime(t))}
	none := &servicesMock{mockQuicBaaS: &mockQuicBaaS{}}
	for name, h := range map[string]handlerFunc{
		"DeployJob": handleServicesDeployJob, "UndeployJob": handleServicesUndeployJob, "GetJob": handleServicesGetJob,
	} {
		if _, err := h(ctx, served, "wrong"); err == nil {
			t.Fatalf("%s took a string", name)
		}
		if _, err := h(ctx, none, &servicesclient.NameRequest{Name: "report"}); err == nil {
			t.Fatalf("%s ran with no service plane", name)
		}
	}
	if _, err := handleServicesDeployJob(ctx, served, &servicesclient.DeployJobRequest{}); err == nil {
		t.Fatal("deployed a request with no job")
	}
	if _, err := handleServicesListJobs(ctx, none, nil); err == nil {
		t.Fatal("ListJobs ran with no service plane")
	}
}
