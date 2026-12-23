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

package server

import (
	"crypto/x509"
	"encoding/asn1"
	"net"
	"strconv"
	"strings"
	"sync"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// ceremonyProfileSpec describes a certificate profile the qrdb ceremony
// service invokes by name when signing officer / custodian CSRs. The set is
// derived from go-qrdb/pkg/ceremony/types.go (roleProfileMap) plus the
// literal "custodian" profile referenced by the M-of-N ceremony — the same
// canonical list xkmsd's init registers (cmd/xkmsd/init_ceremony.go).
type ceremonyProfileSpec struct {
	name         string
	keyUsage     x509.KeyUsage
	extKeyUsage  []x509.ExtKeyUsage
	validityDays int
}

// ceremonyProfileSpecs is the canonical role-profile list.
var ceremonyProfileSpecs = []ceremonyProfileSpec{
	{
		name:         "custodian",
		keyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		extKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		validityDays: 365,
	},
	{
		name:         "security-officer",
		keyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		extKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		validityDays: 365,
	},
	{
		name:         "administrator",
		keyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		extKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		validityDays: 365,
	},
	{
		name:         "operator",
		keyUsage:     x509.KeyUsageDigitalSignature,
		extKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		validityDays: 180,
	},
	{
		name:         "user",
		keyUsage:     x509.KeyUsageDigitalSignature,
		extKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		validityDays: 90,
	},
	{
		name:         "auditor",
		keyUsage:     x509.KeyUsageDigitalSignature,
		extKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		validityDays: 180,
	},
}

// fleetNodeProfileSpec is the profile a fleet node certificate requested by
// name (service.FleetNodeCertProfile) is signed under: clientAuth, as the
// node presents it when it enrols, and serverAuth, as it presents it when
// the control plane dials its node link.
var fleetNodeProfileSpec = ceremonyProfileSpec{
	name:         service.FleetNodeCertProfile,
	keyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
	extKeyUsage:  service.FleetNodeCertExtKeyUsages(),
	validityDays: service.DefaultFleetNodeCertValidityDays,
}

// ceremonyProfileMu serializes profile registration across concurrent
// ceremony CA adapter constructions.
var ceremonyProfileMu sync.Mutex

// profileRegistryProvider is the narrow slice of the concrete xkms CA that
// exposes its profile registry. The TrustedCA interface itself does not
// carry it; the concrete *ca.CA does.
type profileRegistryProvider interface {
	Profiles() xkmssdk.ProfileRegistry
}

// registerCeremonyProfiles installs the qrdb ceremony role profiles onto the
// server's xkms CA profile registry so ceremony CSR signing (officer
// registration, sign-csr) resolves its named profiles instead of failing
// with the CA's typed profile-not-found error. Register replaces on
// duplicate names, so repeated calls are idempotent. A CA implementation
// that exposes no profile registry is left untouched — its own typed
// profile-not-found error surfaces if a ceremony profile is ever needed.
func (s *Server) registerCeremonyProfiles() error {
	if s == nil {
		return nil
	}
	ca := s.clientCASnapshot().ca
	if ca == nil {
		return nil
	}
	provider, ok := ca.(profileRegistryProvider)
	if !ok {
		return nil
	}
	registry := provider.Profiles()
	if registry == nil {
		return nil
	}
	return registerProfileSpecs(registry, "register ceremony profile ", ceremonyProfileSpecs)
}

// registerFleetNodeProfile installs the fleet node profile
// (service.FleetNodeCertProfile) onto the CA's profile registry, so a node
// certificate requested by name through the CA service carries both the
// clientAuth and the serverAuth usage and never a name the control plane's
// own certificate carries. Called when the CA is adopted. A CA that exposes no
// profile registry is left untouched.
func (s *Server) registerFleetNodeProfile() error {
	if s == nil {
		return nil
	}
	ca := s.clientCASnapshot().ca
	if ca == nil {
		return nil
	}
	provider, ok := ca.(profileRegistryProvider)
	if !ok {
		return nil
	}
	registry := provider.Profiles()
	if registry == nil {
		return nil
	}
	spec := fleetNodeProfileSpec
	ceremonyProfileMu.Lock()
	defer ceremonyProfileMu.Unlock()
	profile := &fleetNodeProfile{
		ProfileProvider: xkmssdk.NewProfileBuilder(spec.name).
			WithKeyUsage(spec.keyUsage).
			WithExtKeyUsage(spec.extKeyUsage...).
			WithDefaultValidity(spec.validityDays).
			Build(),
		reserved: s.controlPlaneCertNames,
	}
	if err := registry.Register(spec.name, profile); err != nil {
		return &CeremonyWiringError{Stage: "register fleet node profile " + spec.name, Cause: err}
	}
	return nil
}

// fleetNodeProfile is the fleet-node certificate profile. Before the CA signs
// a template under it, ValidateTemplate refuses a template that names the
// control plane: its common name, DNS names and IP addresses, including those
// in a pre-encoded subject alternative name extension, are checked against the
// names on the certificate the control plane serves. reserved reads those names
// from the server's own TLS configuration; a lookup failure refuses.
type fleetNodeProfile struct {
	xkmssdk.ProfileProvider
	reserved func() ([]string, error)
}

// ValidateTemplate refuses a template carrying a wildcard name or a
// control-plane name.
func (p *fleetNodeProfile) ValidateTemplate(template *x509.Certificate) error {
	if template == nil {
		return &orchestration.FleetNodeNameTakenError{Holder: orchestration.FleetNodeNameHolderControlPlane}
	}
	names, err := fleetNodeTemplateNames(template)
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.Contains(name, "*") {
			return &fleetNodeWildcardNameError{Name: name}
		}
	}
	reserved, err := p.reserved()
	if err != nil {
		return err
	}
	if len(reserved) == 0 {
		return nil
	}
	taken := make(map[string]struct{}, len(reserved))
	for _, name := range reserved {
		if key := fleetNodeNameKey(name); key != "" {
			taken[key] = struct{}{}
		}
	}
	for _, name := range names {
		if _, hit := taken[fleetNodeNameKey(name)]; hit {
			return &orchestration.FleetNodeNameTakenError{Name: name, Holder: orchestration.FleetNodeNameHolderControlPlane}
		}
	}
	return nil
}

// fleetNodeWildcardNameError refuses a fleet node certificate template that
// names a wildcard: a node certificate answers for exactly the names it holds.
type fleetNodeWildcardNameError struct {
	Name string
}

// Error implements the error interface.
func (e *fleetNodeWildcardNameError) Error() string {
	return "fleet node profile: a fleet node certificate carries no wildcard name: " + strconv.Quote(e.Name)
}

// fleetNodeNameKey is the comparison form of a certificate name.
func fleetNodeNameKey(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// fleetNodeTemplateNames returns the common name, DNS names and IP addresses a
// template carries, including those in a subject alternative name extension
// supplied among its extra extensions.
func fleetNodeTemplateNames(template *x509.Certificate) ([]string, error) {
	names := service.CertificateNames(template)
	for _, ext := range template.ExtraExtensions {
		if !ext.Id.Equal(oidSubjectAltName) {
			continue
		}
		extra, err := subjectAltNameExtensionNames(ext.Value)
		if err != nil {
			return nil, &ServerCauseError{Message: "parse the subject alternative names of a fleet node certificate", Cause: err}
		}
		names = append(names, extra...)
	}
	return names, nil
}

// oidSubjectAltName identifies the subject alternative name extension.
var oidSubjectAltName = asn1.ObjectIdentifier{2, 5, 29, 17}

// subjectAltNameExtensionNames returns the DNS names and IP addresses in an
// encoded subject alternative name extension value.
func subjectAltNameExtensionNames(value []byte) ([]string, error) {
	var seq asn1.RawValue
	rest, err := asn1.Unmarshal(value, &seq)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 || seq.Class != asn1.ClassUniversal || seq.Tag != asn1.TagSequence || !seq.IsCompound {
		return nil, asn1.StructuralError{Msg: "subject alternative names are not a sequence"}
	}
	var names []string
	body := seq.Bytes
	for len(body) > 0 {
		var gn asn1.RawValue
		body, err = asn1.Unmarshal(body, &gn)
		if err != nil {
			return nil, err
		}
		if gn.Class != asn1.ClassContextSpecific {
			continue
		}
		switch gn.Tag {
		case 2: // dNSName
			names = append(names, string(gn.Bytes))
		case 7: // iPAddress
			if len(gn.Bytes) == net.IPv4len || len(gn.Bytes) == net.IPv6len {
				names = append(names, net.IP(gn.Bytes).String())
			}
		}
	}
	return names, nil
}

// registerProfileSpecs registers every spec on registry; Register replaces
// on duplicate names, so it is idempotent.
func registerProfileSpecs(registry xkmssdk.ProfileRegistry, stage string, specs []ceremonyProfileSpec) error {
	ceremonyProfileMu.Lock()
	defer ceremonyProfileMu.Unlock()
	for _, spec := range specs {
		profile := xkmssdk.NewProfileBuilder(spec.name).
			WithKeyUsage(spec.keyUsage).
			WithExtKeyUsage(spec.extKeyUsage...).
			WithDefaultValidity(spec.validityDays).
			Build()
		if err := registry.Register(spec.name, profile); err != nil {
			return &CeremonyWiringError{Stage: stage + spec.name, Cause: err}
		}
	}
	return nil
}
