// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package orchestration

import (
	"bytes"
	"context"
	"encoding/json"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// fleetNodeCertKeyspace holds the fleet node certificates the control plane's
// CA signed: orch/agentcert/{tenantID}/{SPKI thumbprint}.
const fleetNodeCertKeyspace = "orch/agentcert/"

// FleetNodeCertRecord is the record the control plane writes when its CA signs
// a fleet node certificate. The CA no longer keeps a role mark on the
// certificate (it stamps the tenant as the only subject OU), so fleet
// enrolment and heartbeat recovery accept a certificate only when its SPKI
// thumbprint has a record here, in the certificate's own tenant.
type FleetNodeCertRecord struct {
	TenantID   string   `json:"tenant_id"`
	Thumbprint string   `json:"thumbprint"`
	CommonName string   `json:"common_name"`
	DNSNames   []string `json:"dns_names,omitempty"`
	// NotAfter and IssuedAt are Unix nanoseconds.
	NotAfter int64 `json:"not_after"`
	IssuedAt int64 `json:"issued_at"`
	// IssuedBy is the principal that called the CA's sign.
	IssuedBy string `json:"issued_by,omitempty"`
}

// FleetNodeCertRegistry records and looks up the fleet node certificates the
// control plane's CA signed. The fleet registry implements it.
type FleetNodeCertRegistry interface {
	// RecordFleetNodeCert stores rec. Recording the same content again is a
	// no-op; a different record under the same tenant and thumbprint is refused.
	RecordFleetNodeCert(ctx context.Context, rec *FleetNodeCertRecord) error
	// LookupFleetNodeCert returns the record for thumbprint in tenantID, and
	// whether one exists.
	LookupFleetNodeCert(ctx context.Context, tenantID, thumbprint string) (*FleetNodeCertRecord, bool, error)
}

var _ FleetNodeCertRegistry = (*fleetRegistry)(nil)

// fleetNodeCertKey addresses one certificate record; both segments are
// validated like a fleet node key.
func fleetNodeCertKey(tenantID, thumbprint string) (string, error) {
	key, err := entityKey(fleetNodeCertKeyspace, tenantID, "thumbprint", thumbprint)
	if err != nil {
		return "", &FleetNodeKeyError{Cause: err}
	}
	return key, nil
}

// RecordFleetNodeCert implements FleetNodeCertRegistry.
func (r *fleetRegistry) RecordFleetNodeCert(ctx context.Context, rec *FleetNodeCertRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.checkStore(); err != nil {
		return err
	}
	if rec == nil {
		return &FleetRegistryError{Sentinel: ErrFleetRegistryInvalidInput, Message: "fleet node certificate record must not be nil"}
	}
	key, err := fleetNodeCertKey(rec.TenantID, rec.Thumbprint)
	if err != nil {
		return err
	}
	if r.creator == nil {
		return &FleetRegistryError{
			Sentinel: ErrFleetRegistryRequired,
			Message:  "recording a fleet node certificate needs a store that can decide a create; this one cannot guard one",
		}
	}
	ctx = fleetTenantContext(ctx, rec.TenantID)
	data, err := json.Marshal(rec)
	if err != nil {
		return &FleetRegistryError{Sentinel: ErrFleetRegistryMarshal, Message: "failed to marshal fleet node certificate record: " + err.Error()}
	}

	unlock := r.locks.lock(key)
	defer unlock()

	created, err := r.creator.PutIfAbsent(ctx, key, data)
	if err != nil {
		return err
	}
	if created {
		return nil
	}
	existing, err := r.kv.Get(ctx, key)
	if err != nil {
		return err
	}
	if bytes.Equal(existing, data) {
		return nil
	}
	return &FleetRegistryError{
		Sentinel: ErrFleetRegistryInvalidInput,
		Message:  "a different fleet node certificate record already exists for this thumbprint",
	}
}

// LookupFleetNodeCert implements FleetNodeCertRegistry.
func (r *fleetRegistry) LookupFleetNodeCert(ctx context.Context, tenantID, thumbprint string) (*FleetNodeCertRecord, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if err := r.checkStore(); err != nil {
		return nil, false, err
	}
	key, err := fleetNodeCertKey(tenantID, thumbprint)
	if err != nil {
		return nil, false, err
	}
	ctx = fleetTenantContext(ctx, tenantID)
	data, err := r.kv.Get(ctx, key)
	if err != nil {
		if qerrors.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if data == nil {
		return nil, false, nil
	}
	rec := &FleetNodeCertRecord{}
	if err := json.Unmarshal(data, rec); err != nil {
		return nil, false, &FleetRegistryError{Sentinel: ErrFleetRegistryMarshal, Message: "failed to unmarshal fleet node certificate record: " + err.Error()}
	}
	// The key scopes the read to the tenant; a record naming another owner or
	// thumbprint was written out of band and is not this certificate's.
	if rec.TenantID != tenantID || rec.Thumbprint != thumbprint {
		return nil, false, nil
	}
	return rec, true, nil
}
