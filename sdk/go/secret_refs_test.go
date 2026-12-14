// Copyright 2026 Jeremy Hahn
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package quicbaas

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
)

var errSecretRefNotFound = errors.New("secret not found")

// secretRefStubClient implements only GetWithBytes and Ensure; any other
// method panics through the nil embedded interface.
type secretRefStubClient struct {
	SecretsClient
	stored    map[string][]byte
	ensureReq *secrets.EnsureSecretRequest
	ensured   []byte
	// ensureNilResp makes Ensure answer a nil response with no error.
	ensureNilResp bool
}

func (s *secretRefStubClient) GetWithBytes(_ context.Context, path, field string, fn func([]byte) error, _ ...secrets.GetOption) error {
	if field != "" {
		return errors.New("unexpected field " + field)
	}
	b, ok := s.stored[path]
	if !ok {
		return errSecretRefNotFound
	}
	return fn(b)
}

func (s *secretRefStubClient) Ensure(_ context.Context, req *secrets.EnsureSecretRequest) (*secrets.EnsureSecretResponse, error) {
	s.ensureReq = req
	if s.ensureNilResp {
		return nil, nil
	}
	return &secrets.EnsureSecretResponse{Path: req.Path, Data: s.ensured}, nil
}

func TestSecretResolverRegistry_KMSReadsStoredBytes(t *testing.T) {
	stub := &secretRefStubClient{stored: map[string][]byte{"app/db/password": []byte("s3cret")}}
	reg := NewSecretResolverRegistry(stub)
	v, err := reg.Resolve(context.Background(), "kms://app/db/password")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := v.String(); got != "s3cret" {
		t.Fatalf("value = %q, want %q", got, "s3cret")
	}
}

// TestSecretResolverRegistry_KMSWipesIntermediateCopy checks that the copy
// the SDK takes of a borrowed payload is zeroed once the SecretValue holds
// its own copy, so Clear leaves no plaintext behind.
func TestSecretResolverRegistry_KMSWipesIntermediateCopy(t *testing.T) {
	var bufs [][]byte
	orig := newSecretRefBuf
	newSecretRefBuf = func(n int) []byte {
		b := orig(n)
		bufs = append(bufs, b)
		return b
	}
	t.Cleanup(func() { newSecretRefBuf = orig })

	stub := &secretRefStubClient{stored: map[string][]byte{"app/db/password": []byte("s3cret")}}
	reg := NewSecretResolverRegistry(stub)
	v, err := reg.Resolve(context.Background(), "kms://app/db/password")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(bufs) != 1 {
		t.Errorf("buffers allocated = %d, want 1", len(bufs))
	}
	for i, b := range bufs {
		if len(b) != 6 {
			t.Errorf("buffer %d length = %d, want 6", i, len(b))
		}
		for _, c := range b {
			if c != 0 {
				t.Errorf("buffer %d = %q, want all zero bytes", i, b)
				break
			}
		}
	}
	if got := v.String(); got != "s3cret" {
		t.Errorf("value = %q, want %q", got, "s3cret")
	}
	if got := string(stub.stored["app/db/password"]); got != "s3cret" {
		t.Errorf("stored payload = %q, want %q", got, "s3cret")
	}
	v.Clear()
}

func TestSecretResolverRegistry_KMSEnsure(t *testing.T) {
	stub := &secretRefStubClient{ensured: []byte("ZW5zdXJlZA==")}
	reg := NewSecretResolverRegistry(stub)
	v, err := reg.Resolve(context.Background(), "kms://app/token?ensure=true&len=32&enc=base64")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if stub.ensureReq == nil {
		t.Fatal("Ensure was not called")
	}
	if stub.ensureReq.Path != "app/token" || stub.ensureReq.Length != 32 || stub.ensureReq.Encoding != "base64" {
		t.Fatalf("Ensure request = %+v", *stub.ensureReq)
	}
	if got := v.String(); got != "ZW5zdXJlZA==" {
		t.Fatalf("value = %q, want %q", got, "ZW5zdXJlZA==")
	}
}

// TestSecretResolverRegistry_KMSEnsure_NoDataRefused proves an ensure that
// answers a nil response, or a response without data, fails the resolve and
// never yields an empty credential.
func TestSecretResolverRegistry_KMSEnsure_NoDataRefused(t *testing.T) {
	cases := map[string]*secretRefStubClient{
		"nil response": {ensureNilResp: true},
		"empty data":   {ensured: []byte{}},
		"nil data":     {},
	}
	for name, stub := range cases {
		t.Run(name, func(t *testing.T) {
			reg := NewSecretResolverRegistry(stub)
			v, err := reg.Resolve(context.Background(), "kms://app/token?ensure=true&len=32&enc=base64")
			if err == nil {
				t.Fatalf("Resolve succeeded with value %v, want an error", v)
			}
			if v != nil {
				t.Fatalf("Resolve returned value %v alongside error %v, want none", v, err)
			}
			if stub.ensureReq == nil {
				t.Fatal("Ensure was not called")
			}
		})
	}
}

// TestSecretResolverRegistry_KMSEnsureWipesTheReturnedBytes checks that the
// bytes EnsureSecret hands back are zeroed once the value is resolved, as a
// stored secret's are.
func TestSecretResolverRegistry_KMSEnsureWipesTheReturnedBytes(t *testing.T) {
	stub := &secretRefStubClient{ensured: []byte("ZW5zdXJlZA==")}
	reg := NewSecretResolverRegistry(stub)
	v, err := reg.Resolve(context.Background(), "kms://app/token?ensure=true&len=32&enc=base64")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := v.String(); got != "ZW5zdXJlZA==" {
		t.Fatalf("value = %q, want %q", got, "ZW5zdXJlZA==")
	}
	for i, b := range stub.ensured {
		if b != 0 {
			t.Fatalf("ensured byte %d = %#x after resolve, want it wiped", i, b)
		}
	}
}

func TestSecretResolverRegistry_MissingSecretErrors(t *testing.T) {
	stub := &secretRefStubClient{stored: map[string][]byte{}}
	reg := NewSecretResolverRegistry(stub)
	_, err := reg.Resolve(context.Background(), "kms://app/missing")
	if err == nil {
		t.Fatal("Resolve of a missing secret returned no error")
	}
	// LocalKMSResolver reports the failure without wrapping the client's
	// error, so the test checks that the error names the reference.
	if !strings.Contains(err.Error(), "kms://app/missing") {
		t.Fatalf("error %v does not name the reference", err)
	}
}

func TestSecretResolverRegistry_LiteralVerbatim(t *testing.T) {
	reg := NewSecretResolverRegistry(&secretRefStubClient{})
	v, err := reg.Resolve(context.Background(), "plain-value")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := v.String(); got != "plain-value" {
		t.Fatalf("value = %q, want %q", got, "plain-value")
	}
}

// TestSecretResolverRegistry_EmptyKMSPathErrors proves the bare kms:// is an
// invalid reference, never returned as a literal credential.
func TestSecretResolverRegistry_EmptyKMSPathErrors(t *testing.T) {
	stub := &secretRefStubClient{stored: map[string][]byte{}}
	reg := NewSecretResolverRegistry(stub)
	v, err := reg.Resolve(context.Background(), "kms://")
	if err == nil {
		t.Fatalf("Resolve(\"kms://\") returned no error (value %v)", v)
	}
	if v != nil {
		t.Fatalf("Resolve(\"kms://\") returned a value with its error")
	}
	if stub.ensureReq != nil {
		t.Fatal("the secrets client saw an Ensure call")
	}
}

// TestSecretResolverRegistry_REST_RefusesPlaintextHTTP proves kms://
// resolution over REST never sends the bearer to, or reads a secret from,
// a plain http:// origin, for both a read and an ensure reference.
func TestSecretResolverRegistry_REST_RefusesPlaintextHTTP(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []byte("leaked")})
	}))
	defer srv.Close()

	c, err := NewClient(srv.URL, WithREST(), WithAuthToken("t"))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer c.Close()
	reg := NewSecretResolverRegistry(c.Security().Secrets())
	for _, ref := range []string{
		"kms://app/db/password",
		"kms://app/db/password?ensure=true&len=16&enc=base64",
	} {
		v, err := reg.Resolve(context.Background(), ref)
		if err == nil {
			t.Fatalf("Resolve(%q) over plain http returned no error (value %v)", ref, v)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("plain http server saw %d requests, want 0", n)
	}
}

// TestSecretResolverRegistry_REST_ResolvesOverHTTPS proves a configured
// https origin still resolves a kms:// reference.
func TestSecretResolverRegistry_REST_ResolvesOverHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"secret_id": "app/db/password", "version": 1, "data": []byte("s3cret")})
	}))
	defer srv.Close()

	c, err := NewClient(srv.URL, WithREST(), WithAuthToken("t"), WithTLSConfig(stubTLSConfig(t, srv)))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer c.Close()
	reg := NewSecretResolverRegistry(c.Security().Secrets())
	v, err := reg.Resolve(context.Background(), "kms://app/db/password")
	if err != nil {
		t.Fatalf("Resolve over https: %v", err)
	}
	if v == nil || string(v.Bytes()) != "s3cret" {
		t.Fatalf("Resolve over https returned %v, want s3cret", v)
	}
}

// TestSecretResolverRegistry_REST_EnsureEmptyBodyRefused proves a zero-valued
// 2xx ensure body ({}) over HTTPS fails the resolve instead of resolving to an
// empty credential.
func TestSecretResolverRegistry_REST_EnsureEmptyBodyRefused(t *testing.T) {
	var ensureCalls int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ensureCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()

	c, err := NewClient(srv.URL, WithREST(), WithAuthToken("t"), WithTLSConfig(stubTLSConfig(t, srv)))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer c.Close()
	reg := NewSecretResolverRegistry(c.Security().Secrets())
	v, err := reg.Resolve(context.Background(), "kms://app/token?ensure=true&len=32&enc=base64")
	if err == nil {
		t.Fatalf("Resolve of an empty ensure body succeeded with %v, want an error", v)
	}
	if v != nil {
		t.Fatalf("Resolve returned value %v alongside error %v, want none", v, err)
	}
	if ensureCalls == 0 {
		t.Fatal("the ensure endpoint was not called")
	}
}
