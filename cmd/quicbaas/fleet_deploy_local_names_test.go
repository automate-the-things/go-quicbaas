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

package main

import (
	"context"
	"crypto/x509"
	"errors"
	"strings"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/deploy"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// reservedNamesProfile is a fleet-node profile check that refuses a template
// naming one of reserved, as the CA's profile does; it records each template.
type reservedNamesProfile struct {
	reserved []string
	seen     []*x509.Certificate
}

func (p *reservedNamesProfile) ValidateTemplate(template *x509.Certificate) error {
	p.seen = append(p.seen, template)
	for _, name := range append([]string{template.Subject.CommonName}, template.DNSNames...) {
		for _, taken := range p.reserved {
			if strings.EqualFold(name, taken) {
				return &orchestration.FleetNodeNameTakenError{Name: name, Holder: orchestration.FleetNodeNameHolderControlPlane}
			}
		}
	}
	return nil
}

// localNamesDeploy sets up a local deploy on node02.internal whose names are
// checked by profile, with controlPlane as the control plane's names. It
// returns how often the member CAs were read and a deploy service was built.
func localNamesDeploy(t *testing.T, profile xkmssdk.TemplateValidator, controlPlane []string) (*int, *int) {
	t.Helper()
	resetDeployFlags(t)
	withRaftAddress(t, "node02.internal:63000")
	setDeployTenant(t, "acme")
	fleetOutputFmt = "json"

	origProfile, origNames, origTrust := resolveDeployFleetNodeProfile, resolveDeployControlPlaneNames, resolveDeployNodeLinkTrust
	resolveDeployFleetNodeProfile = func() (xkmssdk.TemplateValidator, error) { return profile, nil }
	resolveDeployControlPlaneNames = func() []string { return controlPlane }
	reads := new(int)
	resolveDeployNodeLinkTrust = func(context.Context) ([]byte, error) {
		*reads++
		return []byte("-----BEGIN CERTIFICATE-----\nstub\n-----END CERTIFICATE-----\n"), nil
	}
	built := new(int)
	origFactory := fleetDeployServiceFactory
	fleetDeployServiceFactory = func([]byte) (service.FleetDeployService, error) {
		*built++
		return &stubDeployService{fn: func(context.Context, *deploy.Spec) (*deploy.Result, error) {
			return &deploy.Result{}, nil
		}}, nil
	}
	t.Cleanup(func() {
		resolveDeployFleetNodeProfile, resolveDeployControlPlaneNames, resolveDeployNodeLinkTrust = origProfile, origNames, origTrust
		fleetDeployServiceFactory = origFactory
	})
	return reads, built
}

// A local deploy whose node certificate would carry a name the CA's
// fleet-node profile refuses is refused before anything is read, issued or
// written.
func TestFleetDeploy_LocalReservedNameRefused(t *testing.T) {
	profile := &reservedNamesProfile{reserved: []string{"agent-node02.internal"}}
	reads, built := localNamesDeploy(t, profile, nil)
	cmd := underRoot(t, newFleetDeployCommand(), "--local", "--server", "https://c:8443")

	err := runFleetDeploy(cmd, nil)

	var taken *orchestration.FleetNodeNameTakenError
	if !errors.As(err, &taken) || taken.Name != "agent-node02.internal" {
		t.Fatalf("runFleetDeploy = %v, want the control-plane name agent-node02.internal refused", err)
	}
	if len(profile.seen) != 1 {
		t.Fatalf("the fleet-node profile checked %d templates, want 1", len(profile.seen))
	}
	if *reads != 0 || *built != 0 {
		t.Fatalf("a refused local deploy read the member CAs %d times and built %d deploy services, want none", *reads, *built)
	}
}

// The hostname a local deploy shares with the control plane is left out of
// the node certificate, so it does not refuse the deploy.
func TestFleetDeploy_LocalSharedHostnameAllowed(t *testing.T) {
	profile := &reservedNamesProfile{reserved: []string{"node02.internal"}}
	reads, built := localNamesDeploy(t, profile, []string{"node02.internal"})
	cmd := underRoot(t, newFleetDeployCommand(), "--local", "--server", "https://c:8443")

	if err := runFleetDeploy(cmd, nil); err != nil {
		t.Fatalf("runFleetDeploy: %v", err)
	}
	if len(profile.seen) != 1 || profile.seen[0].Subject.CommonName != "agent-node02.internal" {
		t.Fatalf("the fleet-node profile checked %v, want the node identity agent-node02.internal", profile.seen)
	}
	if *reads != 1 || *built != 1 {
		t.Fatalf("member CAs read %d times, deploy services built %d, want 1 and 1", *reads, *built)
	}
}
