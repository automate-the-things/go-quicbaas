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

//go:build integration

package helpers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// signingKeysNode is a node that answers every provision call with status and
// publishes jwks.
type signingKeysNode struct {
	status     int
	jwks       string
	provisions atomic.Int32
	fetches    atomic.Int32
}

func (n *signingKeysNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/.well-known/jwks.json":
		n.fetches.Add(1)
		_, _ = io.WriteString(w, n.jwks)
	case strings.HasSuffix(r.URL.Path, "/provision"):
		n.provisions.Add(1)
		w.WriteHeader(n.status)
		_, _ = io.WriteString(w, `{"error":"refused"}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// startSigningKeysNode serves n and returns its base URL.
func startSigningKeysNode(t *testing.T, n *signingKeysNode) string {
	t.Helper()
	srv := httptest.NewTLSServer(n)
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestProvisionTenant_UnauthorizedNamesEveryNodesKeys proves a provision call
// answered 401 fails at once with the kids each node publishes, and that a
// node that does not answer is named with its error.
func TestProvisionTenant_UnauthorizedNamesEveryNodesKeys(t *testing.T) {
	// httptest servers share one certificate, so this trust covers them all.
	startFakeTenantSetupServer(t, &fakeTenantSetupServer{})
	n1 := &signingKeysNode{status: http.StatusUnauthorized, jwks: `{"keys":[{"kid":"kid-a"},{"kid":"kid-old"}]}`}
	n3 := &signingKeysNode{status: http.StatusUnauthorized, jwks: `{"keys":[{"kid":"kid-b"}]}`}
	url1, url3 := startSigningKeysNode(t, n1), startSigningKeysNode(t, n3)
	const down = "https://127.0.0.1:1"
	t.Setenv("QUICBAAS_NODE1_URL", url1)
	t.Setenv("QUICBAAS_NODE2_URL", down)
	t.Setenv("QUICBAAS_NODE3_URL", url3+"/")
	t.Setenv("QUICBAAS_NODE4_URL", "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := ProvisionTenant(ctx, url1, "t1", "system-bearer")
	var status *AuthBadStatusError
	require.ErrorAs(t, err, &status)
	require.Equal(t, http.StatusUnauthorized, status.Status)
	require.Equal(t, int32(1), n1.provisions.Load(), "a 401 is not retried")

	var refused *UnauthorizedError
	require.ErrorAs(t, err, &refused)
	require.Len(t, refused.Nodes, 3)
	require.Error(t, refused.Nodes[1].Err)
	require.Contains(t, err.Error(), "\n  "+url1+" signing keys: [kid-a kid-old]")
	require.Contains(t, err.Error(), "\n  "+down+" signing keys: "+refused.Nodes[1].Err.Error())
	require.Contains(t, err.Error(), "\n  "+url3+" signing keys: [kid-b]")
}

// TestWithSigningKeys_OtherOutcomesFetchNothing proves only a 401 asks the
// nodes for their keys: a success, a 503 and a failed connection are returned
// as they are.
func TestWithSigningKeys_OtherOutcomesFetchNothing(t *testing.T) {
	startFakeTenantSetupServer(t, &fakeTenantSetupServer{})
	n := &signingKeysNode{jwks: `{"keys":[]}`}
	node := startSigningKeysNode(t, n)
	for _, name := range []string{"QUICBAAS_NODE1_URL", "QUICBAAS_NODE2_URL", "QUICBAAS_NODE3_URL"} {
		t.Setenv(name, node)
	}
	for name, err := range map[string]error{
		"success":     nil,
		"unavailable": &AuthBadStatusError{URL: node, Status: http.StatusServiceUnavailable},
		"forbidden":   &AuthBadStatusError{URL: node, Status: http.StatusForbidden},
		"no answer":   &AuthError{Op: "POST", URL: node, Cause: io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, err, withSigningKeys(context.Background(), node, err))
			require.Zero(t, n.fetches.Load())
		})
	}
}

// TestWithSigningKeys_StandaloneServerIsAskedAlone proves a server outside
// the integration cluster is the only one asked, and a body that is no JWKS
// is that server's error.
func TestWithSigningKeys_StandaloneServerIsAskedAlone(t *testing.T) {
	startFakeTenantSetupServer(t, &fakeTenantSetupServer{})
	node := startSigningKeysNode(t, &signingKeysNode{jwks: "<html>"})
	for _, name := range []string{"QUICBAAS_NODE1_URL", "QUICBAAS_NODE2_URL", "QUICBAAS_NODE3_URL"} {
		t.Setenv(name, "https://127.0.0.1:1")
	}
	err := withSigningKeys(context.Background(), node, &AuthBadStatusError{URL: node, Status: http.StatusUnauthorized})
	var refused *UnauthorizedError
	require.ErrorAs(t, err, &refused)
	require.Len(t, refused.Nodes, 1)
	require.Equal(t, node, refused.Nodes[0].URL)
	require.ErrorContains(t, refused.Nodes[0].Err, "decode JWKS")
}

// TestWithSigningKeys_FourthNodeIsAskedWhenSet proves the optional fourth node
// is named with its keys when QUICBAAS_NODE4_URL is set, also when it is the
// node that refused the call, and that only three nodes are asked otherwise.
func TestWithSigningKeys_FourthNodeIsAskedWhenSet(t *testing.T) {
	startFakeTenantSetupServer(t, &fakeTenantSetupServer{})
	node := startSigningKeysNode(t, &signingKeysNode{jwks: `{"keys":[{"kid":"kid-a"}]}`})
	fourth := startSigningKeysNode(t, &signingKeysNode{jwks: `{"keys":[{"kid":"kid-d"}]}`})
	for _, name := range []string{"QUICBAAS_NODE1_URL", "QUICBAAS_NODE2_URL", "QUICBAAS_NODE3_URL"} {
		t.Setenv(name, node)
	}
	three := []NodeSigningKeys{
		{URL: node, KIDs: []string{"kid-a"}},
		{URL: node, KIDs: []string{"kid-a"}},
		{URL: node, KIDs: []string{"kid-a"}},
	}
	four := append(slices.Clone(three), NodeSigningKeys{URL: fourth, KIDs: []string{"kid-d"}})
	for name, tc := range map[string]struct {
		node4, refusing string
		want            []NodeSigningKeys
	}{
		"set":                     {node4: fourth + "/", refusing: node, want: four},
		"set and refusing":        {node4: fourth, refusing: fourth, want: four},
		"not set":                 {refusing: node, want: three},
		"not set, another server": {refusing: fourth, want: four[3:]},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("QUICBAAS_NODE4_URL", tc.node4)
			err := withSigningKeys(context.Background(), tc.refusing, &AuthBadStatusError{URL: tc.refusing, Status: http.StatusUnauthorized})
			var refused *UnauthorizedError
			require.ErrorAs(t, err, &refused)
			require.Equal(t, tc.want, refused.Nodes)
			require.Len(t, GetRESTEndpoints(), 3)
		})
	}
}
