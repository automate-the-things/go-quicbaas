// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package grpc

import (
	"context"
	"encoding/json"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// ServicesServer serves quicbaas.services.v1.ServicesService: the service
// plane's seven lifecycle verbs and four job verbs over ServicesService.
type ServicesServer struct {
	svc service.ServicesService
}

// NewServicesServer serves svc over gRPC.
func NewServicesServer(svc service.ServicesService) *ServicesServer {
	return &ServicesServer{svc: svc}
}

// RegisterServicesServiceServer registers srv on server.
func RegisterServicesServiceServer(server *grpc.Server, srv *ServicesServer) {
	pb.RegisterServicesServiceServer(server, srv)
}

func (s *ServicesServer) service() (service.ServicesService, error) {
	if s == nil || s.svc == nil {
		return nil, status.Error(codes.Unavailable, "the service plane is not available on this node")
	}
	return s.svc, nil
}

// Deploy verifies and launches a signed manifest.
func (s *ServicesServer) Deploy(ctx context.Context, req *pb.DeployServiceRequest) (*pb.ServiceRecord, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	if req == nil || req.Manifest == nil {
		return nil, status.Error(codes.InvalidArgument, "manifest is required")
	}
	rec, err := svc.Deploy(ctx, &service.DeployServiceRequest{Manifest: &serviceplane.SignedManifest{
		Payload:   req.Manifest.Payload,
		KeyID:     req.Manifest.KeyId,
		Signature: req.Manifest.Signature,
	}})
	if err != nil {
		return nil, toProtoError(err)
	}
	return serviceRecordToProto(rec)
}

// Redeploy rolls a signed release out through the rollout controller.
func (s *ServicesServer) Redeploy(ctx context.Context, req *pb.RedeployServiceRequest) (*pb.ServiceRecord, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	if req == nil || req.Release == nil {
		return nil, status.Error(codes.InvalidArgument, "release is required")
	}
	rec, err := svc.Redeploy(ctx, &service.RedeployServiceRequest{Release: &serviceplane.SignedRelease{
		Payload:   req.Release.Payload,
		KeyID:     req.Release.KeyId,
		Signature: req.Release.Signature,
	}})
	if err != nil {
		return nil, toProtoError(err)
	}
	return serviceRecordToProto(rec)
}

// Undeploy halts a settled service, revokes its grants and removes it.
func (s *ServicesServer) Undeploy(ctx context.Context, req *pb.ServiceNameRequest) (*pb.UndeployServiceResponse, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is nil")
	}
	if err := svc.Undeploy(ctx, &service.ServiceNameRequest{Name: req.Name}); err != nil {
		return nil, toProtoError(err)
	}
	return &pb.UndeployServiceResponse{}, nil
}

// Start launches a stopped service.
func (s *ServicesServer) Start(ctx context.Context, req *pb.ServiceNameRequest) (*pb.ServiceRecord, error) {
	return s.byName(ctx, req, func(svc service.ServicesService) servicesNameVerb { return svc.Start })
}

// Stop halts a running service.
func (s *ServicesServer) Stop(ctx context.Context, req *pb.ServiceNameRequest) (*pb.ServiceRecord, error) {
	return s.byName(ctx, req, func(svc service.ServicesService) servicesNameVerb { return svc.Stop })
}

// Resume launches a halted service.
func (s *ServicesServer) Resume(ctx context.Context, req *pb.ServiceNameRequest) (*pb.ServiceRecord, error) {
	return s.byName(ctx, req, func(svc service.ServicesService) servicesNameVerb { return svc.Resume })
}

// Restart halts and launches a running or halted service.
func (s *ServicesServer) Restart(ctx context.Context, req *pb.ServiceNameRequest) (*pb.ServiceRecord, error) {
	return s.byName(ctx, req, func(svc service.ServicesService) servicesNameVerb { return svc.Restart })
}

type servicesNameVerb func(context.Context, *service.ServiceNameRequest) (*service.ServiceRecord, error)

func (s *ServicesServer) byName(ctx context.Context, req *pb.ServiceNameRequest, pick func(service.ServicesService) servicesNameVerb) (*pb.ServiceRecord, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is nil")
	}
	rec, err := pick(svc)(ctx, &service.ServiceNameRequest{Name: req.Name})
	if err != nil {
		return nil, toProtoError(err)
	}
	return serviceRecordToProto(rec)
}

// DeployJob verifies and stores a signed job.
func (s *ServicesServer) DeployJob(ctx context.Context, req *pb.DeployServiceJobRequest) (*pb.ServiceJobRecord, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	if req == nil || req.Job == nil {
		return nil, status.Error(codes.InvalidArgument, "job is required")
	}
	rec, err := svc.DeployJob(ctx, &service.DeployJobRequest{Job: &serviceplane.SignedJob{
		Payload:   req.Job.Payload,
		KeyID:     req.Job.KeyId,
		Signature: req.Job.Signature,
	}})
	if err != nil {
		return nil, toProtoError(err)
	}
	return jobRecordToProto(rec)
}

// UndeployJob removes a job and revokes its grants.
func (s *ServicesServer) UndeployJob(ctx context.Context, req *pb.ServiceNameRequest) (*pb.UndeployServiceJobResponse, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is nil")
	}
	if err := svc.UndeployJob(ctx, &service.ServiceNameRequest{Name: req.Name}); err != nil {
		return nil, toProtoError(err)
	}
	return &pb.UndeployServiceJobResponse{}, nil
}

// GetJob answers one of the caller tenant's jobs.
func (s *ServicesServer) GetJob(ctx context.Context, req *pb.ServiceNameRequest) (*pb.ServiceJobRecord, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is nil")
	}
	rec, err := svc.GetJob(ctx, &service.ServiceNameRequest{Name: req.Name})
	if err != nil {
		return nil, toProtoError(err)
	}
	return jobRecordToProto(rec)
}

// ListJobs answers the caller tenant's jobs.
func (s *ServicesServer) ListJobs(ctx context.Context, _ *pb.ListServiceJobsRequest) (*pb.ListServiceJobsResponse, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	recs, err := svc.ListJobs(ctx)
	if err != nil {
		return nil, toProtoError(err)
	}
	out := &pb.ListServiceJobsResponse{Jobs: make([]*pb.ServiceJobRecord, 0, len(recs))}
	for _, rec := range recs {
		job, err := jobRecordToProto(rec)
		if err != nil {
			return nil, err
		}
		out.Jobs = append(out.Jobs, job)
	}
	return out, nil
}

func jobRecordToProto(rec *service.JobRecord) (*pb.ServiceJobRecord, error) {
	if rec == nil {
		return nil, status.Error(codes.Internal, "the service plane answered no job record")
	}
	out := &pb.ServiceJobRecord{
		Tenant:       rec.Tenant,
		Name:         rec.Name,
		Generation:   rec.Generation,
		Runs:         rec.Runs,
		Grants:       rec.Grants,
		SchedulerJob: rec.SchedulerJob,
		KeyId:        rec.KeyID,
	}
	if !rec.CreatedAt.IsZero() {
		out.CreatedAtUnixNano = rec.CreatedAt.UnixNano()
	}
	if !rec.UpdatedAt.IsZero() {
		out.UpdatedAtUnixNano = rec.UpdatedAt.UnixNano()
	}
	if rec.Manifest != nil {
		raw, err := json.Marshal(rec.Manifest)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "encode job manifest: %v", err)
		}
		out.ManifestJson = raw
	}
	return out, nil
}

func serviceRecordToProto(rec *service.ServiceRecord) (*pb.ServiceRecord, error) {
	if rec == nil {
		return nil, status.Error(codes.Internal, "the service plane answered no record")
	}
	out := &pb.ServiceRecord{
		Tenant:   rec.Tenant,
		Name:     rec.Name,
		State:    rec.State,
		Verb:     rec.Verb,
		Revision: rec.Revision,
		Restarts: rec.Restarts,
		Grants:   rec.Grants,
		Reason:   rec.Reason,
		KeyId:    rec.KeyID,
	}
	if !rec.UpdatedAt.IsZero() {
		out.UpdatedAtUnixNano = rec.UpdatedAt.UnixNano()
	}
	if rec.Manifest != nil {
		raw, err := json.Marshal(rec.Manifest)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "encode manifest: %v", err)
		}
		out.ManifestJson = raw
	}
	if rec.Writer != nil {
		out.Writer = &pb.ServiceWriterRecord{
			Class:     string(rec.Writer.Class),
			OwnerKind: rec.Writer.Owner.Kind,
			OwnerName: rec.Writer.Owner.Name,
		}
	}
	return out, nil
}
