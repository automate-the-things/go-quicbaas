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
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// deletingObjectServer holds one object, which any DeleteObject removes.
type deletingObjectServer struct {
	pb.UnimplementedObjectStorageServiceServer
	deleted atomic.Bool
}

func (s *deletingObjectServer) DeleteObject(_ context.Context, req *pb.DeleteObjectRequest) (*pb.DeleteObjectResponse, error) {
	s.deleted.Store(true)
	return &pb.DeleteObjectResponse{Key: req.Key, Deleted: true, Permanent: true, Size: 42}, nil
}

// A delete without Permanent is refused before anything is sent, so the
// object stays in the store. A permanent one reports the size it removed.
func TestTransport_ObjectNotPermanentDeleteKeepsObject(t *testing.T) {
	serverTLS, clientTLS := unixTestTLS(t)
	socket := filepath.Join(t.TempDir(), "o.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	fake := &deletingObjectServer{}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	pb.RegisterObjectStorageServiceServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	tr, err := New(&transport.Config{Address: socket, Timeout: 5 * time.Second, TLSConfig: clientTLS})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })

	_, err = objectstorage.NewClient(tr).DeleteObject(context.Background(), &objectstorage.DeleteObjectRequest{Key: "docs:a", TenantID: "acme"})
	if !sdkerrors.IsInvalidInput(err) {
		t.Errorf("got %v, want an invalid-input refusal", err)
	}
	if fake.deleted.Load() {
		t.Error("the refused delete removed the object")
	}

	del, err := objectstorage.NewClient(tr).DeleteObject(context.Background(), &objectstorage.DeleteObjectRequest{Key: "docs:a", TenantID: "acme", Permanent: true})
	if err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if !fake.deleted.Load() || !del.Success || del.Size != 42 {
		t.Errorf("the permanent delete answered %+v, want the size of the deleted object", del)
	}
}
