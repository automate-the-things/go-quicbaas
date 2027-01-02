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

package services

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// Client is the service plane client: the seven lifecycle verbs over the
// caller tenant's signed services, and the four job verbs over its signed
// jobs, which are named apart from its services. The verbs write as class api:
// a verb on a service another writer class manages fails with
// *errors.WriterClassRefusedError (errors.IsWriterClassRefused).
type Client interface {
	// Deploy verifies a signed manifest, grants the service its identity,
	// certificate, name, RBAC and secrets, and launches it.
	Deploy(ctx context.Context, manifest *SignedManifest) (*Record, error)

	// Redeploy rolls a signed release out through the server's rollout
	// controller: appraisal, A/B slot staging and the rollout leader claim.
	Redeploy(ctx context.Context, release *SignedRelease) (*Record, error)

	// Undeploy halts a settled service and revokes its grants.
	Undeploy(ctx context.Context, name string) error

	// Start starts a stopped service.
	Start(ctx context.Context, name string) (*Record, error)

	// Stop stops a running service.
	Stop(ctx context.Context, name string) (*Record, error)

	// Resume resumes a service whose last verb failed.
	Resume(ctx context.Context, name string) (*Record, error)

	// Restart restarts a running or halted service.
	Restart(ctx context.Context, name string) (*Record, error)

	// DeployJob verifies a signed job, grants its unit its identity,
	// certificate, RBAC and secrets, and files the scheduler job that starts
	// its runs.
	DeployJob(ctx context.Context, job *SignedJob) (*JobRecord, error)

	// UndeployJob deletes a job's scheduler job, revokes its grants and
	// removes it.
	UndeployJob(ctx context.Context, name string) error

	// GetJob answers one of the caller tenant's jobs.
	GetJob(ctx context.Context, name string) (*JobRecord, error)

	// ListJobs answers the caller tenant's jobs in name order.
	ListJobs(ctx context.Context) ([]*JobRecord, error)
}

type client struct{ t transport.Transport }

// NewClient creates a service plane client over a transport.
func NewClient(t transport.Transport) Client { return &client{t: t} }

func (c *client) Deploy(ctx context.Context, manifest *SignedManifest) (*Record, error) {
	return c.manifest(ctx, "Deploy", manifest)
}

func (c *client) Redeploy(ctx context.Context, release *SignedRelease) (*Record, error) {
	const op = "services.Redeploy"
	if release == nil || len(release.Payload) == 0 || len(release.Signature) == 0 || release.KeyID == "" {
		return nil, errors.NewInvalidInput(op, "a signed release (payload, key_id, signature) is required")
	}
	return reply[*Record](op)(c.t.Request(ctx, ServiceName, "Redeploy", &RedeployRequest{Release: release}))
}

func (c *client) Undeploy(ctx context.Context, name string) error {
	if name == "" {
		return errors.NewInvalidInput("services.Undeploy", "name is required")
	}
	_, err := c.t.Request(ctx, ServiceName, "Undeploy", &NameRequest{Name: name})
	return errors.AsWriterClassRefused(err)
}

func (c *client) Start(ctx context.Context, name string) (*Record, error) {
	return c.named(ctx, "Start", name)
}

func (c *client) Stop(ctx context.Context, name string) (*Record, error) {
	return c.named(ctx, "Stop", name)
}

func (c *client) Resume(ctx context.Context, name string) (*Record, error) {
	return c.named(ctx, "Resume", name)
}

func (c *client) Restart(ctx context.Context, name string) (*Record, error) {
	return c.named(ctx, "Restart", name)
}

func (c *client) manifest(ctx context.Context, method string, manifest *SignedManifest) (*Record, error) {
	op := "services." + method
	if manifest == nil || len(manifest.Payload) == 0 || len(manifest.Signature) == 0 || manifest.KeyID == "" {
		return nil, errors.NewInvalidInput(op, "a signed manifest (payload, key_id, signature) is required")
	}
	return reply[*Record](op)(c.t.Request(ctx, ServiceName, method, &DeployRequest{Manifest: manifest}))
}

func (c *client) named(ctx context.Context, method, name string) (*Record, error) {
	op := "services." + method
	if name == "" {
		return nil, errors.NewInvalidInput(op, "name is required")
	}
	return reply[*Record](op)(c.t.Request(ctx, ServiceName, method, &NameRequest{Name: name}))
}

func (c *client) DeployJob(ctx context.Context, job *SignedJob) (*JobRecord, error) {
	const op = "services.DeployJob"
	if job == nil || len(job.Payload) == 0 || len(job.Signature) == 0 || job.KeyID == "" {
		return nil, errors.NewInvalidInput(op, "a signed job (payload, key_id, signature) is required")
	}
	return reply[*JobRecord](op)(c.t.Request(ctx, ServiceName, "DeployJob", &DeployJobRequest{Job: job}))
}

func (c *client) UndeployJob(ctx context.Context, name string) error {
	if name == "" {
		return errors.NewInvalidInput("services.UndeployJob", "name is required")
	}
	_, err := c.t.Request(ctx, ServiceName, "UndeployJob", &NameRequest{Name: name})
	return errors.AsWriterClassRefused(err)
}

func (c *client) GetJob(ctx context.Context, name string) (*JobRecord, error) {
	const op = "services.GetJob"
	if name == "" {
		return nil, errors.NewInvalidInput(op, "name is required")
	}
	return reply[*JobRecord](op)(c.t.Request(ctx, ServiceName, "GetJob", &NameRequest{Name: name}))
}

func (c *client) ListJobs(ctx context.Context) ([]*JobRecord, error) {
	return reply[[]*JobRecord]("services.ListJobs")(c.t.Request(ctx, ServiceName, "ListJobs", nil))
}

// reply types a transport's answer to op.
func reply[T any](op string) func(interface{}, error) (T, error) {
	return func(resp interface{}, err error) (T, error) {
		var none T
		if err != nil {
			// A write the service's writer class refuses is a conflict on
			// every transport; the client answers it typed.
			return none, errors.AsWriterClassRefused(err)
		}
		out, ok := resp.(T)
		if !ok {
			return none, errors.NewInternal(op, "invalid response type")
		}
		return out, nil
	}
}
