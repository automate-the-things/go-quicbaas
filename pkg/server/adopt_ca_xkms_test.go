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

package server

import (
	"context"
	"encoding/pem"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-xkms/pkg/api/grpc/proto/xkmsv1"
	xkmstransport "github.com/jeremyhahn/go-xkms/pkg/api/transport"
	"github.com/jeremyhahn/go-xkms/pkg/ca/provider"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// capturedGRPCServices records the gRPC services a module registers, so a
// test calls a method through the module's own generated handler.
type capturedGRPCServices map[string]struct {
	desc *grpc.ServiceDesc
	impl any
}

// RegisterService records desc and impl.
func (c capturedGRPCServices) RegisterService(desc *grpc.ServiceDesc, impl any) {
	c[desc.ServiceName] = struct {
		desc *grpc.ServiceDesc
		impl any
	}{desc, impl}
}

// call invokes service/method through its registered handler with req.
func (c capturedGRPCServices) call(t *testing.T, service, method string, req proto.Message) (any, error) {
	t.Helper()
	svc, ok := c[service]
	require.True(t, ok, "module registers %s", service)
	for _, m := range svc.desc.Methods {
		if m.MethodName == method {
			return m.Handler(svc.impl, context.Background(), func(v any) error {
				proto.Merge(v.(proto.Message), req)
				return nil
			}, nil)
		}
	}
	t.Fatalf("%s has no method %s", service, method)
	return nil, nil
}

// TestAdoptCA_InstallsTheCAOnTheXKMSService proves the adopted CA reaches the
// global XKMS service: the TCP KeystoreService installs its CA servicer from
// that service, so without it the CA RPCs never reach the server's CA.
func TestAdoptCA_InstallsTheCAOnTheXKMSService(t *testing.T) {
	initOIDCSigningDefault(t)
	t.Cleanup(dbxkms.Reset)

	srv := &Server{config: &config.Config{}}
	srv.adoptCA(newRealSoftwareCA(t))

	svc, err := xkmssdk.Get()
	require.NoError(t, err)
	require.NotNil(t, svc.CA(), "adoptCA must install the CA on the XKMS service")
}

// TestXKMSModuleService_NilUntilCASettled: the xkms service module resolves
// no service until the startup CA step has settled, so it cannot memoize a
// keystore without the CA.
func TestXKMSModuleService_NilUntilCASettled(t *testing.T) {
	initOIDCSigningDefault(t)
	t.Cleanup(dbxkms.Reset)

	srv := &Server{config: &config.Config{}}
	_, err := xkmssdk.Get()
	require.NoError(t, err, "the XKMS service is initialized")
	require.Nil(t, srv.xkmsServiceForModule(), "no service before the CA has settled")

	srv.adoptCA(newRealSoftwareCA(t))
	srv.caSettled.Store(true)

	svc := srv.xkmsServiceForModule()
	require.NotNil(t, svc, "the service resolves once the CA has settled")
	require.NotNil(t, svc.CA())
}

// TestXKMSModule_SignsAfterLateCAAdoption: a KeystoreService call that
// arrives before the CA is adopted is told to retry, and does not leave the
// module serving a CA-less keystore after adoption.
func TestXKMSModule_SignsAfterLateCAAdoption(t *testing.T) {
	initOIDCSigningDefault(t)
	t.Cleanup(dbxkms.Reset)

	srv := &Server{config: &config.Config{}}
	module, err := xkmssdk.NewServiceModule(
		srv.xkmsServiceForModule,
		xkmssdk.WithServiceModuleQRDBClient(srv.GetQRDBNodeClient),
		xkmssdk.WithServiceModuleSession(&xkmssdk.ServiceModuleSessionOptions{}),
	)
	require.NoError(t, err)
	services := capturedGRPCServices{}
	module.RegisterGRPC(services)

	_, err = services.call(t, "xkms.v1.KeystoreService", "GetCACertificate", &xkmsv1.GetCACertificateRequest{})
	require.Error(t, err)
	require.Equal(t, codes.Unavailable, status.Code(err), "an early caller is told to retry: %v", err)

	srv.adoptCA(newRealSoftwareCA(t))
	srv.caSettled.Store(true)

	resp, err := services.call(t, "xkms.v1.KeystoreService", "GetCACertificate", &xkmsv1.GetCACertificateRequest{})
	require.NoError(t, err, "the module serves the CA adopted after the early call")
	got, ok := resp.(*xkmsv1.GetCACertificateResponse)
	require.True(t, ok, "got %T", resp)
	require.NotEmpty(t, got.CertificatePem)
	require.True(t, got.IsCa)
}

// TestXKMSModule_FollowsACARotation: the KeystoreService the module serves
// answers with the CA the node adopted last, not the one it was first called
// under.
func TestXKMSModule_FollowsACARotation(t *testing.T) {
	initOIDCSigningDefault(t)
	t.Cleanup(dbxkms.Reset)

	srv := &Server{config: &config.Config{}}
	module, err := xkmssdk.NewServiceModule(
		srv.xkmsServiceForModule,
		xkmssdk.WithServiceModuleQRDBClient(srv.GetQRDBNodeClient),
		xkmssdk.WithServiceModuleSession(&xkmssdk.ServiceModuleSessionOptions{}),
	)
	require.NoError(t, err)
	services := capturedGRPCServices{}
	module.RegisterGRPC(services)
	served := func() string {
		t.Helper()
		resp, err := services.call(t, "xkms.v1.KeystoreService", "GetCACertificate", &xkmsv1.GetCACertificateRequest{})
		require.NoError(t, err)
		got, ok := resp.(*xkmsv1.GetCACertificateResponse)
		require.True(t, ok, "got %T", resp)
		return strings.TrimSpace(string(got.CertificatePem))
	}
	current := func() string {
		t.Helper()
		cert, err := srv.CA().CACertificate()
		require.NoError(t, err)
		return strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})))
	}

	srv.adoptCA(newRealSoftwareCA(t))
	srv.caSettled.Store(true)
	first := current()
	require.Equal(t, first, served())

	srv.adoptCA(newRealSoftwareCA(t))
	require.NotEqual(t, first, current(), "the fixture CAs differ")
	require.Equal(t, current(), served(), "the KeystoreService still serves the replaced CA")
}

// TestAdoptCA_NonProviderCALeavesNoReplacedCA: a CA the XKMS service cannot
// issue through replaces the bound one all the same: the service is left with
// no CA, never with the replaced one.
func TestAdoptCA_NonProviderCALeavesNoReplacedCA(t *testing.T) {
	initOIDCSigningDefault(t)
	t.Cleanup(dbxkms.Reset)

	srv := &Server{config: &config.Config{}}
	srv.adoptCA(newRealSoftwareCA(t))
	svc, err := xkmssdk.Get()
	require.NoError(t, err)
	require.NotNil(t, svc.CA())

	srv.adoptCA(newFakeTrustedCA(t))
	require.Nil(t, svc.CA(), "the XKMS service still issues through the replaced CA")
}

// TestAdoptCA_NonProviderCALeavesAnotherServersBinding: the XKMS service is
// shared by every server in the process. A server that never bound a CA to it
// and adopts one the service cannot issue through leaves the CA another server
// bound in place.
func TestAdoptCA_NonProviderCALeavesAnotherServersBinding(t *testing.T) {
	initOIDCSigningDefault(t)
	t.Cleanup(dbxkms.Reset)

	bound := newRealSoftwareCA(t)
	srvA := &Server{config: &config.Config{}}
	srvA.adoptCA(bound)
	svc, err := xkmssdk.Get()
	require.NoError(t, err)

	srvB := &Server{config: &config.Config{}}
	srvB.adoptCA(newFakeTrustedCA(t))

	held, ok := svc.CA().(interface{ Unwrap() provider.CA })
	require.True(t, ok, "the XKMS service holds %T, not the CA the first server bound", svc.CA())
	require.Same(t, bound, held.Unwrap(), "the XKMS service holds another CA than the one the first server bound")
}

// TestAdoptCA_ConcurrentRotationsAgreeOnOneCA: whatever order rotations made
// at the same time finish in, every holder of the CA ends on the one the node
// adopted last. The CA adapter (certificate service, MCP), the XKMS service
// (KeystoreService) and the TrustedCA facade are each compared with it.
func TestAdoptCA_ConcurrentRotationsAgreeOnOneCA(t *testing.T) {
	initOIDCSigningDefault(t)
	t.Cleanup(dbxkms.Reset)
	svc, err := xkmssdk.Get()
	require.NoError(t, err)

	srv := &Server{config: &config.Config{}, caAdapter: newPendingCAServiceAdapter()}
	cas := make([]xkmssdk.TrustedCA, 8)
	for i := range cas {
		cas[i] = newRealSoftwareCA(t)
	}
	srv.adoptCA(cas[0])
	facade := srv.trustedCAService()
	require.NotNil(t, facade)

	for round := range 200 {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, ca := range cas {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				srv.adoptCA(ca)
			}()
		}
		close(start)
		wg.Wait()

		current := srv.CA()
		require.Same(t, current, srv.caAdapter.getCA(), "round %d: the CA adapter holds a replaced CA", round)
		bound, ok := svc.CA().(interface{ Unwrap() provider.CA })
		require.True(t, ok, "the XKMS service holds %T", svc.CA())
		require.Same(t, current, bound.Unwrap(), "round %d: the XKMS service holds a replaced CA", round)
		cert, err := current.CACertificate()
		require.NoError(t, err)
		served, err := facade.GetCACertificate(context.Background(), &xkmstransport.GetCACertificateRequest{})
		require.NoError(t, err)
		block, _ := pem.Decode([]byte(served.CertificatePEM))
		require.NotNil(t, block)
		require.Equal(t, cert.Raw, block.Bytes, "round %d: the facade serves a replaced CA", round)
	}
}
