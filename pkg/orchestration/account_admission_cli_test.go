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

package orchestration_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	accountSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// admissionCLIOperator is the subject the command's bearer token names.
const admissionCLIOperator = "operator-7"

// operatorTokenAuthorizer admits one bearer token, issued to the operator in
// the killed node's tenant, and records the permissions it was asked for.
type operatorTokenAuthorizer struct {
	token string

	mu    sync.Mutex
	perms []string
}

func (a *operatorTokenAuthorizer) Authorize(_ context.Context, token, perm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	if token != a.token {
		return nil, &platformtoken.InvalidTokenError{Detail: "signature did not verify"}
	}
	a.mu.Lock()
	a.perms = append(a.perms, perm)
	a.mu.Unlock()
	return &platformtoken.AuthorizedContext{
		Subject: admissionCLIOperator, Username: admissionCLIOperator, TenantID: orchestration.KilledNodeTenant,
	}, nil
}

func (a *operatorTokenAuthorizer) asked() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.perms...)
}

// operatorRBAC is go-qrdb's decision for the test: it allows the operator,
// in the killed node's tenant, to manage agent accounts, and nothing else.
type operatorRBAC struct{}

func (operatorRBAC) Authorize(_ context.Context, id *qrdbsdk.Identity, resource, action string) error {
	if id == nil || id.Subject != admissionCLIOperator || id.TenantID != orchestration.KilledNodeTenant ||
		resource != "agent_accounts" || action != "delete" {
		return &qrdbsdk.PermissionDeniedError{}
	}
	return nil
}

// admissionCLI runs the quicbaas binary against one gRPC address as the
// operator.
type admissionCLI struct {
	binary, home, address, caFile string
}

// run runs the command with args and returns its exit status, stdout and
// stderr. A command still running after a minute fails the test.
func (c *admissionCLI) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	full := append([]string{
		"--transport", "grpc", "--address", c.address, "--tls-ca", c.caFile,
		"--tenant", orchestration.KilledNodeTenant, "--data-dir", filepath.Join(c.home, "data"),
		"--timeout", "20s",
	}, args...)
	cmd := exec.CommandContext(ctx, c.binary, full...)
	cmd.Dir = c.home
	cmd.Stdin = nil
	env := []string{"HOME=" + c.home}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "QUICBAAS_") && !strings.HasPrefix(kv, "HOME=") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("quicbaas %v did not finish: %v", args, ctx.Err())
	}
	code := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("quicbaas %v: %v", args, err)
		}
		code = exitErr.ExitCode()
	}
	return code, stdout.String(), stderr.String()
}

// buildQuicbaas builds the command into dir and returns the binary.
func buildQuicbaas(t *testing.T, dir string) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("module root: %v", err)
	}
	binary := filepath.Join(dir, "quicbaas")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/quicbaas")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/quicbaas: %v\n%s", err, out)
	}
	return binary
}

// loopbackTLS issues a self-signed loopback certificate, writes it as a CA
// file under dir, and returns the server's TLS configuration and the file.
func loopbackTLS(t *testing.T, dir string) (*tls.Config, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	caFile := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}},
		MinVersion:   tls.VersionTLS13,
	}, caFile
}

// serveKilledNodeAccounts serves the real gRPC account server over the
// surviving node of killed, behind the real authorization interceptor, on a
// loopback port until the test ends. Every call holds fixture, so the test
// moves the fixture's clock only between calls.
func serveKilledNodeAccounts(t *testing.T, killed *orchestration.KilledNodeAdmission, authorizer *operatorTokenAuthorizer,
	serverTLS *tls.Config, fixture *sync.Mutex) string {
	t.Helper()
	accounts := service.NewAccountService(orchestration.NewInMemoryAccountStore(), nil)
	orphans, err := orchestration.TurnAdmissionOrphansFrom(killed.NodeB, "account service")
	if err != nil {
		t.Fatalf("TurnAdmissionOrphansFrom: %v", err)
	}
	accounts.(interface {
		SetTurnAdmissionOrphans(orchestration.TurnAdmissionOrphanService)
	}).SetTurnAdmissionOrphans(orphans)

	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	serialized := func(ctx context.Context, req any, _ *grpclib.UnaryServerInfo, handler grpclib.UnaryHandler) (any, error) {
		fixture.Lock()
		defer fixture.Unlock()
		return handler(ctx, req)
	}
	srv := grpclib.NewServer(grpclib.Creds(credentials.NewTLS(serverTLS)), grpclib.ChainUnaryInterceptor(
		grpcapi.UnaryAuthorizationInterceptor(authorizer, grpcapi.WithRBACAuthorizer(operatorRBAC{})), serialized))
	pb.RegisterAccountServiceServer(srv, grpcapi.NewAccountServer(accounts, log))

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		<-served
	})
	return lis.Addr().String()
}

// TestAccountAdmissionCommandClearsTheAdmissionOfAKilledNode kills a node
// mid-turn and clears its admission with the real `quicbaas account admission
// list` and `clear` commands, over the SDK's gRPC transport, against the
// surviving node: refused while the killed node is still present, listed and
// cleared once it is gone, with an audit event naming the operator and the
// admission; the session admits its next turn, and a second clear is not
// found.
func TestAccountAdmissionCommandClearsTheAdmissionOfAKilledNode(t *testing.T) {
	dir := t.TempDir()
	binary := buildQuicbaas(t, dir)

	var fixture sync.Mutex
	killed := orchestration.NewKilledNodeAdmission(t)
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		t.Fatalf("token: %v", err)
	}
	authorizer := &operatorTokenAuthorizer{token: hex.EncodeToString(secret)}
	serverTLS, caFile := loopbackTLS(t, dir)
	address := serveKilledNodeAccounts(t, killed, authorizer, serverTLS, &fixture)

	home := filepath.Join(dir, "home")
	if err := cli.SaveToken(filepath.Join(home, ".quicbaas", "token"), &cli.TokenData{
		AccessToken: authorizer.token, ExpiresAt: time.Now().Add(time.Hour), TokenType: "Bearer",
	}); err != nil {
		t.Fatalf("SaveToken: %v", err)
	}
	cmd := &admissionCLI{binary: binary, home: home, address: address, caFile: caFile}

	list := func() accountSDK.ListOrphanedAdmissionsResponse {
		t.Helper()
		code, stdout, stderr := cmd.run(t, "account", "admission", "list", "--output", "json")
		if code != 0 {
			t.Fatalf("admission list exited %d: %s", code, stderr)
		}
		var resp accountSDK.ListOrphanedAdmissionsResponse
		if err := json.Unmarshal([]byte(stdout), &resp); err != nil {
			t.Fatalf("admission list output %q: %v", stdout, err)
		}
		return resp
	}
	clearArgs := []string{"account", "admission", "clear", orchestration.KilledNodeAccount, orchestration.KilledNodeSession, "--output", "json"}

	// Node A is still present: nothing is orphaned and the clear is refused.
	if resp := list(); resp.Total != 0 || len(resp.Admissions) != 0 {
		t.Fatalf("orphans while node A is present = %+v; want none", resp)
	}
	if code, stdout, stderr := cmd.run(t, clearArgs...); code == 0 || !strings.Contains(stderr, "holder is live") {
		t.Fatalf("clear while node A is present exited %d, stdout %q, stderr %q; want the live holder refusal", code, stdout, stderr)
	}
	fixture.Lock()
	refused := killed.NextTurnRefused()
	killed.ExpirePresence()
	fixture.Unlock()
	if !refused {
		t.Fatal("the session admitted its next turn while the killed node's record stands")
	}

	resp := list()
	if resp.Total != 1 || len(resp.Admissions) != 1 || resp.Admissions[0] == nil {
		t.Fatalf("orphans = %+v; want the killed node's admission", resp)
	}
	listed := *resp.Admissions[0]
	if listed.TenantID != orchestration.KilledNodeTenant || listed.AccountID != orchestration.KilledNodeAccount ||
		listed.SessionID != orchestration.KilledNodeSession || listed.Node != orchestration.KilledNodeName ||
		listed.TurnID != orchestration.KilledNodeTurn || !strings.HasPrefix(listed.Holder, orchestration.KilledNodeName+"#") ||
		listed.AdmittedAt.IsZero() || listed.ExpiresAt.IsZero() {
		t.Fatalf("orphan = %+v, want the admission node A held", listed)
	}

	code, stdout, stderr := cmd.run(t, clearArgs...)
	if code != 0 {
		t.Fatalf("clear exited %d: %s", code, stderr)
	}
	var cleared struct {
		Admission accountSDK.OrphanedAdmission `json:"admission"`
	}
	if err := json.Unmarshal([]byte(stdout), &cleared); err != nil {
		t.Fatalf("clear output %q: %v", stdout, err)
	}
	if !cleared.Admission.AdmittedAt.Equal(listed.AdmittedAt) || !cleared.Admission.ExpiresAt.Equal(listed.ExpiresAt) {
		t.Fatalf("cleared %+v, want the listed admission %+v", cleared.Admission, listed)
	}
	cleared.Admission.AdmittedAt, cleared.Admission.ExpiresAt = listed.AdmittedAt, listed.ExpiresAt
	if cleared.Admission != listed {
		t.Fatalf("cleared %+v, want the listed admission %+v", cleared.Admission, listed)
	}
	if resp := list(); resp.Total != 0 || len(resp.Admissions) != 0 {
		t.Fatalf("orphans after the clear = %+v; want none", resp)
	}
	if code, stdout, stderr := cmd.run(t, clearArgs...); code == 0 || !strings.Contains(stderr, "not found") {
		t.Fatalf("second clear exited %d, stdout %q, stderr %q; want not found", code, stdout, stderr)
	}

	fixture.Lock()
	defer fixture.Unlock()
	events := killed.AuditEvents()
	if len(events) != 2 {
		t.Fatalf("audit events = %+v, want the refusal and the clear", events)
	}
	for i, e := range events {
		if e.Actor != admissionCLIOperator || e.TenantID != orchestration.KilledNodeTenant ||
			e.Resource != orchestration.AuditResourceTurnAdmission || e.Action != orchestration.AuditActionClearOrphan ||
			!strings.HasPrefix(e.ResourceID, "acct-1/sess-1 held by node-a#") || e.Success != (i == 1) {
			t.Fatalf("audit event %d = %+v, want the operator and the admission named", i, e)
		}
	}
	for i, perm := range authorizer.asked() {
		if perm != "agent_accounts:delete" {
			t.Fatalf("permission %d asked = %q, want agent_accounts:delete", i, perm)
		}
	}
	if n := len(authorizer.asked()); n != 6 {
		t.Fatalf("authorized calls = %d, want one per command", n)
	}

	if err := killed.AdmitNextTurn(t); err != nil {
		t.Fatalf("next turn after the clear: %v", err)
	}
}
