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

package unix

import (
	"context"
	"net"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	xkmspb "github.com/jeremyhahn/go-xkms/pkg/api/grpc/proto/xkmsv1"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// tpmPolicyServer records each xkms.v1 TPMPolicyList and TPMPolicyUpdate call.
// TPMPolicyUpdate answers with updated, or with updateErr when it is set.
type tpmPolicyServer struct {
	xkmspb.UnimplementedKeystoreServiceServer

	updated   *xkmspb.TPMPolicy
	updateErr error

	mu      sync.Mutex
	tenants []string
	updates []tpmPolicyUpdateCall
}

// tpmPolicyUpdateCall is the tenant and name one TPMPolicyUpdate call carried.
type tpmPolicyUpdateCall struct {
	tenant, name string
}

func (s *tpmPolicyServer) TPMPolicyList(_ context.Context, req *xkmspb.TPMPolicyListRequest) (*xkmspb.TPMPolicyListResponse, error) {
	s.mu.Lock()
	s.tenants = append(s.tenants, req.GetTenantId())
	s.mu.Unlock()
	return &xkmspb.TPMPolicyListResponse{Policies: []*xkmspb.TPMPolicy{{Name: "policy-a"}}}, nil
}

func (s *tpmPolicyServer) TPMPolicyUpdate(_ context.Context, req *xkmspb.TPMPolicyRequest) (*xkmspb.TPMPolicy, error) {
	s.mu.Lock()
	s.updates = append(s.updates, tpmPolicyUpdateCall{tenant: req.GetTenantId(), name: req.GetName()})
	s.mu.Unlock()
	if s.updateErr != nil {
		return nil, s.updateErr
	}
	return s.updated, nil
}

// startTPMPolicyServer serves fake on a Unix socket and returns a transport
// connected to it. Both are closed when the test ends.
func startTPMPolicyServer(t *testing.T, fake *tpmPolicyServer) *Transport {
	t.Helper()
	serverTLS, clientTLS := unixTestTLS(t)
	socket := filepath.Join(t.TempDir(), "quicbaas.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	xkmspb.RegisterKeystoreServiceServer(server, fake)
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})

	tr, err := New(&transport.Config{Address: socket, Timeout: 5 * time.Second, TLSConfig: clientTLS})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := tr.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return tr
}

// TestTPMPolicy_Unix_ListReachesKeystoreService proves the Unix transport
// delegates TPM-policy verbs to the gRPC bridge: TPMPolicyList reaches the
// xkms.v1 KeystoreService RPC once and decodes into the typed response.
func TestTPMPolicy_Unix_ListReachesKeystoreService(t *testing.T) {
	fake := &tpmPolicyServer{}
	tr := startTPMPolicyServer(t, fake)

	result, err := tr.Request(context.Background(), "quicbaas.TPMPolicy", "TPMPolicyList",
		&xkmstransport.TPMPolicyListRequest{TenantID: "tenant-a"})
	if err != nil {
		t.Fatalf("TPMPolicyList: %v", err)
	}
	resp, ok := result.(*xkmstransport.TPMPolicyListResponse)
	if !ok || len(resp.Policies) != 1 || resp.Policies[0].Name != "policy-a" {
		t.Fatalf("TPMPolicyList result %#v", result)
	}

	fake.mu.Lock()
	tenants := append([]string(nil), fake.tenants...)
	fake.mu.Unlock()
	if len(tenants) != 1 || tenants[0] != "tenant-a" {
		t.Fatalf("TPMPolicyList calls saw tenants %v, want [tenant-a]", tenants)
	}
}

// TestTPMPolicy_Unix_UpdateReachesKeystoreService proves TPMPolicyUpdate
// reaches the xkms.v1 KeystoreService RPC once with the tenant and name, that
// the updated policy comes back with its branches and PCR values, and that a
// refusal is an error without a policy.
func TestTPMPolicy_Unix_UpdateReachesKeystoreService(t *testing.T) {
	updated := &xkmspb.TPMPolicy{
		Name:     "policy-a",
		TenantId: "tenant-a",
		Branches: []*xkmspb.TPMPolicyBranch{{
			Conditions: []*xkmspb.TPMPolicyCondition{{
				Type:      "pcr",
				Bank:      "sha256",
				Pcrs:      []uint32{0, 7},
				PcrValues: map[uint32]string{0: "aa11", 7: "bb22"},
				PcrDigest: "cc33",
			}},
			Approved: true,
		}},
		Approved: true,
		Epoch:    3,
	}
	want := &xkmstransport.TPMPolicy{
		Name:     "policy-a",
		TenantID: "tenant-a",
		Branches: []xkmstransport.TPMPolicyBranch{{
			Conditions: []xkmstransport.TPMPolicyCondition{{
				Type:      "pcr",
				Bank:      "sha256",
				PCRs:      []uint{0, 7},
				PCRValues: map[uint]string{0: "aa11", 7: "bb22"},
				PCRDigest: "cc33",
			}},
			Approved: true,
		}},
		Approved: true,
		Epoch:    3,
	}

	tests := []struct {
		name    string
		fake    *tpmPolicyServer
		wantErr bool
	}{
		{name: "updated", fake: &tpmPolicyServer{updated: updated}},
		{name: "not found", fake: &tpmPolicyServer{updateErr: status.Error(codes.NotFound, "policy not found")}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := startTPMPolicyServer(t, tt.fake)

			result, err := tr.Request(context.Background(), "quicbaas.TPMPolicy", "TPMPolicyUpdate",
				&xkmstransport.TPMPolicyRequest{TenantID: "tenant-a", Name: "policy-a"})

			tt.fake.mu.Lock()
			updates := append([]tpmPolicyUpdateCall(nil), tt.fake.updates...)
			tt.fake.mu.Unlock()
			wantCall := tpmPolicyUpdateCall{tenant: "tenant-a", name: "policy-a"}
			if len(updates) != 1 || updates[0] != wantCall {
				t.Fatalf("TPMPolicyUpdate calls saw %+v (error %v), want one %+v", updates, err, wantCall)
			}

			if tt.wantErr {
				if err == nil {
					t.Fatal("TPMPolicyUpdate: got no error")
				}
				if policy, ok := result.(*xkmstransport.TPMPolicy); result != nil && (!ok || policy != nil) {
					t.Fatalf("TPMPolicyUpdate returned %#v with its error, want no policy", result)
				}
				return
			}
			if err != nil {
				t.Fatalf("TPMPolicyUpdate: %v", err)
			}
			got, ok := result.(*xkmstransport.TPMPolicy)
			if !ok {
				t.Fatalf("response is %T, want *TPMPolicy", result)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("policy = %+v, want %+v", got, want)
			}
		})
	}
}
