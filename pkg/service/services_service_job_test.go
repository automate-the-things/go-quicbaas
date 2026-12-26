// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package service

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// servicesOn serves the verbs over one plane.
func servicesOn(plane *serviceplane.Plane) ServicesService {
	return NewServicesService(func(context.Context) (*serviceplane.Plane, error) { return plane, nil })
}

// jobServices serves the verbs over a plane of rt that runs jobs.
func jobServices(t *testing.T, rt *serviceplanetest.Runtime) ServicesService {
	t.Helper()
	return servicesOn(rt.JobPlane(t, placement.New(placementtest.New()), "node-a"))
}

func signedJob(t *testing.T, rt *serviceplanetest.Runtime, tenant, name string) *DeployJobRequest {
	t.Helper()
	return &DeployJobRequest{Job: rt.SignJob(t, serviceplanetest.JobManifest(tenant, name))}
}

func TestServicesService_JobVerbsInTheCallersTenant(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	svc := jobServices(t, rt)

	empty, err := svc.ListJobs(in("acme"))
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := json.Marshal(empty); err != nil || string(raw) != "[]" {
		t.Fatalf("a tenant with no jobs lists %s (%v), want []", raw, err)
	}

	rec, err := svc.DeployJob(in("acme"), signedJob(t, rt, "acme", "report"))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Tenant != "acme" || rec.Name != "report" || rec.KeyID != serviceplanetest.KeyID || rec.Generation == "" {
		t.Fatalf("deployed %+v", rec)
	}
	if rec.Manifest == nil || rec.Manifest.Name != "report" || rec.Manifest.Role != "operator" {
		t.Fatalf("the record's manifest is %+v", rec.Manifest)
	}
	if got := rec.Grants["identity"]; got != "identity:acme/report" {
		t.Fatalf("identity grant %q", got)
	}
	if rec.CreatedAt.IsZero() || rec.UpdatedAt.IsZero() {
		t.Fatalf("the record has no times: %+v", rec)
	}

	got, err := svc.GetJob(in("acme"), &ServiceNameRequest{Name: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != rec.Name || got.Generation != rec.Generation {
		t.Fatalf("got %+v, want %+v", got, rec)
	}
	jobs, err := svc.ListJobs(in("acme"))
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Name != "report" {
		t.Fatalf("listed %+v", jobs)
	}

	if err := svc.UndeployJob(in("acme"), &ServiceNameRequest{Name: "report"}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.GetJob(in("acme"), &ServiceNameRequest{Name: "report"})
	wantCode(t, err, errors.ErrNotFound)
	wantCode(t, svc.UndeployJob(in("acme"), &ServiceNameRequest{Name: "report"}), errors.ErrNotFound)
}

// A scheduled job's record names the scheduler job that starts its runs.
func TestServicesService_JobRecordOfAScheduledJob(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	j := serviceplanetest.JobManifest("acme", "nightly")
	j.Schedule = "0 3 * * *"
	rec, err := jobServices(t, rt).DeployJob(in("acme"), &DeployJobRequest{Job: rt.SignJob(t, j)})
	if err != nil {
		t.Fatal(err)
	}
	if rec.SchedulerJob == 0 || rec.Manifest.Schedule != "0 3 * * *" {
		t.Fatalf("scheduled job record %+v", rec)
	}
}

func TestServicesService_JobRefusesAnotherTenant(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	svc := jobServices(t, rt)
	if _, err := svc.DeployJob(in("acme"), signedJob(t, rt, "acme", "report")); err != nil {
		t.Fatal(err)
	}

	_, err := svc.DeployJob(in("other"), signedJob(t, rt, "acme", "report"))
	wantCode(t, err, errors.ErrForbidden)
	_, err = svc.GetJob(in("other"), &ServiceNameRequest{Name: "report"})
	wantCode(t, err, errors.ErrNotFound)
	wantCode(t, svc.UndeployJob(in("other"), &ServiceNameRequest{Name: "report"}), errors.ErrNotFound)
	jobs, err := svc.ListJobs(in("other"))
	if err != nil || len(jobs) != 0 {
		t.Fatalf("another tenant lists %+v (%v)", jobs, err)
	}
	if _, err := svc.GetJob(in("acme"), &ServiceNameRequest{Name: "report"}); err != nil {
		t.Fatalf("the owner's job is gone: %v", err)
	}
}

func TestServicesService_JobRefusals(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	svc := jobServices(t, rt)

	tampered := signedJob(t, rt, "acme", "report")
	tampered.Job.Signature[0] ^= 0xff
	_, err := svc.DeployJob(in("acme"), tampered)
	wantCode(t, err, errors.ErrForbidden)

	bad := serviceplanetest.JobManifest("acme", "report")
	bad.Containers = nil
	payload, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.DeployJob(in("acme"), &DeployJobRequest{Job: &serviceplane.SignedJob{
		Payload: payload, KeyID: serviceplanetest.KeyID,
		Signature: ed25519.Sign(rt.Key, append([]byte("quicbaas.serviceplane.job.v1\n"), payload...)),
	}})
	wantCode(t, err, errors.ErrInvalidInput)

	if _, err := svc.DeployJob(in("acme"), signedJob(t, rt, "acme", "report")); err != nil {
		t.Fatal(err)
	}
	_, err = svc.DeployJob(in("acme"), signedJob(t, rt, "acme", "report"))
	wantCode(t, err, errors.ErrAlreadyExists)

	_, err = servicesOn(rt.Plane(t)).DeployJob(in("acme"), signedJob(t, rt, "acme", "report"))
	wantCode(t, err, errors.ErrPreconditionFailed)
}

// eachJobVerb runs every job verb and checks the code it answers.
func eachJobVerb(t *testing.T, svc ServicesService, ctx context.Context, job *DeployJobRequest, code errors.ErrorCode) {
	t.Helper()
	name := &ServiceNameRequest{Name: "report"}
	_, err := svc.DeployJob(ctx, job)
	wantCode(t, err, code)
	_, err = svc.GetJob(ctx, name)
	wantCode(t, err, code)
	_, err = svc.ListJobs(ctx)
	wantCode(t, err, code)
	wantCode(t, svc.UndeployJob(ctx, name), code)
}

func TestServicesService_JobRequestsAndCallers(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	svc := jobServices(t, rt)
	job := signedJob(t, rt, "acme", "report")

	_, err := svc.DeployJob(in("acme"), nil)
	wantCode(t, err, errors.ErrInvalidInput)
	_, err = svc.DeployJob(in("acme"), &DeployJobRequest{})
	wantCode(t, err, errors.ErrInvalidInput)
	_, err = svc.GetJob(in("acme"), nil)
	wantCode(t, err, errors.ErrInvalidInput)
	wantCode(t, svc.UndeployJob(in("acme"), nil), errors.ErrInvalidInput)

	_, noTenant := tenantctx.FromContext(context.Background(), "services")
	eachJobVerb(t, svc, context.Background(), job, errors.Code(noTenant))
	eachJobVerb(t, svc, tenantctx.WithSystem(context.Background()), job, errors.ErrForbidden)
	eachJobVerb(t, NewServicesService(nil), in("acme"), job, errors.ErrPreconditionFailed)

	// A resolver's own coded error keeps its code.
	eachJobVerb(t, NewServicesService(func(context.Context) (*serviceplane.Plane, error) {
		return nil, errors.New(errors.ErrConflict, "resolver", "not yet")
	}), in("acme"), job, errors.ErrConflict)
}

// codedGrant refuses every grant with an error that carries its own code.
type codedGrant struct{ kind serviceplane.GrantKind }

func (g codedGrant) Kind() serviceplane.GrantKind { return g.kind }

func (codedGrant) Grant(context.Context, *serviceplane.Manifest, string) (string, error) {
	return "", errors.New(errors.ErrNotFound, "grant", "no such role")
}

func (codedGrant) Revoke(context.Context, *serviceplane.Manifest, string) error { return nil }

// A dependency that fails under a job answers unavailable, whatever code its
// own error carries: that code says nothing about the job.
func TestServicesService_JobGrantFailureIsUnavailable(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	rt.Grants = slices.Clone(rt.Grants)
	rt.Grants[0] = codedGrant{rt.Grants[0].Kind()}
	_, err := jobServices(t, rt).DeployJob(in("acme"), signedJob(t, rt, "acme", "report"))
	wantCode(t, err, errors.ErrUnavailable)
}

// A write the writer class refuses is the typed refusal, not the code of the
// sentinel it travelled under.
func TestServicesService_JobErrorKeepsTheWriterClassRefusal(t *testing.T) {
	refused := &serviceplane.ServiceError{Op: "deploy", Sentinel: serviceplane.ErrStore, Cause: &writerclass.RefusedError{}}
	wantCode(t, jobsError("op", refused), errors.ErrConflict)
}
