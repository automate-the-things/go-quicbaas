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
	"encoding/json"
	"time"
)

// ServiceName is the service identifier every transport routes service
// plane requests through.
const ServiceName = "quicbaas.Services"

// SignedManifest is a service manifest and the signature over it. Payload is
// the manifest's JSON encoding exactly as signed; the server verifies the
// signature against KeyID in its keyring before it reads the payload.
type SignedManifest struct {
	// Payload is the signed manifest JSON.
	Payload []byte `json:"payload"`

	// KeyID names the signing key in the server's keyring.
	KeyID string `json:"key_id"`

	// Signature is the signature over Payload.
	Signature []byte `json:"signature"`
}

// DeployRequest carries the signed manifest of a deploy.
type DeployRequest struct {
	// Manifest is the signed manifest.
	Manifest *SignedManifest `json:"manifest"`
}

// SignedRelease is a service release as signed: the payload exactly as the
// signature covers it.
type SignedRelease struct {
	// Payload is the signed release JSON.
	Payload []byte `json:"payload"`

	// KeyID names the signing key in the server's keyring.
	KeyID string `json:"key_id"`

	// Signature is the signature over Payload.
	Signature []byte `json:"signature"`
}

// RedeployRequest carries the signed release a redeploy rolls out.
type RedeployRequest struct {
	// Release is the signed release.
	Release *SignedRelease `json:"release"`
}

// SignedJob is a job manifest as signed: the payload exactly as the signature
// covers it.
type SignedJob struct {
	// Payload is the signed job manifest JSON.
	Payload []byte `json:"payload"`

	// KeyID names the signing key in the server's keyring.
	KeyID string `json:"key_id"`

	// Signature is the signature over Payload.
	Signature []byte `json:"signature"`
}

// DeployJobRequest carries the signed job of a job deploy.
type DeployJobRequest struct {
	// Job is the signed job.
	Job *SignedJob `json:"job"`
}

// NameRequest addresses one of the caller tenant's services, or one of its
// jobs on the job verbs.
type NameRequest struct {
	// Name is the service or job name.
	Name string `json:"name"`
}

// Record is a service as the plane holds it.
type Record struct {
	// Tenant owns the service.
	Tenant string `json:"tenant"`

	// Name is the service name, unique within its tenant.
	Name string `json:"name"`

	// State is the lifecycle state: deploying, running, stopped, halted or
	// undeploying.
	State string `json:"state"`

	// Verb is the verb that moved the service last.
	Verb string `json:"verb,omitempty"`

	// Revision counts the manifests the service has run; a redeploy adds one.
	Revision int64 `json:"revision"`

	// Restarts counts restarts.
	Restarts int64 `json:"restarts"`

	// Grants maps each grant kind (identity, certificate, name, rbac,
	// secrets) to the reference the grant returned.
	Grants map[string]string `json:"grants,omitempty"`

	// Reason says why the last verb failed, when it did.
	Reason string `json:"reason,omitempty"`

	// UpdatedAt is the time of the last change.
	UpdatedAt time.Time `json:"updated_at"`

	// KeyID names the key that signed the running manifest.
	KeyID string `json:"key_id"`

	// Manifest is the verified manifest, as JSON.
	Manifest json.RawMessage `json:"manifest,omitempty"`

	// Writer is the service's writer-class record: the class that manages
	// it (api for a service the verbs deployed) and, for class controller,
	// its owner. A write from another class is refused with
	// *errors.WriterClassRefusedError.
	Writer *WriterRecord `json:"writer,omitempty"`
}

// JobRecord is a deployed job as the plane holds it.
type JobRecord struct {
	// Tenant owns the job.
	Tenant string `json:"tenant"`

	// Name is the job name, unique among its tenant's jobs.
	Name string `json:"name"`

	// Generation names the deployment; a job deployed again gets another.
	Generation string `json:"generation"`

	// Runs counts the runs started under the generation.
	Runs int64 `json:"runs"`

	// Grants maps each grant kind (identity, certificate, rbac, secrets) to
	// the reference the grant returned.
	Grants map[string]string `json:"grants,omitempty"`

	// SchedulerJob is the ID of the scheduler job that starts the runs.
	SchedulerJob uint64 `json:"scheduler_job,omitempty"`

	// CreatedAt is the time of the deploy.
	CreatedAt time.Time `json:"created_at"`

	// UpdatedAt is the time of the last change.
	UpdatedAt time.Time `json:"updated_at"`

	// KeyID names the key that signed the job manifest.
	KeyID string `json:"key_id"`

	// Manifest is the verified job manifest, as JSON.
	Manifest json.RawMessage `json:"manifest,omitempty"`
}

// WriterRecord is the writer-class record stored with an object.
type WriterRecord struct {
	// Class is seed, api, descriptor or controller.
	Class string `json:"class"`

	// Owner names the object that owns this one, for class controller.
	Owner *WriterOwner `json:"owner,omitempty"`
}

// WriterOwner names the owner of an object a controller created.
type WriterOwner struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}
