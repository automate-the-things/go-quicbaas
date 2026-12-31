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
	"context"
	"encoding/json"
	"net"
	"reflect"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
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

// servicesConn is a services client's transport over one connection.
type servicesConn struct {
	transport.Transport
	conn *grpc.ClientConn
}

func (c servicesConn) Request(ctx context.Context, _, method string, req interface{}) (interface{}, error) {
	return handleServicesRequest(ctx, c.conn, method, req)
}

func TestServicesJob_TheFourVerbsOnTheRealServer(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	lis := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		return h(tenantctx.WithTenant(ctx, "acme"), req)
	}))
	pb.RegisterServicesServiceServer(server, grpcapi.NewServicesServer(jobServices(t, rt)))
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := servicesclient.NewClient(servicesConn{conn: conn})
	ctx := context.Background()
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
	for _, method := range []string{"DeployJob", "UndeployJob", "GetJob"} {
		if _, err := handleServicesRequest(ctx, conn, method, "wrong"); !sdkerrors.IsInvalidInput(err) {
			t.Fatalf("%s of a string = %v", method, err)
		}
	}
	if _, err := handleServicesRequest(ctx, conn, "DeployJob", &servicesclient.DeployJobRequest{}); !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("deploy with no job = %v", err)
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
