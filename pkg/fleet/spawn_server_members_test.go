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
	"testing"
	"time"

	"google.golang.org/grpc/credentials"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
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
	accepted  *acceptedCalls
	memberOne tls.Certificate
	memberTwo tls.Certificate
	// outsider is a certificate from the second member's CA that carries
	// that member's name but is not its node-link credential.
	outsider tls.Certificate
}

// startClusterNodeLink starts a node that trusts both members' CAs.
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
		SandboxPolicy: sandboxpolicy.SandboxPolicyOptIn,
		Logger:        newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	srv, err := NewGRPCSpawnServer(GRPCSpawnServerDeps{
		Runtime:         rt,
		BindAddr:        "127.0.0.1:0",
		Logger:          newTestLogger(t),
		ServerTLSConfig: NodeLinkServerTLSConfig(nodeCert, clientCAs),
	})
	if err != nil {
		t.Fatalf("NewGRPCSpawnServer: %v", err)
	}
	accepted := &acceptedCalls{}
	srv.onCallAccepted = accepted.record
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
		accepted:  accepted,
		memberOne: caOne.controlPlaneCredential(t, memberOneName),
		memberTwo: caTwo.controlPlaneCredential(t, memberTwoName),
		outsider:  caTwo.issue(t, memberTwoName, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth),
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

// Every member of the cluster dials the same node with its own credential
// and reaches the handler; a certificate from a member's CA that carries the
// member's name but is not its credential is refused before any handler.
func TestSpawnServer_EveryClusterMemberIsServed(t *testing.T) {
	l := startClusterNodeLink(t)
	link := &nodeLink{addr: l.addr}
	one := link.dial(t, l.callerTLS(l.memberOne))
	two := link.dial(t, l.callerTLS(l.memberTwo))
	outsider := link.dial(t, l.callerTLS(l.outsider))
	for _, md := range fleetRuntimeMethods(t) {
		full := "/" + string(md.Parent().FullName()) + "/" + string(md.Name())
		if err := invokeMethod(outsider, md); !refusedOnLink(err) {
			t.Errorf("%s: a certificate that is no member's credential got err=%v, want refused", md.Name(), err)
		}
		if got := l.accepted.of(full); got != 0 {
			t.Errorf("%s: the handler was entered %d times for the outsider", md.Name(), got)
		}
		_ = invokeMethod(one, md)
		_ = invokeMethod(two, md)
		if got := l.accepted.of(full); got != 2 {
			t.Errorf("%s: the handler was entered %d times for the two members, want 2", md.Name(), got)
		}
	}
}
