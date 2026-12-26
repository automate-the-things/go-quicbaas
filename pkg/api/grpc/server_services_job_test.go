// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package grpc

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// jobServicesOf serves the verbs over a plane of rt that runs jobs.
func jobServicesOf(t *testing.T, rt *serviceplanetest.Runtime) service.ServicesService {
	t.Helper()
	plane := rt.JobPlane(t, placement.New(placementtest.New()), "node-a")
	return service.NewServicesService(func(context.Context) (*serviceplane.Plane, error) { return plane, nil })
}

func jobProto(t *testing.T, rt *serviceplanetest.Runtime, tenant, name string) *pb.DeployServiceJobRequest {
	t.Helper()
	sj := rt.SignJob(t, serviceplanetest.JobManifest(tenant, name))
	return &pb.DeployServiceJobRequest{Job: &pb.SignedServiceJob{
		Payload: sj.Payload, KeyId: sj.KeyID, Signature: sj.Signature,
	}}
}

// tenantOfToken authenticates every token as an operator of the tenant the
// token names.
type tenantOfToken struct{}

func (tenantOfToken) Authorize(_ context.Context, token, _, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	return &platformtoken.AuthorizedContext{Subject: "u1", Username: "alice", TenantID: token, Roles: []string{"operator"}}, nil
}

// dialServices serves svc on a gRPC server behind the authorization
// interceptor, deciding with go-qrdb's RBAC authorizer for a caller that
// holds only granted.
func dialServices(t *testing.T, svc service.ServicesService, granted permission.Permission) pb.ServicesServiceClient {
	t.Helper()
	quicbaaspermission.Register()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.UnaryInterceptor(UnaryAuthorizationInterceptor(
		tenantOfToken{}, WithRBACAuthorizer(rbac.New(&secretsVaultRoleServicer{granted: granted})))))
	RegisterServicesServiceServer(server, NewServicesServer(svc))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufconn",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewServicesServiceClient(conn)
}

// asTenant is the outgoing context of a caller of tenant.
func asTenant(tenant string) context.Context {
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+tenant)
}

func TestServicesJob_TheFourVerbs(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	svc := jobServicesOf(t, rt)
	deployer := dialServices(t, svc, quicbaaspermission.ServicesDeploy)
	reader := dialServices(t, svc, quicbaaspermission.ServicesControl)
	name := &pb.ServiceNameRequest{Name: "report"}

	rec, err := deployer.DeployJob(asTenant("acme"), jobProto(t, rt, "acme", "report"))
	if err != nil {
		t.Fatal(err)
	}
	var m serviceplane.JobManifest
	if err := json.Unmarshal(rec.ManifestJson, &m); err != nil {
		t.Fatal(err)
	}
	if rec.Tenant != "acme" || rec.Name != "report" || rec.Generation == "" || rec.KeyId != serviceplanetest.KeyID ||
		rec.Grants["identity"] != "identity:acme/report" || rec.CreatedAtUnixNano == 0 || rec.UpdatedAtUnixNano == 0 ||
		m.Name != "report" {
		t.Fatalf("deployed %+v", rec)
	}

	got, err := reader.GetJob(asTenant("acme"), name)
	if err != nil || got.Generation != rec.Generation {
		t.Fatalf("get = %+v, %v", got, err)
	}
	list, err := reader.ListJobs(asTenant("acme"), &pb.ListServiceJobsRequest{})
	if err != nil || len(list.Jobs) != 1 || list.Jobs[0].Name != "report" {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// Another tenant neither sees the job nor removes it.
	_, err = reader.GetJob(asTenant("other"), name)
	wantGRPCCode(t, err, codes.NotFound)
	_, err = deployer.UndeployJob(asTenant("other"), name)
	wantGRPCCode(t, err, codes.NotFound)
	if list, err = reader.ListJobs(asTenant("other"), &pb.ListServiceJobsRequest{}); err != nil || len(list.Jobs) != 0 {
		t.Fatalf("another tenant lists %+v, %v", list, err)
	}

	if _, err := deployer.UndeployJob(asTenant("acme"), name); err != nil {
		t.Fatal(err)
	}
	_, err = reader.GetJob(asTenant("acme"), name)
	wantGRPCCode(t, err, codes.NotFound)
}

func TestServicesJob_CodesRefusals(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	client := dialServices(t, jobServicesOf(t, rt), quicbaaspermission.ServicesDeploy)
	ctx := asTenant("acme")

	_, err := client.DeployJob(ctx, &pb.DeployServiceJobRequest{})
	wantGRPCCode(t, err, codes.InvalidArgument)
	_, err = client.DeployJob(ctx, jobProto(t, rt, "other", "report"))
	wantGRPCCode(t, err, codes.PermissionDenied)
	tampered := jobProto(t, rt, "acme", "report")
	tampered.Job.Signature[0] ^= 0xff
	_, err = client.DeployJob(ctx, tampered)
	wantGRPCCode(t, err, codes.PermissionDenied)
	if _, err := client.DeployJob(ctx, jobProto(t, rt, "acme", "report")); err != nil {
		t.Fatal(err)
	}
	_, err = client.DeployJob(ctx, jobProto(t, rt, "acme", "report"))
	wantGRPCCode(t, err, codes.AlreadyExists)

	plane := rt.Plane(t)
	noPlacer := NewServicesServer(service.NewServicesService(func(context.Context) (*serviceplane.Plane, error) { return plane, nil }))
	_, err = noPlacer.DeployJob(tenantctx.WithTenant(context.Background(), "acme"), jobProto(t, rt, "acme", "report"))
	wantGRPCCode(t, err, codes.FailedPrecondition)
}

func TestServicesJob_NilRequestsAndNoService(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for _, c := range []struct {
		srv  *ServicesServer
		code codes.Code
	}{
		{NewServicesServer(jobServicesOf(t, rt)), codes.InvalidArgument},
		{NewServicesServer(nil), codes.Unavailable},
	} {
		_, err := c.srv.DeployJob(ctx, nil)
		wantGRPCCode(t, err, c.code)
		_, err = c.srv.GetJob(ctx, nil)
		wantGRPCCode(t, err, c.code)
		_, err = c.srv.UndeployJob(ctx, nil)
		wantGRPCCode(t, err, c.code)
	}
	_, err := NewServicesServer(nil).ListJobs(ctx, &pb.ListServiceJobsRequest{})
	wantGRPCCode(t, err, codes.Unavailable)
}

// Each caller holds one permission and calls through the server's
// authorization interceptor.
func TestServicesJob_Permissions(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	svc := jobServicesOf(t, rt)
	ctx := asTenant("acme")
	name := &pb.ServiceNameRequest{Name: "report"}

	for _, granted := range []permission.Permission{quicbaaspermission.ServiceRegistryRead, quicbaaspermission.ServicesControl} {
		client := dialServices(t, svc, granted)
		_, err := client.DeployJob(ctx, jobProto(t, rt, "acme", "report"))
		wantGRPCCode(t, err, codes.PermissionDenied)
	}
	deployer := dialServices(t, svc, quicbaaspermission.ServicesDeploy)
	if _, err := deployer.DeployJob(ctx, jobProto(t, rt, "acme", "report")); err != nil {
		t.Fatalf("services:deploy alone: %v", err)
	}
	for _, c := range []struct {
		granted permission.Permission
		code    codes.Code
	}{
		{quicbaaspermission.ServiceRegistryRead, codes.PermissionDenied},
		{quicbaaspermission.ServicesDeploy, codes.PermissionDenied},
		{quicbaaspermission.ServicesControl, codes.OK},
	} {
		client := dialServices(t, svc, c.granted)
		_, err := client.GetJob(ctx, name)
		wantGRPCCode(t, err, c.code)
		_, err = client.ListJobs(ctx, &pb.ListServiceJobsRequest{})
		wantGRPCCode(t, err, c.code)
	}
	_, err := dialServices(t, svc, quicbaaspermission.ServicesControl).UndeployJob(ctx, name)
	wantGRPCCode(t, err, codes.PermissionDenied)
	if _, err := deployer.UndeployJob(ctx, name); err != nil {
		t.Fatal(err)
	}
}
