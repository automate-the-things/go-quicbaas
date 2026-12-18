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

//go:build desktop

package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"slices"
	"strings"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/deploy"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// The embedded server's certificate names reach the deploy factory, which
// reserves them on every node certificate it issues.
func TestEmbeddedControlPlaneNames_ReservedForDeploy(t *testing.T) {
	t.Cleanup(uninstallEmbeddedControlPlaneNames)
	names := []string{"control.example", "localhost"}
	installEmbeddedControlPlaneNames(names)
	names[0] = "changed.example"

	got := resolveDeployControlPlaneNames()
	if want := []string{"control.example", "localhost"}; !slices.Equal(got, want) {
		t.Fatalf("resolveDeployControlPlaneNames = %q, want %q", got, want)
	}
	uninstallEmbeddedControlPlaneNames()
	if got := resolveDeployControlPlaneNames(); got != nil {
		t.Fatalf("after Stop = %q, want none", got)
	}
}

// The embedded server's node-link trust reaches the deploy factory, read at
// deploy time, and is cleared when the server stops.
func TestEmbeddedNodeLinkTrust_ReachesDeploy(t *testing.T) {
	t.Cleanup(uninstallEmbeddedNodeLinkTrust)
	bundle := []byte("member bundle")
	installEmbeddedNodeLinkTrust(func(context.Context) ([]byte, error) { return bundle, nil })

	ctx := context.Background()
	if got, err := resolveDeployNodeLinkTrust(ctx); err != nil || !bytes.Equal(got, bundle) {
		t.Fatalf("resolveDeployNodeLinkTrust = (%q, %v), want %q", got, err, bundle)
	}
	bundle = []byte("refreshed bundle")
	if got, err := resolveDeployNodeLinkTrust(ctx); err != nil || !bytes.Equal(got, bundle) {
		t.Fatalf("resolveDeployNodeLinkTrust after refresh = (%q, %v), want %q", got, err, bundle)
	}
	uninstallEmbeddedNodeLinkTrust()
	var unavailable *deployNodeLinkTrustUnavailableError
	if got, err := resolveDeployNodeLinkTrust(ctx); !errors.As(err, &unavailable) || got != nil {
		t.Fatalf("after Stop = (%q, %v), want the unavailable-source refusal", got, err)
	}
	if _, err := readCompleteNodeLinkTrust(ctx); !errors.As(err, &unavailable) {
		t.Fatalf("readCompleteNodeLinkTrust after Stop = %v, want the unavailable-source refusal", err)
	}
}

// profileCA is an embedded CA whose profile registry is reg.
type profileCA struct {
	xkmssdk.TrustedCA
	reg xkmssdk.ProfileRegistry
}

func (c *profileCA) Profiles() xkmssdk.ProfileRegistry { return c.reg }

// noProfilesCA is an embedded CA without a profile registry.
type noProfilesCA struct{ xkmssdk.TrustedCA }

// oneProfileRegistry holds profile under service.FleetNodeCertProfile, or
// no profile when profile is nil.
type oneProfileRegistry struct {
	xkmssdk.ProfileRegistry
	profile xkmssdk.ProfileProvider
}

func (r *oneProfileRegistry) Get(name string) (xkmssdk.ProfileProvider, error) {
	if r.profile == nil || name != service.FleetNodeCertProfile {
		return nil, errors.New("profile not found: " + name)
	}
	return r.profile, nil
}

// uncheckedProfile is a fleet-node profile without a template check.
type uncheckedProfile struct{ xkmssdk.ProfileProvider }

// checkedProfile is a fleet-node profile whose template check refuses
// every template.
type checkedProfile struct{ xkmssdk.ProfileProvider }

func (checkedProfile) ValidateTemplate(*x509.Certificate) error {
	return errors.New("refused by the fleet-node profile")
}

// An embedded local deploy whose CA gives no fleet-node template check is
// refused before anything is issued: no running CA, no profile registry, a
// nil registry, a registry without the profile, and a profile without a
// template check each refuse. A profile with a check runs it.
func TestEmbeddedFleetNodeProfile_LocalDeployWithoutCheckRefused(t *testing.T) {
	t.Cleanup(uninstallEmbeddedFleetCA)
	spec := &deploy.Spec{Local: true, Host: "node02.internal"}
	cases := []struct {
		name string
		ca   xkmssdk.TrustedCA
		want string
	}{
		{"no running CA", nil, "no certificate issuer available"},
		{"no profile registry", &noProfilesCA{}, "has no profile registry"},
		{"nil registry", &profileCA{}, "profile registry is not set"},
		{"no fleet-node profile", &profileCA{reg: &oneProfileRegistry{}}, "profile not found"},
		{"profile without a check", &profileCA{reg: &oneProfileRegistry{profile: uncheckedProfile{}}}, "has no template check"},
		{"profile with a check", &profileCA{reg: &oneProfileRegistry{profile: checkedProfile{}}}, "refused by the fleet-node profile"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.ca == nil {
				uninstallEmbeddedFleetCA()
			} else {
				installEmbeddedFleetCA(tc.ca)
			}
			err := checkLocalDeployNames(spec)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkLocalDeployNames = %v, want an error containing %q", err, tc.want)
			}
		})
	}
}
