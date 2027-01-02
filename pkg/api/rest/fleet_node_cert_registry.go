//go:build rest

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

package rest

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// fleetNodeCertRegistry is a fleet registrar that records the fleet node
// certificates the control plane's CA signs and looks them up when a node
// enrols or recovers (pkg/server fleetRegistrarAdapter). The CA stamps the
// tenant as a certificate's only OU and keeps no role mark, so this record is
// what makes a certificate a fleet node's.
type fleetNodeCertRegistry interface {
	RecordFleetNodeCert(ctx context.Context, tenantID string, cert *x509.Certificate) error
	FleetNodeCertRecorded(ctx context.Context, tenantID string, cert *x509.Certificate) (bool, error)
}

// errNoFleetNodeCertRegistry reports that no fleet registry able to record a
// fleet node certificate is wired.
var errNoFleetNodeCertRegistry = errors.New("fleet node certificate: no fleet registry records node certificates")

// recordFleetNodeCert is the CA sign path's fleet node recorder
// (xkmsca.WithFleetNodeCertRecorder). The registrar is read on every call, so
// the order in which the CA and the registrar are wired does not matter.
func (s *Server) recordFleetNodeCert(ctx context.Context, tenantID string, cert *x509.Certificate) error {
	s.mu.RLock()
	registrar := s.fleetRegistrar
	s.mu.RUnlock()
	reg, ok := registrar.(fleetNodeCertRegistry)
	if !ok || reg == nil {
		return errNoFleetNodeCertRegistry
	}
	return reg.RecordFleetNodeCert(ctx, tenantID, cert)
}

// checkFleetNodeCertRecorded refuses, with errInvalidPeerOU, a peer
// certificate the control plane's CA did not record as a fleet node of
// tenantID, and a registrar that records none (fail closed). Any other error
// is a lookup that could not be made.
func checkFleetNodeCertRecorded(ctx context.Context, registrar interface{}, tenantID string, peer *x509.Certificate) error {
	reg, ok := registrar.(fleetNodeCertRegistry)
	if !ok || reg == nil {
		return errInvalidPeerOU
	}
	found, err := reg.FleetNodeCertRecorded(ctx, tenantID, peer)
	if err != nil {
		return fmt.Errorf("fleet node certificate lookup: %w", err)
	}
	if !found {
		return errInvalidPeerOU
	}
	return nil
}

// namesServicePrincipal reports whether cert's workload SPIFFE ID is of kind
// svc, the kind the fleet node issuer requests.
func namesServicePrincipal(cert *x509.Certificate) bool {
	id, err := qrdbsdk.WorkloadFromCert(cert)
	return err == nil && id.Kind == qrdbsdk.SpiffeKindService
}
