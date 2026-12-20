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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// remoteNodeLinkTrust points the CLI's control-plane read at an HTTPS server
// that answers GET /api/v1/xkms/ca/node-link-trust with answer, read by read.
// It returns the number of reads served.
func remoteNodeLinkTrust(t *testing.T, answer func(read int, w http.ResponseWriter)) *int {
	t.Helper()
	reads := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/xkms/ca/node-link-trust" {
			http.NotFound(w, r)
			return
		}
		reads++
		answer(reads, w)
	}))
	t.Cleanup(srv.Close)
	pointCLIAt(t, srv.URL, serverCAFile(t, srv))
	return &reads
}

// serverCAFile writes srv's certificate to a file the CLI's --tls-ca can
// name.
func serverCAFile(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// pointCLIAt sets the CLI's control-plane address and --tls-ca, with no
// stored session token, and makes the default control-plane read the
// node-link trust source.
func pointCLIAt(t *testing.T, addr, caFile string) {
	t.Helper()
	origAddr, origCA, origCert, origKey, origTLS, origData := address, tlsCA, tlsCert, tlsKey, tlsEnabled, dataDir
	origTrust, origAttempts, origDelay := resolveDeployNodeLinkTrust, deployNodeLinkTrustAttempts, deployNodeLinkTrustRetryDelay
	origToken := issuerAuthToken
	address, tlsCA, tlsCert, tlsKey, tlsEnabled, dataDir = addr, caFile, "", "", caFile != "", ""
	resolveDeployNodeLinkTrust, deployNodeLinkTrustAttempts, deployNodeLinkTrustRetryDelay = readControlPlaneNodeLinkTrust, 3, 0
	issuerAuthToken = func() string { return "" }
	t.Cleanup(func() {
		address, tlsCA, tlsCert, tlsKey, tlsEnabled, dataDir = origAddr, origCA, origCert, origKey, origTLS, origData
		resolveDeployNodeLinkTrust, deployNodeLinkTrustAttempts, deployNodeLinkTrustRetryDelay = origTrust, origAttempts, origDelay
		issuerAuthToken = origToken
	})
}

func serveBundle(w http.ResponseWriter, bundle []byte) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string][]byte{"bundle_pem": bundle})
}

// The CLI build reads the target control plane's complete member-CA set; a
// set the control plane reports incomplete is read again until it completes.
func TestNodeLinkTrust_CLIReadsTheControlPlaneSet(t *testing.T) {
	full := []byte("platform CA\nmember 2 CA\nmember 3 CA\n")
	reads := remoteNodeLinkTrust(t, func(read int, w http.ResponseWriter) {
		if read == 1 {
			http.Error(w, `{"error":"node-link trust is incomplete: no published CA for cluster members node-3"}`, http.StatusServiceUnavailable)
			return
		}
		serveBundle(w, full)
	})

	got, err := readCompleteNodeLinkTrust(context.Background())
	if err != nil || !bytes.Equal(got, full) {
		t.Fatalf("readCompleteNodeLinkTrust = (%q, %v), want the full set %q", got, err, full)
	}
	if *reads != 2 {
		t.Fatalf("control plane read %d times, want 2", *reads)
	}
}

// A set that stays incomplete is refused with the control plane's error
// naming the missing member, after the bounded reads.
func TestNodeLinkTrust_CLIRefusesAnIncompleteSet(t *testing.T) {
	reads := remoteNodeLinkTrust(t, func(_ int, w http.ResponseWriter) {
		http.Error(w, `{"error":"node-link trust is incomplete: no published CA for cluster members node-3"}`, http.StatusServiceUnavailable)
	})

	got, err := readCompleteNodeLinkTrust(context.Background())
	if err == nil || got != nil || !strings.Contains(err.Error(), "node-3") {
		t.Fatalf("readCompleteNodeLinkTrust = (%q, %v), want a refusal naming node-3", got, err)
	}
	if *reads != 3 {
		t.Fatalf("control plane read %d times, want 3", *reads)
	}
}

// A read that cannot be made — no address, an unreachable control plane, a
// caller the control plane refuses, an empty set — is refused at once as an
// unavailable source.
func TestNodeLinkTrust_CLIRefusesWhenTheReadFails(t *testing.T) {
	cases := map[string]func(t *testing.T) *int{
		"no address": func(t *testing.T) *int {
			pointCLIAt(t, "", "")
			return new(int)
		},
		"unreachable": func(t *testing.T) *int {
			srv := httptest.NewTLSServer(http.NotFoundHandler())
			caFile := serverCAFile(t, srv)
			srv.Close()
			pointCLIAt(t, srv.URL, caFile)
			return new(int)
		},
		"refused caller": func(t *testing.T) *int {
			return remoteNodeLinkTrust(t, func(_ int, w http.ResponseWriter) {
				http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
			})
		},
		"empty set": func(t *testing.T) *int {
			return remoteNodeLinkTrust(t, func(_ int, w http.ResponseWriter) { serveBundle(w, nil) })
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			reads := setup(t)
			got, err := readCompleteNodeLinkTrust(context.Background())
			var unavailable *deployNodeLinkTrustUnavailableError
			if !errors.As(err, &unavailable) || got != nil {
				t.Fatalf("readCompleteNodeLinkTrust = (%q, %v), want the unavailable-source refusal", got, err)
			}
			if *reads > 1 {
				t.Fatalf("control plane read %d times, want at most 1", *reads)
			}
		})
	}
}


// memberCAsPEM returns n self-signed CA certificates, PEM-encoded, as a
// control plane's member-CA set.
func memberCAsPEM(t *testing.T, n int) []byte {
	t.Helper()
	var out []byte
	for i := 0; i < n; i++ {
		out = append(out, writeSelfSignedCertPEM(t, filepath.Join(t.TempDir(), "member.crt"))...)
	}
	return out
}

// The member CAs are read only over verified HTTPS: an http:// address is
// refused before any request, with or without --tls-ca, so no intermediary
// can substitute the trust a deploy installs.
func TestNodeLinkTrust_CLIRefusesPlainHTTP(t *testing.T) {
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads++
		serveBundle(w, memberCAsPEM(t, 1))
	}))
	t.Cleanup(srv.Close)
	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(tlsSrv.Close)
	for name, caFile := range map[string]string{"no --tls-ca": "", "--tls-ca": serverCAFile(t, tlsSrv)} {
		t.Run(name, func(t *testing.T) {
			pointCLIAt(t, srv.URL, caFile)
			got, err := readCompleteNodeLinkTrust(context.Background())
			var unavailable *deployNodeLinkTrustUnavailableError
			var refused *issuerAddressError
			if !errors.As(err, &unavailable) || !errors.As(err, &refused) || got != nil {
				t.Fatalf("readCompleteNodeLinkTrust = (%q, %v), want the http:// address refused", got, err)
			}
		})
	}
	if reads != 0 {
		t.Fatalf("the plaintext server was read %d times, want 0", reads)
	}
}

// A redirect that leaves the CA's https origin is not followed: the trust a
// deploy installs and the session token stay with the authenticated origin.
func TestNodeLinkTrust_CLIRefusesAnOffOriginRedirect(t *testing.T) {
	reads := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads++
		serveBundle(w, memberCAsPEM(t, 1))
	}))
	t.Cleanup(other.Close)
	remoteNodeLinkTrust(t, func(_ int, w http.ResponseWriter) {
		w.Header().Set("Location", other.URL+"/api/v1/xkms/ca/node-link-trust")
		w.WriteHeader(http.StatusFound)
	})

	got, err := readCompleteNodeLinkTrust(context.Background())
	var redirect *issuerRedirectError
	if !errors.As(err, &redirect) || got != nil {
		t.Fatalf("readCompleteNodeLinkTrust = (%q, %v), want the redirect refused", got, err)
	}
	if reads != 0 {
		t.Fatalf("the redirect target was read %d times, want 0", reads)
	}
}

// Every CA call carries the CLI's stored session token as its bearer: a
// control plane that requires it serves the member CAs, the CA bundle and
// the signing route.
func TestNodeLinkTrust_CLISendsTheSessionBearer(t *testing.T) {
	full := memberCAsPEM(t, 2)
	var unauthorized []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer session-token" {
			unauthorized = append(unauthorized, r.URL.Path)
			http.Error(w, `{"error":"unauthenticated"}`, http.StatusUnauthorized)
			return
		}
		serveBundle(w, full)
	}))
	t.Cleanup(srv.Close)
	pointCLIAt(t, srv.URL, serverCAFile(t, srv))
	issuerAuthToken = func() string { return "session-token" }

	got, err := readCompleteNodeLinkTrust(context.Background())
	if err != nil || !bytes.Equal(got, full) {
		t.Fatalf("readCompleteNodeLinkTrust = (%q, %v), want the full set", got, err)
	}
	issuer, err := newSDKFleetNodeCertIssuer()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.FleetCABundle(context.Background(), "acme"); err != nil {
		t.Fatalf("FleetCABundle: %v", err)
	}
	// The stand-in answers the signing route with a bundle, which decodes
	// to an empty response: only a missing bearer fails the call.
	if _, _, err := issuer.signCSR(context.Background(), &xkmsSignCSRRequest{}); err != nil {
		t.Fatalf("signCSR: %v", err)
	}
	if len(unauthorized) != 0 {
		t.Fatalf("calls without the session bearer: %v", unauthorized)
	}
}
