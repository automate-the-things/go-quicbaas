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

package iam_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/test/integration/dataplane"
)

// TestAppAndPolicyCreateRefusedForAuditor holds the refusal the tenant
// administrator's app and policy grants leave in place: a user of the same
// tenant whose only role is the built-in Auditor holds neither apps:create
// nor iam_policies:create, so REST and gRPC refuse its creates. The bodies are
// valid, so only the grant can refuse them.
func TestAppAndPolicyCreateRefusedForAuditor(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "auditor-refusal")
	defer deleteTenantUnlessShared(cluster, tenantID)

	auditor := enrollPIVUser(t, cluster.asResolver(t, tenantID), tenantID,
		"auditor-"+generateUniqueUsername(), builtInRoleID(t, tenantID, qrdbsdk.RoleNameAuditor))
	view := pivUserView(t, cluster, auditor)

	policyName := fmt.Sprintf("auditor-policy-%d", time.Now().UnixNano())
	restCreates := map[string]interface{}{
		"apps": map[string]interface{}{
			"name":           "Auditor Application",
			"redirect_uris":  []string{"https://app.example.com/callback"},
			"grant_types":    []string{"authorization_code", "refresh_token"},
			"response_types": []string{"code"},
		},
		"policies": map[string]interface{}{
			"apiVersion": "abac.quicbaas.io/v1",
			"kind":       "Policy",
			"metadata": map[string]interface{}{
				"name":        policyName,
				"tenant":      tenantID,
				"description": "Policy an auditor may not create",
				"priority":    100,
			},
			"spec": map[string]interface{}{
				"subjects": map[string]interface{}{"authenticated": true},
				"rules": []map[string]interface{}{{
					"name":      "allow-read",
					"effect":    "allow",
					"actions":   []string{"read"},
					"resources": []string{"keys/users/**"},
				}},
			},
		},
	}
	for collection, body := range restCreates {
		t.Run("REST/"+collection, func(t *testing.T) {
			payload, err := json.Marshal(body)
			require.NoError(t, err)
			url := fmt.Sprintf("%s/api/v1/tenants/%s/%s", view.httpEndpoint, tenantID, collection)
			req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			resp, err := view.rawDo(req)
			require.NoError(t, err, "POST %s", url)
			defer resp.Body.Close()
			respBody, _ := io.ReadAll(resp.Body)
			require.Equal(t, http.StatusForbidden, resp.StatusCode,
				"an auditor must be refused POST %s: %s", url, respBody)
		})
	}

	t.Run("gRPC/CreatePolicy", func(t *testing.T) {
		creds, err := dataplane.NewBearerCredentials(view.bearer)
		require.NoError(t, err, "auditor gRPC credentials")
		client, err := NewGRPCClient(cluster.grpcEndpoint, creds)
		require.NoError(t, err, "dial as the auditor")
		defer client.Close()

		ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
		defer cancel()
		_, err = client.CreatePolicy(ctx, tenantID, policyName, "Policy an auditor may not create")
		require.Error(t, err, "an auditor must be refused CreatePolicy")
		require.Equal(t, codes.PermissionDenied, status.Code(err),
			"the refusal should be PermissionDenied: %v", err)
	})
}
