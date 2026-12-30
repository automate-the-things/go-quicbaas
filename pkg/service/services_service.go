// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package service

import (
	"context"
	stderrors "errors"
	"time"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/rollout"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/transparency"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// ServicesService serves the service plane's seven lifecycle verbs (deploy,
// undeploy, redeploy, start, stop, resume, restart) and its four job verbs
// (deploy, undeploy, get, list) to every transport. Every verb acts in the caller's tenant: a manifest that
// names another tenant is refused, and the name verbs address the caller's
// own services only.
type ServicesService interface {
	Deploy(ctx context.Context, req *DeployServiceRequest) (*ServiceRecord, error)
	Redeploy(ctx context.Context, req *RedeployServiceRequest) (*ServiceRecord, error)
	Undeploy(ctx context.Context, req *ServiceNameRequest) error
	Start(ctx context.Context, req *ServiceNameRequest) (*ServiceRecord, error)
	Stop(ctx context.Context, req *ServiceNameRequest) (*ServiceRecord, error)
	Resume(ctx context.Context, req *ServiceNameRequest) (*ServiceRecord, error)
	Restart(ctx context.Context, req *ServiceNameRequest) (*ServiceRecord, error)
	// DeployJob stores a signed job and grants it its identity. GetJob,
	// ListJobs and UndeployJob address the caller tenant's jobs, which are
	// named apart from its services.
	DeployJob(ctx context.Context, req *DeployJobRequest) (*JobRecord, error)
	UndeployJob(ctx context.Context, req *ServiceNameRequest) error
	GetJob(ctx context.Context, req *ServiceNameRequest) (*JobRecord, error)
	ListJobs(ctx context.Context) ([]*JobRecord, error)
}

// DeployServiceRequest carries a signed manifest to Deploy or Redeploy.
type DeployServiceRequest struct {
	Manifest *serviceplane.SignedManifest `json:"manifest"`
}

// RedeployServiceRequest carries the signed release a redeploy rolls out.
type RedeployServiceRequest struct {
	Release *serviceplane.SignedRelease `json:"release"`
}

// DeployJobRequest carries the signed job a job deploy stores.
type DeployJobRequest struct {
	Job *serviceplane.SignedJob `json:"job"`
}

// ServiceNameRequest names one of the caller tenant's services, or one of
// its jobs on the job verbs.
type ServiceNameRequest struct {
	Name string `json:"name"`
}

// ServiceRecord is a service as every transport answers it: its lifecycle
// state, the manifest it runs (decoded from the signed payload) and the
// references its grants returned.
type ServiceRecord struct {
	Tenant    string                 `json:"tenant"`
	Name      string                 `json:"name"`
	State     string                 `json:"state"`
	Verb      string                 `json:"verb,omitempty"`
	Revision  int64                  `json:"revision"`
	Restarts  int64                  `json:"restarts"`
	Grants    map[string]string      `json:"grants,omitempty"`
	Reason    string                 `json:"reason,omitempty"`
	UpdatedAt time.Time              `json:"updated_at"`
	KeyID     string                 `json:"key_id"`
	Manifest  *serviceplane.Manifest `json:"manifest"`
	// Writer is the service's writer-class record (class api for a service
	// the verbs deployed); nil only for a record stored without one.
	Writer *writerclass.Record `json:"writer,omitempty"`
}

// JobRecord is a deployed job as every transport answers it: the manifest its
// runs follow (decoded from the signed payload), how many runs it has
// started and the references its grants returned.
type JobRecord struct {
	Tenant     string `json:"tenant"`
	Name       string `json:"name"`
	Generation string `json:"generation"`
	Runs       int64  `json:"runs"`
	// Grants maps each grant kind to the reference its grant returned.
	Grants map[string]string `json:"grants,omitempty"`
	// SchedulerJob is the scheduler job that starts the runs of a job with
	// a schedule; zero for a job without one.
	SchedulerJob uint64                    `json:"scheduler_job,omitempty"`
	CreatedAt    time.Time                 `json:"created_at"`
	UpdatedAt    time.Time                 `json:"updated_at"`
	KeyID        string                    `json:"key_id"`
	Manifest     *serviceplane.JobManifest `json:"manifest"`
}

// ServicePlaneRuntime is what an application supplies for the service plane
// to act: the launcher that runs a verified manifest, one grant per grant
// kind, and the verifier that holds the manifest signing keys. The store
// comes from the node (go-qrdb through cas.Writer). With no Grants, the node
// builds the five itself (grants.All) from its CA, secrets manager, platform
// registry and IAM identity store. The appraiser, when supplied, lets the
// node run the rollout controller that redeploys signed releases.
type ServicePlaneRuntime struct {
	// Launcher runs the units; nil is the node's own. One that does not
	// declare the confidential-vm isolation class (IsolationEnforcer) runs
	// node units only: the plane refuses the others.
	Launcher serviceplane.Launcher
	// SandboxProviders holds the providers that run units of the
	// confidential-vm isolation class, for the node's own launcher. Nil has
	// none, and such a unit is refused. Until the launcher takes the node's
	// platform class from attestation, no provider is selected and such a
	// unit is refused even with one registered. Unused when Launcher is set.
	SandboxProviders *orchestration.SandboxProviderRegistry
	Grants           []serviceplane.Grant
	Verifier         serviceplane.Verifier
	// Appraiser checks a filled slot before a release rollout switches to
	// it. With one, and a Keyring Verifier, the node runs the rollout
	// controller and Plane.Redeploy rolls signed releases through the A/B
	// slots; with none, a release redeploy is refused.
	Appraiser rollout.Appraiser
	// TransparencyLog receives the deployment and slot-switch records a
	// rollout appends before it switches a name. Appends fail closed: with
	// none, a release rollout never switches and rolls back.
	TransparencyLog transparency.Log
	// Domain is the zone registered names and certificates live under
	// (<name>.<tenant>.<Domain>) when the node builds the grants. Empty
	// means the operator SPIFFE trust domain.
	Domain string
	// Volumes is the provider the node's own launcher attaches manifest
	// volumes with. The zero value has none, and a service that declares a
	// volume is then refused. Unused when Launcher is set.
	Volumes fleet.VolumeConfig
	// Placer is the placement engine the plane asks for the node of each
	// service's instance before its first launch
	// (serviceplane.Config.ServicePlacer); the node's *placement.Placer
	// serves. It is apart from the placer the node composes for job runs.
	// Nil leaves the node choice to the Launcher, which runs the instance
	// on the node that serves the deploy.
	Placer serviceplane.Placer
}

// ServicePlaneResolver answers the node's plane, built on first use, or why
// it cannot be built yet.
type ServicePlaneResolver func(ctx context.Context) (*serviceplane.Plane, error)

// ErrServicePlaneNotConfigured reports a node with no ServicePlaneRuntime.
var ErrServicePlaneNotConfigured = errors.New(errors.ErrPreconditionFailed, "ServicesService",
	"the service plane is not configured on this node: it needs a launcher, the grants and a manifest keyring")

// ErrServicesNilRequest reports a verb called without its request.
var ErrServicesNilRequest = errors.New(errors.ErrInvalidInput, "ServicesService", "request is required")

// ErrServicesTenant reports a manifest that names a tenant other than the
// caller's, or a caller with no tenant of its own.
var ErrServicesTenant = errors.New(errors.ErrForbidden, "ServicesService",
	"a service is deployed and addressed in the caller's own tenant only")

type servicesService struct {
	resolve ServicePlaneResolver
}

// NewServicesService serves the verbs over resolve. A nil resolve answers
// ErrServicePlaneNotConfigured on every call.
func NewServicesService(resolve ServicePlaneResolver) ServicesService {
	return &servicesService{resolve: resolve}
}

// apiWriter is the writer-class record of the services verbs: class api,
// what an infrastructure-as-code client manages.
var apiWriter = writerclass.Record{Class: writerclass.ClassAPI}

// plane answers the node's plane, the caller's tenant, and ctx carrying the
// verbs' writer class (api): the class is set here, by the code path that
// writes, never read from the request.
func (s *servicesService) plane(ctx context.Context) (context.Context, *serviceplane.Plane, string, error) {
	if s.resolve == nil {
		return nil, nil, "", ErrServicePlaneNotConfigured
	}
	tenant, err := tenantctx.FromContext(ctx, "services")
	if err != nil {
		return nil, nil, "", err
	}
	if tenant == "" || tenantctx.IsSystem(tenant) {
		return nil, nil, "", ErrServicesTenant
	}
	p, err := s.resolve(ctx)
	if err != nil {
		return nil, nil, "", servicesError("ServicesService.resolve", err)
	}
	return writerclass.WithWriter(ctx, apiWriter), p, tenant, nil
}

func (s *servicesService) Deploy(ctx context.Context, req *DeployServiceRequest) (*ServiceRecord, error) {
	if req == nil || req.Manifest == nil {
		return nil, ErrServicesNilRequest
	}
	ctx, p, tenant, err := s.plane(ctx)
	if err != nil {
		return nil, err
	}
	// The plane checks the caller's tenant against the verified payload.
	svc, err := p.Deploy(ctx, tenant, req.Manifest)
	if err != nil {
		return nil, servicesError("ServicesService.deploy", err)
	}
	return serviceRecord(svc), nil
}

// Redeploy rolls the signed release out through the plane's rollout
// controller: appraisal, A/B slot staging and the rollout leader claim.
func (s *servicesService) Redeploy(ctx context.Context, req *RedeployServiceRequest) (*ServiceRecord, error) {
	if req == nil || req.Release == nil {
		return nil, ErrServicesNilRequest
	}
	ctx, p, tenant, err := s.plane(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := p.Redeploy(ctx, tenant, req.Release)
	if err != nil {
		return nil, servicesError("ServicesService.redeploy", err)
	}
	return serviceRecord(svc), nil
}

func (s *servicesService) Undeploy(ctx context.Context, req *ServiceNameRequest) error {
	if req == nil {
		return ErrServicesNilRequest
	}
	ctx, p, tenant, err := s.plane(ctx)
	if err != nil {
		return err
	}
	if err := p.Undeploy(ctx, tenant, req.Name); err != nil {
		return servicesError("ServicesService.undeploy", err)
	}
	return nil
}

func (s *servicesService) Start(ctx context.Context, req *ServiceNameRequest) (*ServiceRecord, error) {
	return s.byName(ctx, req, "start", func(p *serviceplane.Plane) nameVerb { return p.Start })
}

func (s *servicesService) Stop(ctx context.Context, req *ServiceNameRequest) (*ServiceRecord, error) {
	return s.byName(ctx, req, "stop", func(p *serviceplane.Plane) nameVerb { return p.Stop })
}

func (s *servicesService) Resume(ctx context.Context, req *ServiceNameRequest) (*ServiceRecord, error) {
	return s.byName(ctx, req, "resume", func(p *serviceplane.Plane) nameVerb { return p.Resume })
}

func (s *servicesService) Restart(ctx context.Context, req *ServiceNameRequest) (*ServiceRecord, error) {
	return s.byName(ctx, req, "restart", func(p *serviceplane.Plane) nameVerb { return p.Restart })
}

type nameVerb func(ctx context.Context, tenant, name string) (*serviceplane.Service, error)

func (s *servicesService) byName(ctx context.Context, req *ServiceNameRequest, op string, pick func(*serviceplane.Plane) nameVerb) (*ServiceRecord, error) {
	if req == nil {
		return nil, ErrServicesNilRequest
	}
	ctx, p, tenant, err := s.plane(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := pick(p)(ctx, tenant, req.Name)
	if err != nil {
		return nil, servicesError("ServicesService."+op, err)
	}
	return serviceRecord(svc), nil
}

// DeployJob stores the signed job in the caller's tenant.
func (s *servicesService) DeployJob(ctx context.Context, req *DeployJobRequest) (*JobRecord, error) {
	if req == nil || req.Job == nil {
		return nil, ErrServicesNilRequest
	}
	ctx, p, tenant, err := s.plane(ctx)
	if err != nil {
		return nil, err
	}
	// The plane checks the caller's tenant against the verified payload.
	job, err := p.DeployJob(ctx, tenant, req.Job)
	if err != nil {
		return nil, jobsError("ServicesService.deploy_job", err)
	}
	return jobRecord(job), nil
}

// UndeployJob removes the caller tenant's job and revokes its grants.
func (s *servicesService) UndeployJob(ctx context.Context, req *ServiceNameRequest) error {
	if req == nil {
		return ErrServicesNilRequest
	}
	ctx, p, tenant, err := s.plane(ctx)
	if err != nil {
		return err
	}
	if err := p.UndeployJob(ctx, tenant, req.Name); err != nil {
		return jobsError("ServicesService.undeploy_job", err)
	}
	return nil
}

// GetJob answers one of the caller tenant's jobs.
func (s *servicesService) GetJob(ctx context.Context, req *ServiceNameRequest) (*JobRecord, error) {
	if req == nil {
		return nil, ErrServicesNilRequest
	}
	ctx, p, tenant, err := s.plane(ctx)
	if err != nil {
		return nil, err
	}
	job, err := p.GetJob(ctx, tenant, req.Name)
	if err != nil {
		return nil, jobsError("ServicesService.get_job", err)
	}
	return jobRecord(job), nil
}

// ListJobs answers the caller tenant's jobs, an empty list when it has none.
func (s *servicesService) ListJobs(ctx context.Context) ([]*JobRecord, error) {
	ctx, p, tenant, err := s.plane(ctx)
	if err != nil {
		return nil, err
	}
	jobs, err := p.ListJobs(ctx, tenant)
	if err != nil {
		return nil, jobsError("ServicesService.list_jobs", err)
	}
	recs := make([]*JobRecord, 0, len(jobs))
	for _, job := range jobs {
		recs = append(recs, jobRecord(job))
	}
	return recs, nil
}

func jobRecord(job *serviceplane.Job) *JobRecord {
	m := job.Manifest
	rec := &JobRecord{
		Tenant:       job.Tenant,
		Name:         job.Name,
		Generation:   job.Generation,
		Runs:         job.Runs,
		SchedulerJob: job.SchedulerJob,
		CreatedAt:    job.CreatedAt,
		UpdatedAt:    job.UpdatedAt,
		KeyID:        job.Signed.KeyID,
		Manifest:     &m,
	}
	if len(job.Grants) > 0 {
		rec.Grants = make(map[string]string, len(job.Grants))
		for k, v := range job.Grants {
			rec.Grants[string(k)] = v
		}
	}
	return rec
}

func serviceRecord(svc *serviceplane.Service) *ServiceRecord {
	if svc == nil {
		return nil
	}
	m := svc.Manifest
	rec := &ServiceRecord{
		Tenant:    svc.Tenant,
		Name:      svc.Name,
		State:     string(svc.State),
		Verb:      string(svc.Verb),
		Revision:  svc.Revision,
		Restarts:  svc.Restarts,
		Reason:    svc.Reason,
		UpdatedAt: svc.UpdatedAt,
		KeyID:     svc.KeyID(),
		Manifest:  &m,
	}
	if svc.Writer != (writerclass.Record{}) {
		w := svc.Writer
		rec.Writer = &w
	}
	if len(svc.Grants) > 0 {
		rec.Grants = make(map[string]string, len(svc.Grants))
		for k, v := range svc.Grants {
			rec.Grants[string(k)] = v
		}
	}
	return rec
}

// servicesErrorCode maps the service plane's sentinels onto the status code
// every transport answers.
func servicesErrorCode(err error) errors.ErrorCode {
	switch {
	case stderrors.Is(err, serviceplane.ErrInvalidManifest):
		return errors.ErrInvalidInput
	case stderrors.Is(err, serviceplane.ErrSandboxProvider):
		return errors.ErrPreconditionFailed
	case stderrors.Is(err, serviceplane.ErrSignature), stderrors.Is(err, serviceplane.ErrTenant):
		return errors.ErrForbidden
	case stderrors.Is(err, serviceplane.ErrNotFound):
		return errors.ErrNotFound
	case stderrors.Is(err, serviceplane.ErrExists):
		return errors.ErrAlreadyExists
	case stderrors.Is(err, serviceplane.ErrConflict):
		return errors.ErrConflict
	case stderrors.Is(err, serviceplane.ErrTransition):
		return errors.ErrPreconditionFailed
	case stderrors.Is(err, serviceplane.ErrConfig):
		return errors.ErrPreconditionFailed
	default:
		// ErrGrant, ErrPlacement, ErrLaunch and ErrStore: a dependency of
		// the plane failed.
		return errors.ErrUnavailable
	}
}

// jobsError codes a job verb's failure by the plane's sentinels alone. The
// plane's job error is no ServiceError, so servicesError would answer the
// code of whatever dependency failed under it.
func jobsError(op string, err error) error {
	var refused *writerclass.RefusedError
	if stderrors.As(err, &refused) {
		return api.NewWriterClassRefusedError(op, refused)
	}
	return &errors.QBError{Code: servicesErrorCode(err), Op: op, Err: err}
}

// servicesError codes a plane failure. A failure that is already coded and
// did not come from the plane (a resolver's typed error) keeps its code.
func servicesError(op string, err error) error {
	// A write the service's writer class refuses is the typed refusal on
	// every transport, whatever sentinel the plane classified it under.
	var refused *writerclass.RefusedError
	if stderrors.As(err, &refused) {
		return api.NewWriterClassRefusedError(op, refused)
	}
	var plane *serviceplane.ServiceError
	var qb *errors.QBError
	if !stderrors.As(err, &plane) && stderrors.As(err, &qb) {
		return err
	}
	return &errors.QBError{Code: servicesErrorCode(err), Op: op, Err: err}
}
