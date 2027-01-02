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
// +build integration

package iam_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRESTClientEnrolsMFAAsItself pins the identity RESTClient enrols and
// cancels MFA with: the client's own bearer. The server lets an account enrol
// only itself, so a client that sent the calls as the tenant's administrator
// would be refused. The test serves its own endpoint and needs no cluster.
func TestRESTClientEnrolsMFAAsItself(t *testing.T) {
	const userBearer = "the-users-own-bearer"

	type sentRequest struct{ method, path, authorization string }
	var (
		mu   sync.Mutex
		sent []sentRequest
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sent = append(sent, sentRequest{r.Method, r.URL.Path, r.Header.Get("Authorization")})
		mu.Unlock()

		switch r.Method {
		case http.MethodPost:
			w.Header().Set("Content-Type", "application/json")
			_, err := w.Write([]byte(`{"enrollment_id":"e1","secret":"s1"}`))
			assert.NoError(t, err)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)

	client := NewRESTClient(t, &testCluster{
		httpEndpoint: server.URL,
		client:       server.Client(),
		bearer:       func(context.Context) (string, error) { return userBearer, nil },
	})

	enrollmentID, secret, err := client.BeginMFAEnrollment(context.Background(), "t1", "u1", "totp")
	require.NoError(t, err)
	require.Equal(t, "e1", enrollmentID)
	require.Equal(t, "s1", secret)
	require.NoError(t, client.CancelMFAEnrollment(context.Background(), "t1", "u1", enrollmentID))

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []sentRequest{
		{http.MethodPost, "/api/v1/tenants/t1/users/u1/mfa/enroll", "Bearer " + userBearer},
		{http.MethodDelete, "/api/v1/tenants/t1/users/u1/mfa/enroll/e1", "Bearer " + userBearer},
	}, sent)
}
