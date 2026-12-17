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

package fleet

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc/credentials"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The names of two cluster members in these tests. Each member has its own
// CA, as each control plane member's platform CA is its own root.
const (
	memberOneName = "member-1.quicbaas.test"
	memberTwoName = "member-2.quicbaas.test"
)

// clusterNodeLink is a node serving its link to a two-member cluster.
type clusterNodeLink struct {
	addr      string
	nodeCA    *linkCA
	memberOne tls.Certificate
	memberTwo tls.Certificate
	outsider  tls.Certificate
}

// startClusterNodeLink starts a node that trusts both members' CAs and
// accepts both members' names.
func startClusterNodeLink(t *testing.T) *clusterNodeLink {
	t.Helper()
	caOne := newLinkCA(t, "member 1 CA")
	caTwo := newLinkCA(t, "member 2 CA")
	clientCAs := x509.NewCertPool()
	clientCAs.AddCert(caOne.cert)
	clientCAs.AddCert(caTwo.cert)
	nodeCert := caOne.issue(t, linkNodeName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)

	rt, err := NewRuntime(RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"acp": &spawnBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        &testLogger{t: t},
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	srv, err := NewGRPCSpawnServer(GRPCSpawnServerDeps{
		Runtime:                rt,
		BindAddr:               "127.0.0.1:0",
		Logger:                 &testLogger{t: t},
		ServerTLSConfig:        NodeLinkServerTLSConfig(nodeCert, clientCAs),
		ControlPlaneIdentity:   memberOneName,
		ControlPlaneIdentities: []string{memberTwoName},
	})
	if err != nil {
		t.Fatalf("NewGRPCSpawnServer: %v", err)
	}
	srv.SetIdentity(newTestIdentity())
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	})
	return &clusterNodeLink{
		addr:      srv.Addr(),
		nodeCA:    caOne,
		memberOne: caOne.issue(t, memberOneName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth),
		memberTwo: caTwo.issue(t, memberTwoName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth),
		outsider:  caTwo.issue(t, linkOtherNodeName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth),
	}
}

func (l *clusterNodeLink) callerTLS(cert tls.Certificate) credentials.TransportCredentials {
	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      l.nodeCA.pool,
		ServerName:   linkNodeName,
		Certificates: []tls.Certificate{cert},
	})
}

// Every member of the cluster dials the same node and is served; a
// certificate from a member's CA that names no member is refused.
func TestSpawnServer_EveryClusterMemberIsServed(t *testing.T) {
	l := startClusterNodeLink(t)
	link := &nodeLink{addr: l.addr}
	one := link.dial(t, l.callerTLS(l.memberOne))
	two := link.dial(t, l.callerTLS(l.memberTwo))
	outsider := link.dial(t, l.callerTLS(l.outsider))
	for _, md := range fleetRuntimeMethods(t) {
		if err := invokeMethod(one, md); refusedOnLink(err) {
			t.Errorf("%s: the first member was refused: %v", md.Name(), err)
		}
		if err := invokeMethod(two, md); refusedOnLink(err) {
			t.Errorf("%s: the second member was refused: %v", md.Name(), err)
		}
		if err := invokeMethod(outsider, md); !refusedOnLink(err) {
			t.Errorf("%s: a certificate naming no member was served (err=%v), want refused", md.Name(), err)
		}
	}
}

// The accepted names may be given only as the list.
func TestSpawnServer_ControlPlaneIdentitiesAlone(t *testing.T) {
	rt, err := NewRuntime(RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"acp": &spawnBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        &testLogger{t: t},
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	_, err = NewGRPCSpawnServer(GRPCSpawnServerDeps{
		Runtime:                rt,
		BindAddr:               "127.0.0.1:0",
		Logger:                 &testLogger{t: t},
		ServerTLSConfig:        testNodeLinkTLS(t),
		ControlPlaneIdentities: []string{" ", memberOneName},
	})
	if err != nil {
		t.Fatalf("NewGRPCSpawnServer with only the list: %v", err)
	}
	_, err = NewGRPCSpawnServer(GRPCSpawnServerDeps{
		Runtime:                rt,
		BindAddr:               "127.0.0.1:0",
		Logger:                 &testLogger{t: t},
		ServerTLSConfig:        testNodeLinkTLS(t),
		ControlPlaneIdentities: []string{" "},
	})
	var tlsErr *SpawnServerTLSRequiredError
	if !errors.As(err, &tlsErr) {
		t.Fatalf("NewGRPCSpawnServer with no name: err = %T %v, want *SpawnServerTLSRequiredError", err, err)
	}
}
