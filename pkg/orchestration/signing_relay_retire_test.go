package orchestration

import (
	"context"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// relayDaemonServer attaches every signing relay it is offered and then
// forwards the sign requests the test sends, until the test ends the relay.
type relayDaemonServer struct {
	fakeDaemonServer

	signs   chan *proto.SigningRelaySign
	results chan *proto.SigningRelayResult
	end     chan struct{}
}

func (d *relayDaemonServer) SigningRelay(stream grpc.BidiStreamingServer[proto.SigningRelayControlFrame, proto.SigningRelayNodeFrame]) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	attached := &proto.SigningRelayNodeFrame{Frame: &proto.SigningRelayNodeFrame_Attached{Attached: &proto.SigningRelayAttached{}}}
	if err := stream.Send(attached); err != nil {
		return err
	}
	for {
		select {
		case <-d.end:
			return nil
		case sign := <-d.signs:
			if err := stream.Send(&proto.SigningRelayNodeFrame{Frame: &proto.SigningRelayNodeFrame_Sign{Sign: sign}}); err != nil {
				return err
			}
			frame, err := stream.Recv()
			if err != nil {
				return err
			}
			d.results <- frame.GetResult()
		}
	}
}

// An attached signing relay keeps its pool open across Retire, still serves
// the session's sign requests, and the pool closes once the relay ends.
func TestRemoteACPBackend_RetireKeepsAnAttachedSigningRelay(t *testing.T) {
	socket, key := testSessionAgent(t)
	svc := &relayDaemonServer{
		signs:   make(chan *proto.SigningRelaySign),
		results: make(chan *proto.SigningRelayResult, 1),
		end:     make(chan struct{}),
	}
	lis := bufconn.Listen(remoteBackendBufSize)
	server := grpc.NewServer()
	proto.RegisterFleetRuntimeServer(server, svc)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	daemon := &bufconnDaemon{lis: lis, server: server}

	reg := newDaemonRegistration()
	reg.Capabilities = []string{"acp", fleetregistry.FleetNodeTraitSigningRelay}
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: reg, Backend: "acp", Logger: &agentTestLogger{}, InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatal(err)
	}

	session, err := backend.Spawn(context.Background(), &SpawnRequest{ExtraMounts: []container.ContainerMount{{
		Source: socket, Target: WorkspaceSigningAgentSocket, ReadOnly: true,
	}}})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if n := backend.ActiveOps(); n != 1 {
		t.Fatalf("ActiveOps = %d after the spawn, want 1 (the attached relay)", n)
	}

	backend.Retire()
	if backend.PoolClosed() {
		t.Fatal("retiring must not close the pool under an attached relay")
	}

	data := []byte("commit payload")
	svc.signs <- &proto.SigningRelaySign{
		Id: 3, TenantId: reg.TenantID, SessionId: session.ID, KeyBlob: key.Marshal(), Data: data,
	}
	var result *proto.SigningRelayResult
	select {
	case result = <-svc.results:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not answer the sign request after Retire")
	}
	if result.GetId() != 3 || result.GetError() != "" {
		t.Fatalf("result = %+v, want a signature for request 3", result)
	}
	signature := new(ssh.Signature)
	if err := ssh.Unmarshal(result.GetSignature(), signature); err != nil {
		t.Fatal(err)
	}
	if err := key.Verify(data, signature); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}

	close(svc.end)
	deadline := time.Now().Add(5 * time.Second)
	for !backend.PoolClosed() {
		if time.Now().After(deadline) {
			t.Fatal("the retired backend's pool must close when its relay ends")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n := backend.ActiveOps(); n != 0 {
		t.Fatalf("ActiveOps = %d after the relay ended, want 0", n)
	}
}
