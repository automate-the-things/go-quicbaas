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
	stderrors "errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// The service plane on the in-process embedded transport: the handlers call
// the same ServicesService every wire transport serves.

const servicesService = servicesclient.ServiceName

func servicesOf(svc service.QuicBaaS) (service.ServicesService, error) {
	s := svc.Services()
	if s == nil {
		return nil, NewServiceNotConfiguredError("Services")
	}
	return s, nil
}

// servicesManifestHandler serves Deploy or Redeploy.
func servicesManifestHandler(method string, verb func(service.ServicesService, context.Context, *service.DeployServiceRequest) (*service.ServiceRecord, error)) handlerFunc {
	return func(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
		s, err := servicesOf(svc)
		if err != nil {
			return nil, err
		}
		r, ok := req.(*servicesclient.DeployRequest)
		if !ok || r == nil {
			return nil, NewInvalidRequestTypeError(servicesService, method, "*services.DeployRequest", typeNameOf(req))
		}
		var signed *serviceplane.SignedManifest
		if r.Manifest != nil {
			signed = &serviceplane.SignedManifest{Payload: r.Manifest.Payload, KeyID: r.Manifest.KeyID, Signature: r.Manifest.Signature}
		}
		rec, err := verb(s, ctx, &service.DeployServiceRequest{Manifest: signed})
		if err != nil {
			return nil, servicesError(method, err)
		}
		return servicesRecord(rec)
	}
}

// handleServicesRedeploy rolls a signed release of a deployed service.
func handleServicesRedeploy(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	s, err := servicesOf(svc)
	if err != nil {
		return nil, err
	}
	r, ok := req.(*servicesclient.RedeployRequest)
	if !ok || r == nil || r.Release == nil {
		return nil, NewInvalidRequestTypeError(servicesService, "Redeploy", "*services.RedeployRequest", typeNameOf(req))
	}
	release := &serviceplane.SignedRelease{Payload: r.Release.Payload, KeyID: r.Release.KeyID, Signature: r.Release.Signature}
	rec, err := s.Redeploy(ctx, &service.RedeployServiceRequest{Release: release})
	if err != nil {
		return nil, servicesError("Redeploy", err)
	}
	return servicesRecord(rec)
}

// servicesNameHandler serves a verb or read that addresses a service by name.
func servicesNameHandler(method string, verb func(service.ServicesService, context.Context, *service.ServiceNameRequest) (*service.ServiceRecord, error)) handlerFunc {
	return func(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
		s, err := servicesOf(svc)
		if err != nil {
			return nil, err
		}
		r, ok := req.(*servicesclient.NameRequest)
		if !ok || r == nil {
			return nil, NewInvalidRequestTypeError(servicesService, method, "*services.NameRequest", typeNameOf(req))
		}
		rec, err := verb(s, ctx, &service.ServiceNameRequest{Name: r.Name})
		if err != nil {
			return nil, servicesError(method, err)
		}
		return servicesRecord(rec)
	}
}

func handleServicesUndeploy(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	s, err := servicesOf(svc)
	if err != nil {
		return nil, err
	}
	r, ok := req.(*servicesclient.NameRequest)
	if !ok || r == nil {
		return nil, NewInvalidRequestTypeError(servicesService, "Undeploy", "*services.NameRequest", typeNameOf(req))
	}
	return nil, servicesError("Undeploy", s.Undeploy(ctx, &service.ServiceNameRequest{Name: r.Name}))
}

// handleServicesDeployJob deploys a signed job.
func handleServicesDeployJob(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	s, err := servicesOf(svc)
	if err != nil {
		return nil, err
	}
	r, ok := req.(*servicesclient.DeployJobRequest)
	if !ok || r == nil || r.Job == nil {
		return nil, NewInvalidRequestTypeError(servicesService, "DeployJob", "*services.DeployJobRequest", typeNameOf(req))
	}
	job := &serviceplane.SignedJob{Payload: r.Job.Payload, KeyID: r.Job.KeyID, Signature: r.Job.Signature}
	rec, err := s.DeployJob(ctx, &service.DeployJobRequest{Job: job})
	if err != nil {
		return nil, servicesError("DeployJob", err)
	}
	return servicesJobRecord(rec)
}

func handleServicesUndeployJob(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	s, err := servicesOf(svc)
	if err != nil {
		return nil, err
	}
	r, ok := req.(*servicesclient.NameRequest)
	if !ok || r == nil {
		return nil, NewInvalidRequestTypeError(servicesService, "UndeployJob", "*services.NameRequest", typeNameOf(req))
	}
	return nil, servicesError("UndeployJob", s.UndeployJob(ctx, &service.ServiceNameRequest{Name: r.Name}))
}

func handleServicesGetJob(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	s, err := servicesOf(svc)
	if err != nil {
		return nil, err
	}
	r, ok := req.(*servicesclient.NameRequest)
	if !ok || r == nil {
		return nil, NewInvalidRequestTypeError(servicesService, "GetJob", "*services.NameRequest", typeNameOf(req))
	}
	rec, err := s.GetJob(ctx, &service.ServiceNameRequest{Name: r.Name})
	if err != nil {
		return nil, servicesError("GetJob", err)
	}
	return servicesJobRecord(rec)
}

func handleServicesListJobs(ctx context.Context, svc service.QuicBaaS, _ interface{}) (interface{}, error) {
	s, err := servicesOf(svc)
	if err != nil {
		return nil, err
	}
	recs, err := s.ListJobs(ctx)
	if err != nil {
		return nil, servicesError("ListJobs", err)
	}
	out := make([]*servicesclient.JobRecord, 0, len(recs))
	for _, rec := range recs {
		job, err := servicesJobRecord(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, nil
}

// servicesJobRecord converts a job record to the SDK's.
func servicesJobRecord(rec *service.JobRecord) (*servicesclient.JobRecord, error) {
	raw, err := json.Marshal(rec.Manifest)
	if err != nil {
		return nil, fmt.Errorf("encode job %s: %w", rec.Name, err)
	}
	return &servicesclient.JobRecord{
		Tenant: rec.Tenant, Name: rec.Name, Generation: rec.Generation, Runs: rec.Runs,
		Grants: rec.Grants, SchedulerJob: rec.SchedulerJob,
		CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt, KeyID: rec.KeyID, Manifest: raw,
	}, nil
}

// servicesError answers a write the service's writer class refused as the
// SDK's typed refusal, built from the plane's structured one; any other
// error (nil included) passes unchanged to the transport's classifier.
func servicesError(method string, err error) error {
	var refused *writerclass.RefusedError
	if !stderrors.As(err, &refused) {
		return err
	}
	return errors.NewWriterClassRefused("embedded."+servicesService+"."+method,
		string(refused.Op), refused.Kind, refused.Name,
		writerClassRecord(refused.Held), writerClassRecord(refused.Writer))
}

func writerClassRecord(r writerclass.Record) errors.WriterClassRecord {
	return errors.WriterClassRecord{Class: string(r.Class), OwnerKind: r.Owner.Kind, OwnerName: r.Owner.Name}
}

// servicesRecord converts a service record to the SDK's.
func servicesRecord(rec *service.ServiceRecord) (*servicesclient.Record, error) {
	out := &servicesclient.Record{
		Tenant: rec.Tenant, Name: rec.Name, State: rec.State, Verb: rec.Verb,
		Revision: rec.Revision, Restarts: rec.Restarts, Grants: rec.Grants,
		Reason: rec.Reason, UpdatedAt: rec.UpdatedAt, KeyID: rec.KeyID,
	}
	if rec.Writer != nil {
		out.Writer = &servicesclient.WriterRecord{Class: string(rec.Writer.Class)}
		if owner := rec.Writer.Owner; owner != (writerclass.OwnerReference{}) {
			out.Writer.Owner = &servicesclient.WriterOwner{Kind: owner.Kind, Name: owner.Name}
		}
	}
	if rec.Manifest != nil {
		raw, err := json.Marshal(rec.Manifest)
		if err != nil {
			return nil, err
		}
		out.Manifest = raw
	}
	return out, nil
}
