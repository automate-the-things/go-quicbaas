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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// remoteNodeLinkTrust points the CLI's control-plane read at a server that
// answers GET /api/v1/xkms/ca/node-link-trust with answer, read by read. It
// returns the number of reads served.
func remoteNodeLinkTrust(t *testing.T, answer func(read int, w http.ResponseWriter)) *int {
	t.Helper()
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/xkms/ca/node-link-trust" {
			http.NotFound(w, r)
			return
		}
		reads++
		answer(reads, w)
	}))
	t.Cleanup(srv.Close)
	pointCLIAt(t, srv.URL)
	return &reads
}

// pointCLIAt sets the CLI's control-plane address, with no TLS flags, and
// makes the default control-plane read the node-link trust source.
func pointCLIAt(t *testing.T, addr string) {
	t.Helper()
	origAddr, origCA, origCert, origKey, origTLS, origData := address, tlsCA, tlsCert, tlsKey, tlsEnabled, dataDir
	origTrust, origAttempts, origDelay := resolveDeployNodeLinkTrust, deployNodeLinkTrustAttempts, deployNodeLinkTrustRetryDelay
	address, tlsCA, tlsCert, tlsKey, tlsEnabled, dataDir = addr, "", "", "", false, ""
	resolveDeployNodeLinkTrust, deployNodeLinkTrustAttempts, deployNodeLinkTrustRetryDelay = readControlPlaneNodeLinkTrust, 3, 0
	t.Cleanup(func() {
		address, tlsCA, tlsCert, tlsKey, tlsEnabled, dataDir = origAddr, origCA, origCert, origKey, origTLS, origData
		resolveDeployNodeLinkTrust, deployNodeLinkTrustAttempts, deployNodeLinkTrustRetryDelay = origTrust, origAttempts, origDelay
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
			pointCLIAt(t, "")
			return new(int)
		},
		"unreachable": func(t *testing.T) *int {
			srv := httptest.NewServer(http.NotFoundHandler())
			srv.Close()
			pointCLIAt(t, srv.URL)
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
