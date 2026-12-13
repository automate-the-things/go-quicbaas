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

package rest

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

type countingRoundTripper struct{ calls atomic.Int32 }

func (c *countingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, stderrors.New("the network was reached")
}

// Object requests to a remote host over plain http are refused before any
// request is built, so neither the stored bearer nor the object leaves the
// process.
func TestObjectStorageRESTRefusesRemotePlaintext(t *testing.T) {
	tr, err := New(&transport.Config{Address: "http://objects.example.test:8080"}, WithAuthToken("session-token"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	rt := &countingRoundTripper{}
	tr.client.Transport = rt
	client := objectstorage.NewClient(tr)
	ctx := context.Background()

	calls := map[string]func() error{
		"put": func() error {
			_, err := client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "ns:a", TenantID: osOwner, Value: []byte("secret")})
			return err
		},
		"get": func() error {
			_, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "ns:a", TenantID: osOwner})
			return err
		},
		"delete": func() error {
			_, err := client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "ns:a", TenantID: osOwner, Permanent: true})
			return err
		},
		"list": func() error {
			_, err := client.ListObjects(ctx, &objectstorage.ListObjectsRequest{Prefix: "ns:", TenantID: osOwner})
			return err
		},
	}
	for name, call := range calls {
		err := call()
		if err == nil {
			t.Fatalf("%s: expected a refusal", name)
		}
		if got := sdkerrors.Code(err); got != sdkerrors.CodeForbidden {
			t.Errorf("%s: code = %v, want %v (err: %v)", name, got, sdkerrors.CodeForbidden, err)
		}
	}
	if got := rt.calls.Load(); got != 0 {
		t.Errorf("%d requests reached the network, want 0", got)
	}
}

// On a loopback http address the object request is allowed, but the bearer
// guard refuses to send a credential over plaintext: the server sees nothing.
func TestObjectStorageRESTLoopbackPlaintextRefusesBearer(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	tr, err := New(&transport.Config{Address: server.URL}, WithAuthToken("session-token"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	client := objectstorage.NewClient(tr)

	_, err = client.GetObject(context.Background(), &objectstorage.GetObjectRequest{Key: "ns:a", TenantID: osOwner})
	if err == nil {
		t.Fatal("expected the plaintext bearer refusal")
	}
	if !stderrors.Is(err, ErrPlaintextBearer) {
		t.Errorf("error %v does not wrap ErrPlaintextBearer", err)
	}
	if got := hits.Load(); got != 0 {
		t.Errorf("server received %d requests, want 0", got)
	}
}

func TestRefusePlaintextObjectRequest(t *testing.T) {
	cases := map[string]bool{
		"https://objects.example.test:8443": true,
		"http://127.0.0.1:8080":             true,
		"http://[::1]:8080":                 true,
		"http://localhost:8080":             true,
		"http://objects.example.test:8080":  false,
		"http://10.0.0.5:8080":              false,
	}
	for base, allowed := range cases {
		tr := &Transport{baseURL: base}
		err := tr.refusePlaintextObjectRequest("GetObject")
		if allowed && err != nil {
			t.Errorf("%s: unexpected refusal %v", base, err)
		}
		if !allowed && sdkerrors.Code(err) != sdkerrors.CodeForbidden {
			t.Errorf("%s: err = %v, want a forbidden refusal", base, err)
		}
	}
}
