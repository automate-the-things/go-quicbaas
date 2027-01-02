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
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// startServicesSocket serves the real ServicesService over a real plane on a
// Unix socket, every call as tenant acme, and answers a services client on a
// Unix transport dialled to it.
func startServicesSocket(t *testing.T) (servicesclient.Client, *serviceplanetest.Runtime) {
	t.Helper()
	rt := serviceplanetest.NewRuntime(t)
	serverTLS, clientTLS := unixTestTLS(t)
	// A socket path must stay within 107 bytes, so its name is short.
	socket := filepath.Join(t.TempDir(), "s.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)),
		grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			return h(tenantctx.WithTenant(ctx, "acme"), req)
		}))
	pb.RegisterServicesServiceServer(server, grpcapi.NewServicesServer(service.NewServicesService(rt.Resolver(t))))
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()

	tr, err := New(&transport.Config{Address: socket, Timeout: 5 * time.Second, TLSConfig: clientTLS})
	if err != nil {
		server.Stop()
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := tr.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		server.Stop()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return servicesclient.NewClient(tr), rt
}

// TestServices_DeployIsolationClass: a manifest without a class deploys as it
// did before the field existed, an alias is refused as a failed precondition
// by a launcher that does not enforce its class and arrives as it was signed at
// one that does, and an unknown class is refused with the typed error of an
// invalid input.
func TestServices_DeployIsolationClass(t *testing.T) {
	client, rt := startServicesSocket(t)
	deploy := func(t *testing.T, name string, class serviceplane.IsolationClass) (*servicesclient.Record, error) {
		t.Helper()
		sm := rt.SignIsolationClass(t, "acme", name, class)
		return client.Deploy(context.Background(), &servicesclient.SignedManifest{Payload: sm.Payload, KeyID: sm.KeyID, Signature: sm.Signature})
	}

	t.Run("default", func(t *testing.T) {
		rec, err := deploy(t, "plain", "")
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(rec.Manifest, &doc); err != nil {
			t.Fatalf("manifest %s: %v", rec.Manifest, err)
		}
		if string(doc["name"]) != `"plain"` {
			t.Fatalf("manifest %s is not the one deployed", rec.Manifest)
		}
		if class, ok := doc["isolationClass"]; ok {
			t.Fatalf("a manifest without a class came back with isolationClass %s", class)
		}
	})
	t.Run("alias the launcher does not enforce", func(t *testing.T) {
		rec, err := deploy(t, "unsealed", "kata-qemu-snp")
		if err == nil {
			t.Fatalf("a confidential-vm unit deployed on a launcher that does not enforce the class: %+v", rec)
		}
		if !strings.Contains(err.Error(), "does not enforce class") {
			t.Errorf("error %q does not name the class not enforced", err)
		}
		if sdkerrors.Code(err) != sdkerrors.CodePreconditionFailed {
			t.Errorf("error %v is not a failed precondition", err)
		}
		if got := rt.Launcher.Launched(); slices.Contains(got, "acme/unsealed") {
			t.Errorf("a refused unit was launched: %v", got)
		}
	})
	t.Run("alias", func(t *testing.T) {
		rt.Launcher.Enforce(serviceplane.IsolationConfidentialVM)
		rec, err := deploy(t, "sealed", "kata-qemu-snp")
		if err != nil {
			t.Fatal(err)
		}
		var m serviceplane.Manifest
		if err := json.Unmarshal(rec.Manifest, &m); err != nil {
			t.Fatalf("manifest %s: %v", rec.Manifest, err)
		}
		if m.IsolationClass != "kata-qemu-snp" {
			t.Fatalf("isolation class = %q, want kata-qemu-snp as signed", m.IsolationClass)
		}
		if class, err := serviceplane.ResolveIsolationClass(m.IsolationClass); err != nil || class != serviceplane.IsolationConfidentialVM {
			t.Fatalf("resolved class = %q, %v, want %q", class, err, serviceplane.IsolationConfidentialVM)
		}
	})
	t.Run("unknown", func(t *testing.T) {
		rec, err := deploy(t, "odd", "vm")
		if err == nil {
			t.Fatalf("an unknown isolation class deployed: %+v", rec)
		}
		if !strings.Contains(err.Error(), "isolationClass") {
			t.Errorf("error %q does not name isolationClass", err)
		}
		if !sdkerrors.IsInvalidInput(err) {
			t.Errorf("error %v is not an invalid input", err)
		}
	})
}
