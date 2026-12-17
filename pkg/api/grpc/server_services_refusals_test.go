package grpc

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func TestServicesServer_RedeployAndUndeployRefusals(t *testing.T) {
	srv, rt := servicesServer(t)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	_, err := srv.Redeploy(ctx, nil)
	wantGRPCCode(t, err, codes.InvalidArgument)
	_, err = srv.Redeploy(ctx, &pb.RedeployServiceRequest{})
	wantGRPCCode(t, err, codes.InvalidArgument)
	_, err = srv.Undeploy(ctx, nil)
	wantGRPCCode(t, err, codes.InvalidArgument)

	// Nothing is deployed: a release and an undeploy of web find no service.
	_, err = srv.Redeploy(ctx, releaseProto(rt.SignRelease(t, "acme", "web")))
	wantGRPCCode(t, err, codes.NotFound)
	_, err = srv.Undeploy(ctx, &pb.ServiceNameRequest{Name: "web"})
	wantGRPCCode(t, err, codes.NotFound)

	// A tampered release is refused as unsigned.
	if _, err := srv.Deploy(ctx, signedProto(rt.Sign(t, "acme", "web"))); err != nil {
		t.Fatal(err)
	}
	tampered := releaseProto(rt.SignRelease(t, "acme", "web"))
	tampered.Release.Signature[0] ^= 0xff
	_, err = srv.Redeploy(ctx, tampered)
	wantGRPCCode(t, err, codes.PermissionDenied)
}

func TestServicesServer_EveryVerbNeedsTheService(t *testing.T) {
	web := &pb.ServiceNameRequest{Name: "web"}
	ctx := context.Background()
	unset := NewServicesServer(nil)
	_, err := unset.Deploy(ctx, &pb.DeployServiceRequest{})
	wantGRPCCode(t, err, codes.Unavailable)
	_, err = unset.Redeploy(ctx, &pb.RedeployServiceRequest{})
	wantGRPCCode(t, err, codes.Unavailable)
	_, err = unset.Undeploy(ctx, web)
	wantGRPCCode(t, err, codes.Unavailable)

	noPlane := NewServicesServer(service.NewServicesService(nil))
	acme := tenantctx.WithTenant(ctx, "acme")
	_, err = noPlane.Undeploy(acme, web)
	wantGRPCCode(t, err, codes.FailedPrecondition)
}

func TestServicesServer_RecordToProtoRefusesNoRecord(t *testing.T) {
	_, err := serviceRecordToProto(nil)
	wantGRPCCode(t, err, codes.Internal)
	rec, err := serviceRecordToProto(&service.ServiceRecord{Tenant: "acme", Name: "web"})
	if err != nil || rec.ManifestJson != nil || rec.UpdatedAtUnixNano != 0 {
		t.Fatalf("a bare record = %+v, %v", rec, err)
	}
}

func TestRegisterServicesServiceServer_ServesTheServicesService(t *testing.T) {
	s := grpc.NewServer()
	RegisterServicesServiceServer(s, NewServicesServer(nil))
	if _, ok := s.GetServiceInfo()[pb.ServicesService_ServiceDesc.ServiceName]; !ok {
		t.Fatalf("services service not registered: %v", s.GetServiceInfo())
	}
}
