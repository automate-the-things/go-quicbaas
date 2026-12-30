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

package clientflags

import (
	"context"
	"encoding/pem"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/grpc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/quic"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// parse registers the flags on a new flag set and parses args.
func parse(t *testing.T, args ...string) *Flags {
	t.Helper()
	fs := flag.NewFlagSet("example", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	f := Register(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	return f
}

// connect builds a client from the parsed flags.
func connect(t *testing.T, f *Flags) quicbaas.Client {
	t.Helper()
	opts, err := f.Options()
	if err != nil {
		t.Fatalf("Options: %v", err)
	}
	client, err := quicbaas.NewClient(f.Address, opts...)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestRegister_Defaults(t *testing.T) {
	want := Flags{Transport: "grpc", Address: "localhost:9443"}
	if got := *parse(t); got != want {
		t.Fatalf("defaults = %+v, want %+v", got, want)
	}
}

func TestRegister_ParsesEveryFlag(t *testing.T) {
	got := *parse(t, "-transport", "rest", "-address", "https://db.example:8443", "-ca-cert", "ca.pem", "-token", "tok")
	want := Flags{Transport: "rest", Address: "https://db.example:8443", CACert: "ca.pem", Token: "tok"}
	if got != want {
		t.Fatalf("flags = %+v, want %+v", got, want)
	}
}

func TestOptions_SelectsTransport(t *testing.T) {
	tests := []struct {
		transport string
		address   string
		matches   func(quicbaas.Transport) bool
	}{
		{"grpc", "localhost:9443", func(tr quicbaas.Transport) bool { _, ok := tr.(*grpc.Transport); return ok }},
		{"rest", "https://localhost:8443", func(tr quicbaas.Transport) bool { _, ok := tr.(*rest.Transport); return ok }},
		{"quic", "localhost:9443", func(tr quicbaas.Transport) bool { _, ok := tr.(*quic.Transport); return ok }},
	}
	for _, tt := range tests {
		t.Run(tt.transport, func(t *testing.T) {
			client := connect(t, parse(t, "-transport", tt.transport, "-address", tt.address))
			if tr := client.Transport(); !tt.matches(tr) {
				t.Fatalf("-transport %s built a %T", tt.transport, tr)
			}
		})
	}
}

func TestOptions_UnknownTransport(t *testing.T) {
	opts, err := parse(t, "-transport", "carrier-pigeon").Options()
	if err == nil {
		t.Fatal("expected an error for an unknown transport")
	}
	if !strings.Contains(err.Error(), "carrier-pigeon") {
		t.Errorf("error %q does not name the transport", err)
	}
	if opts != nil {
		t.Errorf("got %d options with the error, want none", len(opts))
	}
}

func TestOptions_MissingCACertFile(t *testing.T) {
	f := parse(t, "-ca-cert", filepath.Join(t.TempDir(), "missing.pem"))
	opts, err := f.Options()
	if err != nil {
		t.Fatalf("Options: %v", err)
	}
	if client, err := quicbaas.NewClient(f.Address, opts...); err == nil {
		_ = client.Close()
		t.Fatal("expected an error for a CA file that does not exist")
	}
}

// TestOptions_TrustsCAAndSendsToken calls a TLS server that only the -ca-cert
// file makes trusted, and reads the credential the server received.
func TestOptions_TrustsCAAndSendsToken(t *testing.T) {
	received := make(chan string, 16)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	block := &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}
	if err := os.WriteFile(caFile, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write CA file: %v", err)
	}

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"with a token", []string{"-token", "tok"}, "Bearer tok"},
		{"without a token", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"-transport", "rest", "-address", srv.URL, "-ca-cert", caFile}, tt.args...)
			client := connect(t, parse(t, args...))
			// The server answers 404 to everything; only the request matters.
			_, callErr := client.KV().Get(context.Background(), &quicbaas.GetRequest{EntityType: "config", ID: 1})
			select {
			case got := <-received:
				if got != tt.want {
					t.Errorf("Authorization = %q, want %q", got, tt.want)
				}
			default:
				t.Fatalf("the server received no request: %v", callErr)
			}
		})
	}
}
