// Copyright (c) 2025 Jeremy Hahn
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

package grpc

import (
	"bytes"
	"context"
	stderrors "errors"
	"math"
	"reflect"
	"strconv"
	"testing"
	"time"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	apigrpc "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	pkgerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	secretsclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// newSecretsParityClient serves the real SecretsManagement gRPC server over
// svc and returns the SDK secrets client routed through the gRPC transport's
// secretsHandler, so a call crosses the SDK client, the handler, the wire and
// the server exactly as it does against quicbaasd.
func newSecretsParityClient(t *testing.T, svc service.SecretsService) secretsclient.Client {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stderr"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	srv := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterSecretsManagementServer(s, apigrpc.NewSecretsServer(svc, log))
	})
	h, err := newSecretsHandler(srv.dial(t))
	if err != nil {
		t.Fatalf("newSecretsHandler: %v", err)
	}
	return secretsclient.NewClient(typedSecretsTransport{secretsHandlerTransport{h}})
}

// typedSecretsTransport applies typedError to the handler's error, as
// Transport.Request does, so a caller sees the SDK error code it would see
// against quicbaasd.
type typedSecretsTransport struct{ secretsHandlerTransport }

func (s typedSecretsTransport) Request(ctx context.Context, svc, method string, req interface{}) (interface{}, error) {
	resp, err := s.secretsHandlerTransport.Request(ctx, svc, method, req)
	return resp, typedError(err)
}

// TestSecretsHandler_ServesEverySecretsClientMethod enumerates the methods of
// secrets.Client and calls each one over gRPC. It fails when the gRPC
// transport answers UNIMPLEMENTED (or any error) for one, and when a method is
// added to the interface without a case here (go-quicbaas#3439).
func TestSecretsHandler_ServesEverySecretsClientMethod(t *testing.T) {
	svc := &mocks.MockSecretsService{
		GetSecretFunc: func(_ context.Context, req *service.GetSecretRequest) (*service.GetSecretResponse, error) {
			return &service.GetSecretResponse{SecretID: req.SecretID, Version: 1, Data: []byte(`{"k":"v"}`)}, nil
		},
		GetSecretVersionFunc: func(_ context.Context, req *service.GetSecretVersionRequest) (*service.GetSecretVersionResponse, error) {
			return &service.GetSecretVersionResponse{
				Version:   &service.SecretVersion{SecretID: req.SecretID, Version: req.Version, Data: []byte("v2")},
				Timestamp: time.Now(),
			}, nil
		},
		SetRotationPolicyFunc: func(_ context.Context, req *service.SetRotationPolicyRequest) (*service.SetRotationPolicyResponse, error) {
			return &service.SetRotationPolicyResponse{SecretID: req.SecretID, Policy: req.Policy, Timestamp: time.Now()}, nil
		},
		GetRotationPolicyFunc: func(_ context.Context, req *service.GetRotationPolicyRequest) (*service.GetRotationPolicyResponse, error) {
			return &service.GetRotationPolicyResponse{
				SecretID: req.SecretID,
				Policy:   &service.SecretRotationPolicy{Enabled: true, Interval: time.Hour, RetainVersions: 3},
			}, nil
		},
	}
	c := newSecretsParityClient(t, svc)
	ctx := context.Background()

	calls := map[string]func() error{
		"Store": func() error {
			_, err := c.Store(ctx, &secretsclient.StoreSecretRequest{Path: "app/db", Data: map[string]interface{}{"k": "v"}})
			return err
		},
		"Get": func() error { _, err := c.Get(ctx, "app/db"); return err },
		"GetWithBytes": func() error {
			return c.GetWithBytes(ctx, "app/db", "k", func([]byte) error { return nil })
		},
		"List":   func() error { _, err := c.List(ctx, "app/"); return err },
		"Delete": func() error { return c.Delete(ctx, "app/db") },
		"Ensure": func() error {
			_, err := c.Ensure(ctx, &secretsclient.EnsureSecretRequest{Path: "app/db", Length: 32, Encoding: "hex"})
			return err
		},
		"GetVersion": func() error {
			_, err := c.GetVersion(ctx, &secretsclient.GetSecretVersionRequest{SecretID: "app/db", Version: 2})
			return err
		},
		"ListVersions": func() error { _, err := c.ListVersions(ctx, "app/db"); return err },
		"Rotate": func() error {
			_, err := c.Rotate(ctx, &secretsclient.RotateSecretRequest{SecretID: "app/db", NewData: []byte("n")})
			return err
		},
		"Rollback": func() error {
			_, err := c.Rollback(ctx, &secretsclient.RollbackSecretRequest{SecretID: "app/db", TargetVersion: 1})
			return err
		},
		"UpdateStatus": func() error {
			return c.UpdateStatus(ctx, &secretsclient.UpdateSecretStatusRequest{SecretID: "app/db", Status: secretsclient.SecretStatusEnabled})
		},
		"SetRotationPolicy": func() error {
			return c.SetRotationPolicy(ctx, &secretsclient.SetRotationPolicyRequest{
				SecretID: "app/db",
				Policy:   &secretsclient.RotationPolicy{Interval: time.Hour},
			})
		},
		"GetRotationPolicy": func() error { _, err := c.GetRotationPolicy(ctx, "app/db"); return err },
	}

	iface := reflect.TypeOf((*secretsclient.Client)(nil)).Elem()
	for i := 0; i < iface.NumMethod(); i++ {
		name := iface.Method(i).Name
		t.Run(name, func(t *testing.T) {
			call, ok := calls[name]
			if !ok {
				t.Fatalf("secrets.Client.%s has no parity case: add one", name)
			}
			err := call()
			if errors.IsUnimplemented(err) {
				t.Fatalf("gRPC transport answers UNIMPLEMENTED for secrets.Client.%s: %v", name, err)
			}
			if err != nil {
				t.Fatalf("secrets.Client.%s over gRPC: %v", name, err)
			}
		})
	}
	if len(calls) != iface.NumMethod() {
		t.Errorf("parity table has %d cases, secrets.Client has %d methods", len(calls), iface.NumMethod())
	}
}

// TestSecretsHandler_GetVersion_RoundTrip pins that GetVersion over gRPC
// carries the version number to the server and the version's payload back.
func TestSecretsHandler_GetVersion_RoundTrip(t *testing.T) {
	var gotID string
	var gotVer uint64
	c := newSecretsParityClient(t, &mocks.MockSecretsService{
		GetSecretVersionFunc: func(_ context.Context, req *service.GetSecretVersionRequest) (*service.GetSecretVersionResponse, error) {
			gotID, gotVer = req.SecretID, req.Version
			return &service.GetSecretVersionResponse{
				Version: &service.SecretVersion{SecretID: req.SecretID, Version: req.Version, Data: []byte("payload-3"), CreatedBy: "alice"},
			}, nil
		},
	})

	info, err := c.GetVersion(context.Background(), &secretsclient.GetSecretVersionRequest{SecretID: "app/db", Version: 3})
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if gotID != "app/db" || gotVer != 3 {
		t.Errorf("server saw %q version %d, want app/db 3", gotID, gotVer)
	}
	if info.SecretID != "app/db" || info.Version != 3 || info.CreatedBy != "alice" {
		t.Errorf("GetVersion = %+v", info)
	}
	if !bytes.Equal(info.Data, []byte("payload-3")) {
		t.Errorf("GetVersion data = %q, want payload-3", info.Data)
	}
}

// TestSecretsHandler_GetVersion_NotFound pins that the server's typed
// NotFound reaches the SDK caller as NotFound, as on the other transports.
func TestSecretsHandler_GetVersion_NotFound(t *testing.T) {
	c := newSecretsParityClient(t, &mocks.MockSecretsService{
		GetSecretVersionFunc: func(context.Context, *service.GetSecretVersionRequest) (*service.GetSecretVersionResponse, error) {
			return nil, &pkgerrors.QBError{Code: pkgerrors.ErrNotFound, Op: "secrets.GetSecretVersion", Err: stderrors.New("secret version not found")}
		},
	})
	_, err := c.GetVersion(context.Background(), &secretsclient.GetSecretVersionRequest{SecretID: "app/db", Version: 9})
	if !errors.IsNotFound(err) {
		t.Fatalf("GetVersion error = %v, want NotFound", err)
	}
}

// TestSecretsHandler_RotationPolicy_RoundTrip pins that SetRotationPolicy
// carries the policy to the server and GetRotationPolicy brings it back.
func TestSecretsHandler_RotationPolicy_RoundTrip(t *testing.T) {
	var stored *service.SecretRotationPolicy
	c := newSecretsParityClient(t, &mocks.MockSecretsService{
		SetRotationPolicyFunc: func(_ context.Context, req *service.SetRotationPolicyRequest) (*service.SetRotationPolicyResponse, error) {
			stored = req.Policy
			return &service.SetRotationPolicyResponse{SecretID: req.SecretID, Policy: req.Policy}, nil
		},
		GetRotationPolicyFunc: func(_ context.Context, req *service.GetRotationPolicyRequest) (*service.GetRotationPolicyResponse, error) {
			return &service.GetRotationPolicyResponse{SecretID: req.SecretID, Policy: stored}, nil
		},
	})
	ctx := context.Background()

	err := c.SetRotationPolicy(ctx, &secretsclient.SetRotationPolicyRequest{
		SecretID: "app/db",
		Policy:   &secretsclient.RotationPolicy{Interval: 2 * time.Hour, RetainVersions: 5, RotationLambda: "fn"},
	})
	if err != nil {
		t.Fatalf("SetRotationPolicy: %v", err)
	}
	got, err := c.GetRotationPolicy(ctx, "app/db")
	if err != nil {
		t.Fatalf("GetRotationPolicy: %v", err)
	}
	if got.Enabled || got.Interval != 2*time.Hour || got.RetainVersions != 5 || got.RotationLambda != "fn" {
		t.Errorf("GetRotationPolicy = %+v", got)
	}
}

// TestSecretsHandler_SetRotationPolicy_RefusesWhatTheWireCannotCarry pins
// that SetRotationPolicy over gRPC never acknowledges a policy the server
// would not keep as asked: a fractional-second interval or a retention count
// that is negative or outside int32 is InvalidInput before any RPC
// (go-quicbaas#3439).
func TestSecretsHandler_SetRotationPolicy_RefusesWhatTheWireCannotCarry(t *testing.T) {
	called := false
	c := newSecretsParityClient(t, &mocks.MockSecretsService{
		SetRotationPolicyFunc: func(_ context.Context, req *service.SetRotationPolicyRequest) (*service.SetRotationPolicyResponse, error) {
			called = true
			return &service.SetRotationPolicyResponse{SecretID: req.SecretID, Policy: req.Policy}, nil
		},
	})
	ctx := context.Background()
	set := func(p *secretsclient.RotationPolicy) error {
		return c.SetRotationPolicy(ctx, &secretsclient.SetRotationPolicyRequest{SecretID: "app/db", Policy: p})
	}

	if err := set(&secretsclient.RotationPolicy{Interval: time.Hour, RetainVersions: -1}); !errors.IsInvalidInput(err) {
		t.Errorf("negative RetainVersions: error = %v, want InvalidInput", err)
	}
	if err := set(&secretsclient.RotationPolicy{Interval: 1500 * time.Millisecond}); !errors.IsInvalidInput(err) {
		t.Errorf("1500ms interval: error = %v, want InvalidInput", err)
	}
	if strconv.IntSize == 64 {
		if err := set(&secretsclient.RotationPolicy{Interval: time.Hour, RetainVersions: math.MaxInt32 + 1}); !errors.IsInvalidInput(err) {
			t.Errorf("oversized RetainVersions: error = %v, want InvalidInput", err)
		}
	}
	if called {
		t.Error("a refused policy reached the server")
	}
}

// TestSecretsHandler_TypedNilRequests pins that a typed nil request handed
// straight to the transport is refused with InvalidInput, not a panic.
// TestSecretsHandler_SetRotationPolicy_EnabledIsStored pins that gRPC sends
// an enabled rotation policy to the server as every other transport does,
// and reads it back enabled (go-quicbaas#3439).
func TestSecretsHandler_SetRotationPolicy_EnabledIsStored(t *testing.T) {
	var stored *service.SecretRotationPolicy
	c := newSecretsParityClient(t, &mocks.MockSecretsService{
		SetRotationPolicyFunc: func(_ context.Context, req *service.SetRotationPolicyRequest) (*service.SetRotationPolicyResponse, error) {
			stored = req.Policy
			return &service.SetRotationPolicyResponse{SecretID: req.SecretID, Policy: req.Policy}, nil
		},
		GetRotationPolicyFunc: func(_ context.Context, req *service.GetRotationPolicyRequest) (*service.GetRotationPolicyResponse, error) {
			return &service.GetRotationPolicyResponse{SecretID: req.SecretID, Policy: stored}, nil
		},
	})
	ctx := context.Background()

	if err := c.SetRotationPolicy(ctx, &secretsclient.SetRotationPolicyRequest{
		SecretID: "app/db",
		Policy:   &secretsclient.RotationPolicy{Enabled: true, Interval: time.Hour},
	}); err != nil {
		t.Fatalf("SetRotationPolicy(enabled): %v", err)
	}
	if stored == nil || !stored.Enabled {
		t.Fatalf("server stored %+v, want an enabled policy", stored)
	}
	got, err := c.GetRotationPolicy(ctx, "app/db")
	if err != nil {
		t.Fatalf("GetRotationPolicy: %v", err)
	}
	if !got.Enabled || got.Interval != time.Hour {
		t.Errorf("GetRotationPolicy = %+v, want enabled with a 1h interval", got)
	}
}

func TestSecretsHandler_TypedNilRequests(t *testing.T) {
	h := &secretsHandler{}
	if _, err := h.handleGetVersion(context.Background(), (*secretsclient.GetSecretVersionRequest)(nil)); !errors.IsInvalidInput(err) {
		t.Errorf("handleGetVersion(typed nil) error = %v, want InvalidInput", err)
	}
	if _, err := h.handleSetRotationPolicy(context.Background(), (*secretsclient.SetRotationPolicyRequest)(nil)); !errors.IsInvalidInput(err) {
		t.Errorf("handleSetRotationPolicy(typed nil) error = %v, want InvalidInput", err)
	}
}

// TestSecretsHandler_GetVersion_DisabledIsForbidden pins that the server's
// Forbidden for a disabled version reaches the SDK caller as Forbidden, with
// no payload.
func TestSecretsHandler_GetVersion_DisabledIsForbidden(t *testing.T) {
	c := newSecretsParityClient(t, &mocks.MockSecretsService{
		GetSecretVersionFunc: func(context.Context, *service.GetSecretVersionRequest) (*service.GetSecretVersionResponse, error) {
			return nil, &pkgerrors.QBError{Code: pkgerrors.ErrForbidden, Op: "secrets.GetSecretVersion", Err: stderrors.New("secret is disabled")}
		},
	})
	info, err := c.GetVersion(context.Background(), &secretsclient.GetSecretVersionRequest{SecretID: "app/db", Version: 2})
	if !errors.IsForbidden(err) {
		t.Fatalf("GetVersion error = %v, want Forbidden", err)
	}
	if info != nil {
		t.Errorf("GetVersion of a disabled version returned %+v", info)
	}
}

// TestSecretsHandler_GetVersion_CreatedAtIsTheServers pins that GetVersion
// carries the server's stored creation time, the same on every read.
func TestSecretsHandler_GetVersion_CreatedAtIsTheServers(t *testing.T) {
	created := time.Unix(1_700_000_000, 0)
	c := newSecretsParityClient(t, &mocks.MockSecretsService{
		GetSecretVersionFunc: func(_ context.Context, req *service.GetSecretVersionRequest) (*service.GetSecretVersionResponse, error) {
			return &service.GetSecretVersionResponse{
				Version: &service.SecretVersion{SecretID: req.SecretID, Version: req.Version, Data: []byte("p"), CreatedAt: created},
			}, nil
		},
	})
	for i := 0; i < 2; i++ {
		info, err := c.GetVersion(context.Background(), &secretsclient.GetSecretVersionRequest{SecretID: "app/db", Version: 1})
		if err != nil {
			t.Fatalf("GetVersion: %v", err)
		}
		if !info.CreatedAt.Equal(created) {
			t.Errorf("read %d: CreatedAt = %v, want %v", i, info.CreatedAt, created)
		}
	}
}
