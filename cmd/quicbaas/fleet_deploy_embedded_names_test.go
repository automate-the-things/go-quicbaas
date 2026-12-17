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
	"slices"
	"testing"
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
	installEmbeddedNodeLinkTrust(func() []byte { return bundle })

	if got := resolveDeployNodeLinkTrust(); !bytes.Equal(got, bundle) {
		t.Fatalf("resolveDeployNodeLinkTrust = %q, want %q", got, bundle)
	}
	bundle = []byte("refreshed bundle")
	if got := resolveDeployNodeLinkTrust(); !bytes.Equal(got, bundle) {
		t.Fatalf("resolveDeployNodeLinkTrust after refresh = %q, want %q", got, bundle)
	}
	uninstallEmbeddedNodeLinkTrust()
	if got := resolveDeployNodeLinkTrust(); got != nil {
		t.Fatalf("after Stop = %q, want none", got)
	}
}
