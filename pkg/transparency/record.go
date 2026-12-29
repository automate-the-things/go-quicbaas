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

package transparency

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// ErrRecord marks a record that is refused before any log sees it.
var ErrRecord = errors.New("transparency: record refused")

// Record is the record of one event. An entry can never be removed, so a
// record names things and holds no content: names, versions, digests, the
// signing key's identifier and the decision, and never an environment
// value, a policy's body or a secret's reference. The records are the types
// of this package and no others.
type Record interface {
	// Event answers the event the record is of.
	Event() Event
	// validate answers why the record is refused, or nil.
	validate() error
}

// Kind says what was admitted or deployed.
type Kind string

const (
	// KindManifest is a signed service manifest.
	KindManifest Kind = "manifest"
	// KindRelease is a signed release.
	KindRelease Kind = "release"
	// KindJob is a signed job.
	KindJob Kind = "job"
)

// Decision is what an admission answered.
type Decision string

const (
	// DecisionAdmitted is an admission that was granted.
	DecisionAdmitted Decision = "admitted"
	// DecisionRefused is an admission that was refused.
	DecisionRefused Decision = "refused"
)

// Admission records that a signed manifest, release or job was admitted or
// refused.
type Admission struct {
	Kind Kind `json:"kind"`
	// Service names the service, or the job.
	Service string `json:"service"`
	// Version is a release's version; a manifest and a job have none.
	Version string `json:"version,omitempty"`
	// Digest is the digest of the signed payload.
	Digest   string   `json:"digest"`
	KeyID    string   `json:"key_id"`
	Decision Decision `json:"decision"`
	// Reason is the code of a refusal: 1 to 64 lower-case letters, digits
	// and hyphens. It is never an error's text, which can quote what it
	// refuses.
	Reason string `json:"reason,omitempty"`
}

// Deployment records what a service is moving to.
type Deployment struct {
	Kind Kind `json:"kind"`
	// Service names the service, or the job.
	Service string `json:"service"`
	// Generation is the deployment generation of the service.
	Generation string `json:"generation,omitempty"`
	// Epoch, From and To are the claim of a rollout and the slots it moves
	// between; a deployment that is no rollout has none.
	Epoch   uint64 `json:"epoch,omitempty"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Version string `json:"version,omitempty"`
	// Digest is the digest of the signed payload.
	Digest string `json:"digest,omitempty"`
	// Image is the image digest of the unit's first main container.
	Image string `json:"image"`
	KeyID string `json:"key_id,omitempty"`
}

// SlotSwitch records a service's name moving to the slot To.
type SlotSwitch struct {
	Service    string `json:"service"`
	Generation string `json:"generation,omitempty"`
	Epoch      uint64 `json:"epoch"`
	// From is empty when the name leaves the instance first deployed.
	From    string `json:"from,omitempty"`
	To      string `json:"to"`
	Version string `json:"version"`
	// Image is the image digest of the unit's first main container.
	Image string `json:"image"`
	KeyID string `json:"key_id,omitempty"`
}

// PolicyChange records a policy document written at a version.
type PolicyChange struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Version uint64 `json:"version"`
	// Digest is the digest of the signed document.
	Digest string `json:"digest"`
	KeyID  string `json:"key_id"`
}

// ClusterManifest records a tenant's signed release list replaced.
type ClusterManifest struct {
	Cluster string `json:"cluster,omitempty"`
	Version uint64 `json:"version"`
	// Digest is the digest of the signed list.
	Digest string `json:"digest"`
	KeyID  string `json:"key_id,omitempty"`
}

// Event answers EventAdmission.
func (Admission) Event() Event { return EventAdmission }

// Event answers EventDeployment.
func (Deployment) Event() Event { return EventDeployment }

// Event answers EventSlotSwitch.
func (SlotSwitch) Event() Event { return EventSlotSwitch }

// Event answers EventPolicyChange.
func (PolicyChange) Event() Event { return EventPolicyChange }

// Event answers EventClusterManifest.
func (ClusterManifest) Event() Event { return EventClusterManifest }

// entry is the JSON of a record in its tenant's log. The order of its
// fields and of the records' is part of the format.
type entry struct {
	Event  Event  `json:"event"`
	Tenant string `json:"tenant"`
	Record Record `json:"record"`
}

// Encode answers the JSON bytes of tenant's record of event and their
// digest, "sha256:" and 64 hexadecimal digits: the same record always has
// the same bytes. It refuses, with ErrRecord, a record of another event and
// one that lacks a required name or holds text where a digest or a code
// belongs.
func Encode(tenant string, event Event, record Record) (data []byte, digest string, err error) {
	if record == nil {
		return nil, "", fmt.Errorf("%w: %s: no record", ErrRecord, event)
	}
	if got := record.Event(); got != event {
		return nil, "", fmt.Errorf("%w: a record of %s is not one of %q", ErrRecord, got, event)
	}
	if tenant == "" {
		return nil, "", fmt.Errorf("%w: %s: tenant is required", ErrRecord, event)
	}
	if err := record.validate(); err != nil {
		return nil, "", fmt.Errorf("%w: %s: %w", ErrRecord, event, err)
	}
	data, err = json.Marshal(entry{Event: event, Tenant: tenant, Record: record})
	if err != nil {
		return nil, "", fmt.Errorf("%w: %s: %w", ErrRecord, event, err)
	}
	return data, DigestOf(data), nil
}

// DigestOf answers the digest of data in the form the records hold.
func DigestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (r Admission) validate() error {
	if err := errors.Join(r.Kind.validate(), required("service", r.Service), checkDigest("digest", r.Digest), required("key_id", r.KeyID)); err != nil {
		return err
	}
	switch r.Decision {
	case DecisionAdmitted:
		if r.Reason != "" {
			return errors.New("an admission that was granted has no reason")
		}
	case DecisionRefused:
		if !reasonCode.MatchString(r.Reason) {
			return errors.New("reason is not a code of 1 to 64 lower-case letters, digits and hyphens")
		}
	default:
		return errors.New("decision is neither admitted nor refused")
	}
	return nil
}

func (r Deployment) validate() error {
	err := errors.Join(r.Kind.validate(), required("service", r.Service), checkDigest("image", r.Image))
	if r.Digest != "" {
		err = errors.Join(err, checkDigest("digest", r.Digest))
	}
	return err
}

func (r SlotSwitch) validate() error {
	return errors.Join(required("service", r.Service), required("to", r.To), required("version", r.Version), checkDigest("image", r.Image))
}

func (r PolicyChange) validate() error {
	return errors.Join(required("kind", r.Kind), required("name", r.Name), checkDigest("digest", r.Digest), required("key_id", r.KeyID))
}

func (r ClusterManifest) validate() error {
	if r.Version == 0 {
		return errors.New("version is required")
	}
	return checkDigest("digest", r.Digest)
}

func (k Kind) validate() error {
	switch k {
	case KindManifest, KindRelease, KindJob:
		return nil
	}
	return errors.New("kind is none of manifest, release and job")
}

var (
	reasonCode = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	// digestForm is a digest of any algorithm a manifest's image may have.
	digestForm = regexp.MustCompile(`^(sha256:[0-9a-f]{64}|sha384:[0-9a-f]{96}|sha512:[0-9a-f]{128})$`)
)

func required(field, value string) error {
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	return nil
}

// checkDigest refuses a value that is not a digest, without quoting it.
func checkDigest(field, value string) error {
	if !digestForm.MatchString(value) {
		return fmt.Errorf("%s is not a sha256, sha384 or sha512 digest", field)
	}
	return nil
}
