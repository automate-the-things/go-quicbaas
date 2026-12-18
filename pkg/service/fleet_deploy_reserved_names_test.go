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

// A deployed node's certificate never carries the control plane's names, nor
// the host or identity of another registered node: a taken hostname is left
// out of the certificate. These tests issue through
// the deploy service against a real CA.

package service

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/deploy"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
)

// pagedNodeLister lists its nodes one per page, so a caller that reads only
// the first page misses the rest.
type pagedNodeLister struct {
	nodes []*orchestratorSDK.FleetNode
	err   error
}

func (l *pagedNodeLister) ListFleetNodes(_ context.Context, req *orchestratorSDK.ListFleetNodesRequest) (*orchestratorSDK.ListFleetNodesResponse, error) {
	if l.err != nil {
		return nil, l.err
	}
	resp := &orchestratorSDK.ListFleetNodesResponse{Envelope: page.Envelope{Total: len(l.nodes), Offset: req.Offset, Limit: 1}}
	if req.Offset < len(l.nodes) {
		resp.Nodes = []*orchestratorSDK.FleetNode{l.nodes[req.Offset]}
		resp.Count = 1
	}
	if req.Offset+1 < len(l.nodes) {
		resp.NextOffset = req.Offset + 1
	}
	return resp, nil
}

func registeredNode(host, identity string) *orchestratorSDK.FleetNode {
	node := &orchestratorSDK.FleetNode{Host: host}
	if identity != "" {
		node.Metadata = map[string]string{orchestration.FleetNodePrincipalMetadataKey: identity}
	}
	return node
}

func reservedNamesDeployService(t *testing.T, lister FleetNodeLister) *fleetDeployService {
	t.Helper()
	issuer, err := NewXKMSFleetNodeCertIssuer(xkmsca.New(t, "Reserved Names Root CA"))
	if err != nil {
		t.Fatalf("NewXKMSFleetNodeCertIssuer: %v", err)
	}
	svc := NewFleetDeployService(FleetDeployServiceDeps{
		FleetNodeLister:   lister,
		CertIssuer:        issuer,
		ControlPlaneNames: []string{"control.example", "localhost"},
	}).(*fleetDeployService)
	return svc
}

func TestFleetDeploy_ReservedNames_LeavesOutATakenHostname(t *testing.T) {
	lister := &pagedNodeLister{nodes: []*orchestratorSDK.FleetNode{
		registeredNode("node-1.example:7443", "agent-node-1.example"),
		registeredNode("node-2.example:7443", "agent-node-7.example"),
		registeredNode("192.0.2.30:7443", ""),
	}}
	cases := []struct {
		name  string
		host  string
		taken string
	}{
		{"the control plane's name", "Control.example", "control.example"},
		{"another node's host", "node-2.example", "node-2.example"},
		{"an operator-created node's address", "192.0.2.30", "192.0.2.30"},
	}
	svc := reservedNamesDeployService(t, lister)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issued, err := svc.issueNodeCert(context.Background(), &deploy.Spec{Tenant: testAgentTenant, Host: tc.host})
			if err != nil {
				t.Fatalf("issueNodeCert: %v", err)
			}
			defer issued.PrivateKey.Destroy()
			leaf := issued.ParsedCert
			for _, name := range CertificateNames(leaf) {
				if strings.EqualFold(name, tc.taken) {
					t.Errorf("names = %v: the taken name %q was issued", CertificateNames(leaf), tc.taken)
				}
			}
			if !slices.Contains(leaf.DNSNames, leaf.Subject.CommonName) {
				t.Errorf("DNSNames = %v, want the identity %q", leaf.DNSNames, leaf.Subject.CommonName)
			}
		})
	}
}

func TestFleetDeploy_ReservedNames_ReissuesTheSameNode(t *testing.T) {
	lister := &pagedNodeLister{nodes: []*orchestratorSDK.FleetNode{
		registeredNode("node-1.example:7443", "agent-node-1.example"),
		registeredNode("node-2.example:7443", "agent-node-2.example"),
	}}
	svc := reservedNamesDeployService(t, lister)
	issued, err := svc.issueNodeCert(context.Background(), &deploy.Spec{Tenant: testAgentTenant, Host: "node-2.example"})
	if err != nil {
		t.Fatalf("re-issuing the registered node: %v", err)
	}
	defer issued.PrivateKey.Destroy()
	if got := issued.ParsedCert.Subject.CommonName; got != "agent-node-2.example" {
		t.Errorf("CommonName = %q, want agent-node-2.example", got)
	}
}

func TestFleetDeploy_ReservedNames_ListingFailureIssuesNothing(t *testing.T) {
	cause := errors.New("registry unavailable")
	svc := reservedNamesDeployService(t, &pagedNodeLister{err: cause})
	issued, err := svc.issueNodeCert(context.Background(), &deploy.Spec{Tenant: testAgentTenant, Host: "node-9.example"})
	if issued != nil {
		issued.PrivateKey.Destroy()
		t.Fatal("a certificate was issued without the reserved names")
	}
	var listErr *FleetNodeReservedNamesError
	if !errors.As(err, &listErr) || !errors.Is(err, cause) {
		t.Fatalf("err = %v, want *FleetNodeReservedNamesError wrapping the listing's error", err)
	}
}

func TestFleetNodeReservedNames(t *testing.T) {
	got := FleetNodeReservedNames(
		[]string{" control.example ", "LOCALHOST", ""},
		"agent-node-1",
		[]RegisteredFleetNodeName{
			{Host: "node-1.example:7443", Identity: "Agent-Node-1"},
			{Host: "[2001:db8::2]:7443", Identity: "agent-node-2"},
			{Host: "localhost:7444"},
		},
	)
	want := []string{"control.example", "LOCALHOST", "agent-node-2", "2001:db8::2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FleetNodeReservedNames = %q, want %q", got, want)
	}
}
