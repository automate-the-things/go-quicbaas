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

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/dynamicsecrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/kms"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorageadmin"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/parameterstore"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	sshclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/ssh"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// mcpBodySecret is the secret every tool call of these tests carries in its
// arguments.
const mcpBodySecret = "mcp-body-value"

// secretToolServer is a real MCP server registering every tool of
// bodySecretTools, KV Get and qrdb_barrier_rekey, whose secret is a PIN; it records each call's name and arguments.
type secretToolServer struct {
	mu    sync.Mutex
	calls []string
}

func (s *secretToolServer) handler(t *testing.T) http.Handler {
	t.Helper()
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	record := func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		args, _ := json.Marshal(req.GetArguments())
		s.mu.Lock()
		s.calls = append(s.calls, req.Params.Name+" "+string(args))
		s.mu.Unlock()
		return mcpgo.NewToolResultText(`{"access_token":"tok","ok":true}`), nil
	}
	for name := range bodySecretTools {
		srv.AddTool(mcpgo.NewTool(name), record)
	}
	srv.AddTool(mcpgo.NewTool(ToolName("quicbaas.KV", "Get")), record)
	srv.AddTool(mcpgo.NewTool("qrdb_barrier_rekey"), record)
	return mcpserver.NewStreamableHTTPServer(srv)
}

// sawSecret reports whether a call to tool carried mcpBodySecret.
func (s *secretToolServer) sawSecret(tool string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.calls {
		if strings.HasPrefix(c, tool+" ") && strings.Contains(c, mcpBodySecret) {
			return true
		}
	}
	return false
}

// toolCallFront answers every MCP request with real, except a tools/call
// when redirect is set: that it redirects with status, unless it is the
// same-host hop (query hop=1) a previous redirect sent back here.
type toolCallFront struct {
	real     http.Handler
	status   int
	redirect func(r *http.Request) string
	calls    atomic.Int32
}

func (f *toolCallFront) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	isCall := bytes.Contains(body, []byte(`"tools/call"`))
	if isCall {
		f.calls.Add(1)
	}
	if r.URL.Query().Get("hop") != "" {
		r.URL.RawQuery = ""
	} else if isCall && f.redirect != nil {
		http.Redirect(w, r, f.redirect(r), f.status)
		return
	}
	f.real.ServeHTTP(w, r)
}

// countingTarget counts every request it receives.
func countingTarget(n *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusOK)
	}
}

func newBodySecretTransport(t *testing.T, srv *httptest.Server, opts ...Option) *Transport {
	t.Helper()
	if srv.TLS != nil {
		opts = append([]Option{WithHTTPClient(srv.Client())}, opts...)
	}
	tr, err := New(&transport.Config{Address: srv.URL, Timeout: 5 * time.Second, MaxRetries: 3, RetryBackoff: time.Millisecond}, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

// callSecretTool calls tool with a secret argument through callTool, or
// through callToolText for the credential tools.
func callSecretTool(tr *Transport, tool string) error {
	ctx := context.Background()
	if err := tr.ensureInitialized(ctx); err != nil {
		return err
	}
	args := map[string]interface{}{"secret": mcpBodySecret}
	if strings.HasPrefix(tool, "qrdb_credential_") {
		_, err := tr.callToolText(ctx, tool, args)
		return err
	}
	_, err := tr.callTool(ctx, tool, args)
	return err
}

func assertMCPRefused(t *testing.T, err, sentinel error) {
	t.Helper()
	if !stderrors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	if got := errors.Code(err); got != errors.CodeForbidden {
		t.Fatalf("code = %v, want CodeForbidden: %v", got, err)
	}
	if strings.Contains(err.Error(), mcpBodySecret) {
		t.Fatalf("the refusal names the secret: %v", err)
	}
}

// bodySecretCase is one of the five cases every secret-carrying call runs
// under. run returns the error of the call and checks what the servers saw.
type bodySecretCase struct {
	name string
	run  func(t *testing.T, call func(*Transport) error, tool string)
}

func bodySecretCases() []bodySecretCase {
	var cases []bodySecretCase
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		status := status
		cases = append(cases,
			bodySecretCase{name: "https to http " + http.StatusText(status), run: func(t *testing.T, call func(*Transport) error, _ string) {
				var hits atomic.Int32
				target := httptest.NewServer(countingTarget(&hits))
				defer target.Close()
				st := &secretToolServer{}
				front := httptest.NewTLSServer(&toolCallFront{real: st.handler(t), status: status,
					redirect: func(r *http.Request) string { return target.URL + r.URL.RequestURI() }})
				defer front.Close()
				err := call(newBodySecretTransport(t, front))
				assertMCPRefused(t, err, transport.ErrInsecureRedirect)
				if n := hits.Load(); n != 0 {
					t.Fatalf("the http target received %d requests, want 0", n)
				}
			}},
			bodySecretCase{name: "other https host " + http.StatusText(status), run: func(t *testing.T, call func(*Transport) error, _ string) {
				var hits atomic.Int32
				other := httptest.NewTLSServer(countingTarget(&hits))
				defer other.Close()
				st := &secretToolServer{}
				front := httptest.NewTLSServer(&toolCallFront{real: st.handler(t), status: status,
					redirect: func(r *http.Request) string { return other.URL + r.URL.RequestURI() }})
				defer front.Close()
				err := call(newBodySecretTransport(t, front))
				assertMCPRefused(t, err, transport.ErrInsecureRedirect)
				if n := hits.Load(); n != 0 {
					t.Fatalf("the other host received %d requests, want 0", n)
				}
			}},
		)
	}
	cases = append(cases,
		bodySecretCase{name: "plain http without opt-in", run: func(t *testing.T, call func(*Transport) error, _ string) {
			st := &secretToolServer{}
			front := &toolCallFront{real: st.handler(t)}
			srv := httptest.NewServer(front)
			defer srv.Close()
			err := call(newBodySecretTransport(t, srv))
			assertMCPRefused(t, err, ErrPlaintextBearer)
			if n := front.calls.Load(); n != 0 {
				t.Fatalf("the server received %d tools/call requests, want 0", n)
			}
		}},
		bodySecretCase{name: "plain http with opt-in", run: func(t *testing.T, call func(*Transport) error, tool string) {
			st := &secretToolServer{}
			srv := httptest.NewServer(&toolCallFront{real: st.handler(t)})
			defer srv.Close()
			if err := call(newBodySecretTransport(t, srv, WithInsecurePlaintextCredentials())); err != nil {
				t.Fatalf("call: %v", err)
			}
			if !st.sawSecret(tool) {
				t.Fatalf("the server did not receive the secret for %s", tool)
			}
		}},
		bodySecretCase{name: "same host https 307 followed", run: func(t *testing.T, call func(*Transport) error, tool string) {
			st := &secretToolServer{}
			front := &toolCallFront{real: st.handler(t), status: http.StatusTemporaryRedirect}
			srv := httptest.NewTLSServer(front)
			defer srv.Close()
			front.redirect = func(r *http.Request) string { return srv.URL + r.URL.Path + "?hop=1" }
			if err := call(newBodySecretTransport(t, srv)); err != nil {
				t.Fatalf("call: %v", err)
			}
			if !st.sawSecret(tool) {
				t.Fatalf("the redirect target did not receive the secret for %s", tool)
			}
		}},
	)
	return cases
}

func sortedBodySecretTools() []string {
	names := make([]string, 0, len(bodySecretTools))
	for name := range bodySecretTools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// TestBodySecretTools_MCP pins that an MCP tool call whose secret is in its
// arguments, with no bearer configured, gets the refusals of a credential
// header: no redirect to http or another host, no plaintext without the
// opt-in, and no retry of a refusal (#3153).
func TestBodySecretTools_MCP(t *testing.T) {
	for _, tool := range sortedBodySecretTools() {
		tool := tool
		t.Run(tool, func(t *testing.T) {
			for _, c := range bodySecretCases() {
				t.Run(c.name, func(t *testing.T) {
					c.run(t, func(tr *Transport) error { return callSecretTool(tr, tool) }, tool)
				})
			}
		})
	}

	t.Run("a refused Request is attempted once", func(t *testing.T) {
		var hits atomic.Int32
		target := httptest.NewServer(countingTarget(&hits))
		defer target.Close()
		st := &secretToolServer{}
		front := &toolCallFront{real: st.handler(t), status: http.StatusTemporaryRedirect,
			redirect: func(r *http.Request) string { return target.URL + r.URL.RequestURI() }}
		srv := httptest.NewTLSServer(front)
		defer srv.Close()
		tr := newBodySecretTransport(t, srv)
		_, err := tr.Request(context.Background(), "quicbaas.IAM.MFA", "VerifyMFAChallenge",
			map[string]interface{}{"tenant_id": "t1", "user_id": "u1", "challenge_id": "c1", "code": mcpBodySecret})
		assertMCPRefused(t, err, transport.ErrInsecureRedirect)
		if n := front.calls.Load(); n != 1 {
			t.Fatalf("tools/call attempts = %d, want 1 (a refusal is not retried)", n)
		}
		if n := hits.Load(); n != 0 {
			t.Fatalf("the http target received %d requests, want 0", n)
		}
	})

	t.Run("the set", func(t *testing.T) {
		sdkCalls := map[string][]string{
			"quicbaas.Auth": {"Login", "FinishLogin", "RefreshToken", "ValidateToken", "IntrospectToken",
				"Logout", "HandleFederatedCallback"},
			"quicbaas.IAM.MFA":            {"CompleteMFAEnrollment", "BeginMFAChallenge", "VerifyMFAChallenge", "VerifyBackupCode", "CompleteEnrollment", "BeginChallenge", "VerifyChallenge"},
			"quicbaas.IAM.Identity":       {"LinkIdentity"},
			"quicbaas.IAM.Federation":     {"CreateProvider", "UpdateProvider", "HandleCallback", "LinkAccount"},
			"quicbaas.IAM.Invite":         {"GetInvite", "ActivateFIDO2Begin", "ActivateFIDO2Finish", "ActivatePIV"},
			"quicbaas.Secrets":            {"Store", "Rotate"},
			"quicbaas.ParameterStore":     {"SetParameter", "SetParameters"},
			"quicbaas.Account":            {"Create", "RotateCredential"},
			"quicbaas.SSH":                {"ImportKey"},
			"quicbaas.KMS":                {"ImportKey"},
			"quicbaas.DynamicSecrets":     {"CreateRole"},
			"quicbaas.ObjectStorageAdmin": {"CreateBackend", "UpdateBackend"},
		}
		for service, methods := range sdkCalls {
			for _, method := range methods {
				if !bodySecretTools[ToolName(service, method)] {
					t.Errorf("%s %s (%s) is not in bodySecretTools", service, method, ToolName(service, method))
				}
			}
		}
		for _, name := range []string{
			"quicbaas_login",
			fido2MethodTools["FinishAuthentication"], fido2MethodTools["FinishRegistration"],
			"qrdb_barrier_initialize", "qrdb_barrier_unseal", "qrdb_barrier_shamir_unseal_share",
			"qrdb_barrier_shamir_unseal_shares", "qrdb_barrier_recovery_recover", "qrdb_barrier_root_token",
			"qrdb_barrier_enable_encryption", "qrdb_barrier_share_claim_complete",
			"qrdb_barrier_recovery_share_claim_complete", "qrdb_ceremony_submit_unseal_share",
			"qrdb_ceremony_complete_claim_share", "qrdb_ceremony_claim_share_complete",
			"qrdb_credential_submit", "qrdb_credential_store", "qrdb_credential_rotate",
			"qrdb_barrier_shamir_seal_vote", "qrdb_barrier_shamir_initialize",
			"qrdb_ceremony_enroll_external_officer",
			"quicbaas_logout", "quicbaas_secrets_store", "quicbaas_secrets_rotate",
			"quicbaas_kms_import_key",
			derivedToolName(pb.AccountService_CreateAccount_FullMethodName),
			derivedToolName(pb.AccountService_RotateAccountCredential_FullMethodName),
			derivedToolName(pb.SSHService_ImportSSHKey_FullMethodName),
			derivedToolName(pb.DynamicSecretsService_CreateRole_FullMethodName),
			derivedToolName(pb.ObjectStorageAdmin_CreateBackend_FullMethodName),
			derivedToolName(pb.ObjectStorageAdmin_UpdateBackend_FullMethodName),
			derivedToolName(pb.ParameterStore_SetParameter_FullMethodName),
			derivedToolName(pb.ParameterStore_SetParameters_FullMethodName),
		} {
			if name == "" || !bodySecretTools[name] {
				t.Errorf("%q is not in bodySecretTools", name)
			}
		}
		kvGet := ToolName("quicbaas.KV", "Get")
		if bodySecretTools[kvGet] {
			t.Fatalf("%s is in bodySecretTools", kvGet)
		}
		st := &secretToolServer{}
		srv := httptest.NewServer(&toolCallFront{real: st.handler(t)})
		defer srv.Close()
		if err := callSecretTool(newBodySecretTransport(t, srv), kvGet); err != nil {
			t.Fatalf("KV Get over plain http without the opt-in: %v", err)
		}
		if !st.sawSecret(kvGet) {
			t.Fatal("KV Get did not reach the server")
		}
	})
}

// TestBodySecretTools_AuthenticateLogin pins that a transport built
// WithCredentials never sends the password, whatever the server's scheme and
// the plaintext opt-in: the login is refused before any tool call.
func TestBodySecretTools_AuthenticateLogin(t *testing.T) {
	for name, tc := range map[string]struct {
		start func(http.Handler) *httptest.Server
		opts  []Option
	}{
		"https":                     {httptest.NewTLSServer, nil},
		"plain http without opt-in": {httptest.NewServer, nil},
		"plain http with opt-in":    {httptest.NewServer, []Option{WithInsecurePlaintextCredentials()}},
	} {
		t.Run(name, func(t *testing.T) {
			st := &secretToolServer{}
			front := &toolCallFront{real: st.handler(t)}
			srv := tc.start(front)
			defer srv.Close()
			tr := newBodySecretTransport(t, srv, append(tc.opts, WithCredentials("alice", mcpBodySecret))...)
			ctx := context.Background()
			if err := tr.ensureInitialized(ctx); err != nil {
				t.Fatalf("ensureInitialized: %v", err)
			}
			err := tr.ensureAuthenticated(ctx)
			if !errors.IsPasswordLoginUnsupported(err) {
				t.Fatalf("err = %v, want a PasswordLoginUnsupportedError", err)
			}
			if strings.Contains(err.Error(), mcpBodySecret) {
				t.Fatalf("the refusal names the secret: %v", err)
			}
			if n := front.calls.Load(); n != 0 {
				t.Fatalf("the server received %d tools/call requests, want 0", n)
			}
		})
	}
}

// TestBodySecretTools_CallRPC pins that a raw tools/call whose arguments
// carry a secret gets the refusals of a typed tool call, that a raw call
// without one keeps working over plain http, and that the params reach the
// server as the caller gave them (#3153).
func TestBodySecretTools_CallRPC(t *testing.T) {
	rawCall := func(params string) func(*Transport) error {
		return func(tr *Transport) error {
			ctx := context.Background()
			if _, err := tr.CallRPC(ctx, "initialize", rpcInitializeParams(t)); err != nil {
				return err
			}
			_, err := tr.CallRPC(ctx, "tools/call", json.RawMessage(params))
			return err
		}
	}
	for tool, arg := range map[string]string{
		"quicbaas_login":                 "password",
		"qrdb_barrier_shamir_initialize": "passphrase",
		"qrdb_barrier_rekey":             "so_pin",
	} {
		t.Run(tool, func(t *testing.T) {
			params := `{"name":"` + tool + `","arguments":{"` + arg + `":"` + mcpBodySecret + `"}}`
			for _, c := range bodySecretCases() {
				t.Run(c.name, func(t *testing.T) { c.run(t, rawCall(params), tool) })
			}
		})
	}

	for name, params := range map[string]string{
		"user PIN argument":           `{"name":"qrdb_barrier_rekey","arguments":{"user_pin":"` + mcpBodySecret + `"}}`,
		"protojson SO PIN argument":   `{"name":"qrdb_barrier_rekey","arguments":{"soPin":"` + mcpBodySecret + `"}}`,
		"upper case SO PIN argument":  `{"name":"qrdb_barrier_rekey","arguments":{"SO_PIN":"` + mcpBodySecret + `"}}`,
		"mixed case password":         `{"name":"qrdb_barrier_rekey","arguments":{"PassWord":"` + mcpBodySecret + `"}}`,
		"derived refresh token":       `{"name":"qrdb_barrier_rekey","arguments":{"refreshToken":"` + mcpBodySecret + `"}}`,
		"params are an array":         `["` + mcpBodySecret + `"]`,
		"arguments are not an object": `{"name":"quicbaas_kv_get","arguments":"` + mcpBodySecret + `"}`,
	} {
		t.Run(name+" is refused over plain http", func(t *testing.T) {
			front := &toolCallFront{real: (&secretToolServer{}).handler(t)}
			srv := httptest.NewServer(front)
			defer srv.Close()
			assertMCPRefused(t, rawCall(params)(newBodySecretTransport(t, srv)), ErrPlaintextBearer)
			if n := front.calls.Load(); n != 0 {
				t.Fatalf("the server received %d tools/call requests, want 0", n)
			}
		})
	}

	t.Run("calls without a secret pass over plain http", func(t *testing.T) {
		st := &secretToolServer{}
		srv := httptest.NewServer(st.handler(t))
		defer srv.Close()
		tr := newBodySecretTransport(t, srv)
		if err := rawCall(`{"name":"quicbaas_kv_get","arguments":{"id":"` + mcpBodySecret + `"}}`)(tr); err != nil {
			t.Fatalf("quicbaas_kv_get: %v", err)
		}
		if !st.sawSecret("quicbaas_kv_get") {
			t.Fatal("quicbaas_kv_get did not reach the server")
		}
		if _, err := tr.CallRPC(context.Background(), "tools/list", nil); err != nil {
			t.Fatalf("tools/list: %v", err)
		}
	})

	t.Run("params reach the server unchanged", func(t *testing.T) {
		const params = `{"zeta":[1,2],"name":"quicbaas_login","arguments":{"password":"` + mcpBodySecret +
			`","big":9007199254740993},"extra":{"b":1,"a":2}}`
		real := (&secretToolServer{}).handler(t)
		var got atomic.Value
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			var msg struct {
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(body, &msg) == nil && msg.Method == "tools/call" {
				got.Store(string(msg.Params))
			}
			real.ServeHTTP(w, r)
		}))
		defer srv.Close()
		if err := rawCall(params)(newBodySecretTransport(t, srv, WithInsecurePlaintextCredentials())); err != nil {
			t.Fatalf("CallRPC: %v", err)
		}
		if got.Load() != params {
			t.Fatalf("the server received params %v, want %s", got.Load(), params)
		}
	})
}

// TestBodySecretMethods_MCP pins that the public SDK methods whose secret is
// only in the tool arguments are refused over plain http before the tool
// call is sent, with the request types their clients send (#3153).
func TestBodySecretMethods_MCP(t *testing.T) {
	secret := []byte(mcpBodySecret)
	config := map[string]string{"password": mcpBodySecret}
	credential := &account.Credential{AccessToken: mcpBodySecret}
	parameter := &parameterstore.SetParameterRequest{Path: "/app/value", Value: secret}
	request := func(service, method string, req interface{}) func(*Transport) error {
		return func(tr *Transport) error {
			_, err := tr.Request(context.Background(), service, method, req)
			return err
		}
	}
	calls := []struct {
		name string
		call func(*Transport) error
	}{
		{"Auth Logout", request("quicbaas.Auth", "Logout", &service.LogoutRequest{AccessToken: mcpBodySecret})},
		{"Secrets Store", request("quicbaas.Secrets", "Store", &secrets.StoreSecretRequest{Path: "app/value", Raw: secret})},
		{"Secrets Rotate", request("quicbaas.Secrets", "Rotate", &secrets.RotateSecretRequest{SecretID: "s1", NewData: secret})},
		{"Account Create", request("quicbaas.Account", "Create", &account.CreateAccountRequest{
			TenantID: "t1", Provider: "claude", Credential: credential})},
		{"Account RotateCredential", request("quicbaas.Account", "RotateCredential", &account.RotateCredentialRequest{
			TenantID: "t1", AccountID: "a1", Credential: credential})},
		{"SSH ImportKey", request(sshclient.ServiceName, sshclient.MethodImportKey, &sshclient.ImportKeyRequest{
			Scope: "user", Owner: "alice", Name: "laptop", PEM: secret})},
		{"KMS ImportKey", request("quicbaas.KMS", "ImportKey", &kms.ImportKeyRequest{Name: "k1", KeyMaterial: secret})},
		{"DynamicSecrets CreateRole", request("quicbaas.DynamicSecrets", "CreateRole", &dynamicsecrets.CreateRoleRequest{
			Name: "r1", GeneratorType: "postgres", Config: config})},
		{"ObjectStorageAdmin CreateBackend", request("quicbaas.ObjectStorageAdmin", "CreateBackend",
			&objectstorageadmin.CreateBackendRequest{Name: "b1", Config: config})},
		{"ObjectStorageAdmin UpdateBackend", request("quicbaas.ObjectStorageAdmin", "UpdateBackend",
			&objectstorageadmin.UpdateBackendRequest{Name: "b1", Config: config})},
		{"ParameterStore SetParameter", request("quicbaas.ParameterStore", "SetParameter", parameter)},
		{"ParameterStore SetParameters", request("quicbaas.ParameterStore", "SetParameters",
			&parameterstore.SetParametersRequest{Parameters: []*parameterstore.SetParameterRequest{parameter}})},
	}
	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			front := &toolCallFront{real: (&secretToolServer{}).handler(t)}
			srv := httptest.NewServer(front)
			defer srv.Close()
			assertMCPRefused(t, c.call(newBodySecretTransport(t, srv)), ErrPlaintextBearer)
			if n := front.calls.Load(); n != 0 {
				t.Fatalf("the server received %d tools/call requests, want 0", n)
			}
		})
	}
}
