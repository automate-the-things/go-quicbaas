//go:build rest && !integration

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

package server

// The shared-state writes (#3156) on a node booted the way the daemon boots,
// as the two system-tenant principals test/integration/helpers enrols
// (enrollSystemRolePrincipal): a user of the system tenant created holding
// one built-in role, which assigning again is a conflict, activated through
// its PIV invite. The
// system Security Officer changes the shared cache; the system Admin alone is
// refused every shared-state write and still reads. This is what
// TestMultiprotocol_UpdateConfig and TestSharedState_SystemAdminOnlyRefused
// expect of the integration cluster, decided here without one.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// sharedStateWriteRoutes are the REST routes that require shared_state:write.
var sharedStateWriteRoutes = []struct{ method, path, body string }{
	{http.MethodPost, "/api/v1/cache/clear", `{"type":"all"}`},
	{http.MethodPut, "/api/v1/cache/config", `{}`},
	{http.MethodDelete, "/api/v1/embedding/cache", ``},
	{http.MethodPut, "/api/v1/embedding/providers/default", `{"provider":"none"}`},
	{http.MethodPut, "/api/v1/embedding/providers/none/status", `{"enabled":false}`},
}

// systemRoleNode is a booted node whose client CA set also trusts a PIV root
// the test signs its principals' certificates with.
type systemRoleNode struct {
	n       *startedLoginNode
	c       *iamComponents
	root    *x509.Certificate
	rootKey *ecdsa.PrivateKey
}

// startSystemRoleNode boots a node in the production posture, with PIV
// activation trusting a root the test holds the key of.
func startSystemRoleNode(t *testing.T) *systemRoleNode {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	rootTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "PIV Root"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	require.NoError(t, err)
	root, err := x509.ParseCertificate(rootDER)
	require.NoError(t, err)

	n := startLoginNode(t, func(cfg *config.Config) {
		operatorPEM, err := os.ReadFile(cfg.Security.TLSCAFile)
		require.NoError(t, err)
		bundle := filepath.Join(t.TempDir(), "client-ca.pem")
		rootPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
		require.NoError(t, os.WriteFile(bundle, append(operatorPEM, rootPEM...), 0o600))
		cfg.Security.TLSCAFile = bundle
		cfg.Server.Host = "127.0.0.1"
		cfg.IAM.SPIFFETrustDomain = testTrustDomain
		cfg.IAM.PIVLogin.Enabled = true
		cfg.IAM.PIVLogin.AllowUnattested = true
		adminCertPath, _ := writeBootstrapPIVCert(t)
		cfg.Auth.BootstrapAdminPIVCertPath = adminCertPath
	})
	c, ok := n.srv.iamComponents.(*iamComponents)
	require.True(t, ok, "the node attached its IAM components")
	return &systemRoleNode{n: n, c: c, root: root, rootKey: rootKey}
}

// enrolSystemRolePrincipal creates a system-tenant user holding roleName's
// built-in role (assigning it again is a conflict), activates the user
// through its PIV invite and returns a bearer the node issues for it.
func (s *systemRoleNode) enrolSystemRolePrincipal(t *testing.T, serial int64, roleName string) string {
	t.Helper()
	ctx := context.Background()
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	leafDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "system-" + roleName},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}, s.root, &leafKey.PublicKey, s.rootKey)
	require.NoError(t, err)

	store := s.c.identityStore
	roleID := qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, roleName)
	user, err := store.CreateUser(ctx, qrdbsdk.SystemTenantID, iam.CreateUserOptions{
		Email:       "system-" + roleName + "@integration.test",
		Username:    "system-" + roleName,
		AuthMethods: []string{iam.AuthMethodPIV},
		Roles:       []string{roleID},
	})
	require.NoError(t, err, "create the %s user holding its role", roleName)
	require.ErrorIs(t, store.AssignRole(ctx, qrdbsdk.SystemTenantID, user.ID, roleID), iam.ErrRoleAlreadyAssigned,
		"the user already holds the role it was created with")
	token, _, err := s.c.GetInviteStore().Create(ctx, qrdbsdk.SystemTenantID, user.ID, time.Hour)
	require.NoError(t, err)
	require.NoError(t, s.c.GetPIVActivator().Activate(ctx, qrdbsdk.SystemTenantID, token,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})))

	bearer, _, err := s.c.oidcProvider.IssueSessionToken(ctx, iam.SessionIdentity{
		Subject: "system-" + roleName, TenantID: qrdbsdk.SystemTenantID, UserID: user.ID, AuthMethod: iam.AuthMethodPIV,
	})
	require.NoError(t, err)
	claims, err := s.c.oidcProvider.ValidateAccessToken(ctx, bearer)
	require.NoError(t, err)
	require.Equal(t, []string{roleID}, claims.Roles, "the bearer carries the one role the user holds")
	return bearer
}

// send sends method path with body (empty for none) and bearer to the node's
// REST listener and returns the status and the response body.
func (s *systemRoleNode) send(t *testing.T, bearer, method, path, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, s.n.base+path, reader)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+bearer)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.n.client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(out)
}

// TestSharedState_SystemRolePrincipalsOnBootedNode pins, on a booted node,
// the decisions the cache integration suite asserts against the cluster: the
// system Security Officer clears and reconfigures the shared cache and
// another principal reads the change; the system Admin alone is refused
// every shared-state write (#3156).
func TestSharedState_SystemRolePrincipalsOnBootedNode(t *testing.T) {
	node := startSystemRoleNode(t)
	so := node.enrolSystemRolePrincipal(t, 10, qrdbsdk.RoleNameSO)
	adminOnly := node.enrolSystemRolePrincipal(t, 11, qrdbsdk.RoleNameAdmin)

	t.Run("the system Security Officer changes the shared cache", func(t *testing.T) {
		status, body := node.send(t, so, http.MethodPost, "/api/v1/cache/clear", `{"type":"all"}`)
		require.Equal(t, http.StatusOK, status, body)

		status, body = node.send(t, so, http.MethodPut, "/api/v1/cache/config", `{"l1_size":1234,"l1_ttl_seconds":600}`)
		require.Equal(t, http.StatusOK, status, body)

		status, body = node.send(t, adminOnly, http.MethodGet, "/api/v1/cache/config", "")
		require.Equal(t, http.StatusOK, status, "the system Admin reads the cache config (admin:status): %s", body)
		var cfg struct {
			L1Size       int   `json:"l1_size"`
			L1TTLSeconds int64 `json:"l1_ttl_seconds"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &cfg), body)
		assert.Equal(t, 1234, cfg.L1Size, "another principal reads the Security Officer's update")
		assert.Equal(t, int64(600), cfg.L1TTLSeconds)
	})

	t.Run("the system Admin alone is refused every shared-state write", func(t *testing.T) {
		for _, r := range sharedStateWriteRoutes {
			status, body := node.send(t, adminOnly, r.method, r.path, r.body)
			assert.Equal(t, http.StatusForbidden, status, "%s %s: %s", r.method, r.path, body)
		}
	})
}
