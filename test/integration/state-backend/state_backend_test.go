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

package statebackend

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

const (
	// stateKeyspace prefixes the object key a state is stored under
	// (pkg/internal/objectscope.StateKeyspace).
	stateKeyspace = "_tfstate:"

	// tofuTimeout bounds one tofu command.
	tofuTimeout = 3 * time.Minute

	// requestTimeout bounds one raw request to the endpoint.
	requestTimeout = 30 * time.Second

	// holdSeconds is how long the holding apply of the concurrency test
	// keeps the lock: long enough for the probe and the second apply to run
	// while it holds.
	holdSeconds = 30
)

// restEndpoint returns the REST endpoint of node 1, the one endpoint every
// client of a test uses. The row's endpoint is one node: its states are held
// by the deployment's configured object-storage backend, and the integration
// cluster configures none, so each node falls back to a memory backend of its
// own and another node does not hold node 1's state bytes.
func restEndpoint() string {
	if endpoint := os.Getenv("QUICBAAS_NODE1_URL"); endpoint != "" {
		return strings.TrimRight(endpoint, "/")
	}
	return "https://test-node1:8080"
}

// uniqueName returns a state or tenant name unique to this run.
func uniqueName(prefix string) string {
	return prefix + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// stateTenant is a provisioned tenant and the PIV credential of an operator
// in it, which holds the objstore grants the state routes require.
type stateTenant struct {
	id      string
	certPEM []byte
	keyPEM  []byte
}

// newStateTenant provisions a tenant of its own for the test, enrols an
// operator in it, and deletes the tenant when the test ends.
func newStateTenant(t *testing.T, label string) *stateTenant {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	baseURL := restEndpoint()

	systemBearer, err := helpers.AuthSystemAdminContext(ctx, baseURL)
	require.NoError(t, err, "system admin login")
	tenantID := uniqueName("itest-state-" + label)
	provisioned, err := helpers.ProvisionTenant(ctx, baseURL, tenantID, systemBearer)
	require.NoError(t, err, "provision tenant %s", tenantID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), time.Minute)
		defer cleanupCancel()
		bearer, err := helpers.AuthSystemAdminContext(cleanupCtx, baseURL)
		if err == nil {
			err = helpers.DeleteTenant(cleanupCtx, baseURL, tenantID, bearer)
		}
		if err != nil {
			t.Logf("delete tenant %s: %v", tenantID, err)
		}
	})

	// The tenant's own admin enrols the operator: the system tenant does not
	// reach a tenant's users.
	adminBearer, err := helpers.LoginWithCert(ctx, baseURL, provisioned.AdminCertPEM, provisioned.AdminKeyPEM)
	require.NoError(t, err, "tenant admin login in %s", tenantID)
	operator, err := helpers.EnrollTenantOperatorIn(ctx, baseURL, tenantID, adminBearer)
	require.NoError(t, err, "enrol operator in %s", tenantID)
	return &stateTenant{id: tenantID, certPEM: operator.AdminCertPEM, keyPEM: operator.AdminKeyPEM}
}

// caPEM returns the cluster CA the clients trust.
func caPEM(t *testing.T) []byte {
	t.Helper()
	pem, err := os.ReadFile(helpers.IntegrationCAPath)
	require.NoError(t, err, "read the cluster CA")
	return pem
}

// stateClient makes raw requests on the state and object routes. A client
// with no tenant presents no client certificate.
type stateClient struct {
	baseURL string
	http    *http.Client
}

// newStateClient returns a client of baseURL that trusts the cluster CA and
// presents tenant's operator certificate, or none when tenant is nil.
func newStateClient(t *testing.T, baseURL string, tenant *stateTenant) *stateClient {
	t.Helper()
	pool, err := helpers.IntegrationCertPool()
	require.NoError(t, err, "cluster CA pool")
	tlsConfig := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}
	if tenant != nil {
		cert, err := tls.X509KeyPair(tenant.certPEM, tenant.keyPEM)
		require.NoError(t, err, "operator key pair")
		tlsConfig.Certificates = []tls.Certificate{cert}
	}
	transport := &http.Transport{TLSClientConfig: tlsConfig}
	t.Cleanup(transport.CloseIdleConnections)
	return &stateClient{baseURL: baseURL, http: &http.Client{Transport: transport, Timeout: requestTimeout}}
}

// do sends method on path with body and returns the status and the body.
// A transport error (a refused handshake included) fails the test.
func (c *stateClient) do(t *testing.T, method, path string, body []byte, header http.Header) (int, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	require.NoError(t, err, "build %s %s", method, path)
	for key, values := range header {
		req.Header[key] = values
	}
	resp, err := c.http.Do(req)
	require.NoError(t, err, "%s %s", method, path)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err, "read %s %s", method, path)
	return resp.StatusCode, data
}

// statePath returns the state route of name, with the lock id when set.
func statePath(name, lockID string) string {
	path := "/api/v1/state/" + url.PathEscape(name)
	if lockID != "" {
		path += "?ID=" + url.QueryEscape(lockID)
	}
	return path
}

// getState reads name's state.
func (c *stateClient) getState(t *testing.T, name string) (int, []byte) {
	t.Helper()
	return c.do(t, http.MethodGet, statePath(name, ""), nil, nil)
}

// requireNoState requires one raw GET of tenant's state name to answer 404,
// as a state never stored must, before tofu init reads it. A failure names
// the status and body the node answered, which tofu does not print.
func requireNoState(t *testing.T, tenant *stateTenant, name string) {
	t.Helper()
	status, body := newStateClient(t, restEndpoint(), tenant).getState(t, name)
	require.Equal(t, http.StatusNotFound, status, "GET of the never-stored state %s answered %d: %s", name, status, body)
}

// getObject reads the object name's state is stored under through the
// object-storage API, as tenant.
func (c *stateClient) getObject(t *testing.T, name, tenant string) (int, []byte) {
	t.Helper()
	header := http.Header{}
	header.Set("X-Tenant-ID", tenant)
	return c.do(t, http.MethodGet, "/api/v1/objects/"+stateKeyspace+name, nil, header)
}

// lockInfo is the OpenTofu http backend's lock info, as it sends it in a
// LOCK body and the endpoint returns it with a 423.
type lockInfo struct {
	ID        string `json:"ID"`
	Operation string `json:"Operation"`
	Info      string `json:"Info"`
	Who       string `json:"Who"`
	Version   string `json:"Version"`
	Created   string `json:"Created"`
	Path      string `json:"Path"`
}

// newLockInfo returns lock info naming id, as tofu would send it.
func newLockInfo(id string) lockInfo {
	return lockInfo{
		ID:        id,
		Operation: "OperationTypeApply",
		Who:       "integration@state-backend",
		Version:   "1.13.14",
		Created:   time.Now().UTC().Format(time.RFC3339Nano),
	}
}

// lock sends LOCK on name with info and returns the status and the body.
func (c *stateClient) lock(t *testing.T, name string, info lockInfo) (int, []byte) {
	t.Helper()
	body, err := json.Marshal(info)
	require.NoError(t, err, "encode lock info")
	return c.do(t, "LOCK", statePath(name, ""), body, nil)
}

// unlock sends UNLOCK on name with info and returns the status.
func (c *stateClient) unlock(t *testing.T, name string, info lockInfo) int {
	t.Helper()
	body, err := json.Marshal(info)
	require.NoError(t, err, "encode lock info")
	status, _ := c.do(t, "UNLOCK", statePath(name, ""), body, nil)
	return status
}

// tofuConfig is the configuration every workspace applies: one built-in
// terraform_data resource, so no provider is downloaded. A positive
// hold_seconds keeps the apply, and so its lock, open that long.
const tofuConfig = `terraform {
  backend "http" {}
}

variable "marker" {
  type = string
}

variable "hold_seconds" {
  type    = number
  default = 0
}

resource "terraform_data" "state" {
  input = var.marker

  provisioner "local-exec" {
    command = "sleep ${var.hold_seconds}"
  }
}

output "marker" {
  value = terraform_data.state.output
}
`

// tofuWorkspace is a tofu working directory whose http backend points at one
// state of the endpoint.
type tofuWorkspace struct {
	dir string
	env []string
}

// newTofuWorkspace writes tofuConfig to a fresh directory and points its
// backend at name on baseURL. tenant's operator certificate is the client
// certificate; a nil tenant presents none.
func newTofuWorkspace(t *testing.T, baseURL, name string, tenant *stateTenant) *tofuWorkspace {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.tf"), []byte(tofuConfig), 0o600), "write main.tf")

	address := baseURL + statePath(name, "")
	env := []string{
		"HOME=" + dir,
		"TF_IN_AUTOMATION=1",
		"TF_INPUT=0",
		"CHECKPOINT_DISABLE=1",
		"TF_HTTP_ADDRESS=" + address,
		"TF_HTTP_LOCK_ADDRESS=" + address,
		"TF_HTTP_UNLOCK_ADDRESS=" + address,
		"TF_HTTP_RETRY_MAX=0",
		"TF_HTTP_CLIENT_CA_CERTIFICATE_PEM=" + string(caPEM(t)),
	}
	if tenant != nil {
		env = append(env,
			"TF_HTTP_CLIENT_CERTIFICATE_PEM="+string(tenant.certPEM),
			"TF_HTTP_CLIENT_PRIVATE_KEY_PEM="+string(tenant.keyPEM))
	}
	return &tofuWorkspace{dir: dir, env: env}
}

// command returns tofu args run in the workspace, writing to out.
func (w *tofuWorkspace) command(ctx context.Context, out io.Writer, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, tofuBinary, args...)
	cmd.Dir = w.dir
	cmd.Env = append(os.Environ(), w.env...)
	cmd.Stdout = out
	cmd.Stderr = out
	return cmd
}

// run runs tofu args in the workspace and returns its output and error.
func (w *tofuWorkspace) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tofuTimeout)
	defer cancel()
	var out bytes.Buffer
	err := w.command(ctx, &out, args...).Run()
	return out.String(), err
}

// mustRun runs tofu args and fails the test, with tofu's output, on error.
func (w *tofuWorkspace) mustRun(t *testing.T, args ...string) string {
	t.Helper()
	out, err := w.run(t, args...)
	require.NoError(t, err, "tofu %s:\n%s", strings.Join(args, " "), out)
	return out
}

// initBackend runs tofu init against the workspace's backend.
func (w *tofuWorkspace) initBackend(t *testing.T) {
	t.Helper()
	w.mustRun(t, "init", "-input=false", "-no-color")
}

// applyArgs returns the arguments of an apply that writes marker and holds
// the lock for hold seconds.
func applyArgs(marker string, hold int, extra ...string) []string {
	args := []string{"apply", "-auto-approve", "-input=false", "-no-color",
		"-var", "marker=" + marker, "-var", "hold_seconds=" + strconv.Itoa(hold)}
	return append(args, extra...)
}

// syncBuffer is a bytes.Buffer safe to write from a running command while
// the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// assertStateHolds checks that body is an OpenTofu state recording marker.
func assertStateHolds(t *testing.T, body []byte, marker string) {
	t.Helper()
	var state struct {
		Version   int    `json:"version"`
		Serial    int    `json:"serial"`
		Lineage   string `json:"lineage"`
		Resources []struct {
			Type string `json:"type"`
		} `json:"resources"`
	}
	require.NoError(t, json.Unmarshal(body, &state), "state is JSON:\n%s", body)
	assert.Equal(t, 4, state.Version, "state format version")
	assert.NotEmpty(t, state.Lineage, "state lineage")
	require.Len(t, state.Resources, 1, "state resources")
	assert.Equal(t, "terraform_data", state.Resources[0].Type)
	assert.Contains(t, string(body), marker, "state records the applied marker")
}

// TestStateBackend_TofuApplyStoresState applies with the stock tofu binary
// on backend "http" and reads the stored state back three ways: through
// tofu, through the state route, and through the object-storage API under
// _tfstate:{name}, which returns the same bytes.
func TestStateBackend_TofuApplyStoresState(t *testing.T) {
	tenant := newStateTenant(t, "apply")
	name := uniqueName("apply")
	marker := uniqueName("marker")

	ws := newTofuWorkspace(t, restEndpoint(), name, tenant)
	requireNoState(t, tenant, name)
	ws.initBackend(t)
	ws.mustRun(t, applyArgs(marker, 0)...)

	out := ws.mustRun(t, "output", "-raw", "-no-color", "marker")
	assert.Equal(t, marker, strings.TrimSpace(out), "tofu reads its output back from the backend")

	client := newStateClient(t, restEndpoint(), tenant)
	status, state := client.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state: %s", state)
	assertStateHolds(t, state, marker)

	status, object := client.getObject(t, name, tenant.id)
	require.Equal(t, http.StatusOK, status, "GET the object %s%s: %s", stateKeyspace, name, object)
	assert.Equal(t, state, object, "the object store holds exactly the bytes the state route serves")
}

// TestStateBackend_ConcurrentApplyOneHoldsLock runs two applies of one state
// at once, from two working directories of the endpoint: the one that takes
// the lock first holds it, the other fails at once naming the holder's lock,
// and a LOCK while it holds answers 423 with the same holder. Once the holder
// finishes the lock is free again.
func TestStateBackend_ConcurrentApplyOneHoldsLock(t *testing.T) {
	tenant := newStateTenant(t, "lock")
	name := uniqueName("lock")
	holderMarker := uniqueName("holder")

	holder := newTofuWorkspace(t, restEndpoint(), name, tenant)
	requireNoState(t, tenant, name)
	holder.initBackend(t)
	loser := newTofuWorkspace(t, restEndpoint(), name, tenant)
	requireNoState(t, tenant, name)
	loser.initBackend(t)

	ctx, cancel := context.WithTimeout(context.Background(), tofuTimeout)
	defer cancel()
	var holderOut syncBuffer
	holderCmd := holder.command(ctx, &holderOut, applyArgs(holderMarker, holdSeconds)...)
	require.NoError(t, holderCmd.Start(), "start the holding apply")
	holderDone := make(chan error, 1)
	go func() { holderDone <- holderCmd.Wait() }()

	// tofu takes the lock before it plans; "Creating..." is printed once
	// the resource's create, and so the hold, has begun.
	require.Eventually(t, func() bool {
		select {
		case err := <-holderDone:
			holderDone <- err
			return true
		default:
		}
		return strings.Contains(holderOut.String(), "Creating...")
	}, time.Minute, 200*time.Millisecond, "the holding apply never started creating")
	select {
	case err := <-holderDone:
		t.Fatalf("the holding apply ended before the lock was probed (%v):\n%s", err, holderOut.String())
	default:
	}

	// A LOCK while the apply holds answers 423 with the holder's lock info.
	client := newStateClient(t, restEndpoint(), tenant)
	probe := newLockInfo(uniqueName("probe"))
	status, body := client.lock(t, name, probe)
	require.Equal(t, http.StatusLocked, status, "LOCK while an apply holds: %s", body)
	var held lockInfo
	require.NoError(t, json.Unmarshal(body, &held), "423 body is lock info: %s", body)
	require.NotEmpty(t, held.ID, "the 423 names the holder's lock id")
	assert.NotEqual(t, probe.ID, held.ID, "the 423 names the holder, not the refused caller")
	assert.Equal(t, "OperationTypeApply", held.Operation, "the holder is an apply")

	// The second apply fails at once and reports the holder's lock.
	out, err := loser.run(t, applyArgs(uniqueName("loser"), 0, "-lock-timeout=0s")...)
	require.Error(t, err, "the second apply must not run while the first holds the lock:\n%s", out)
	assert.Contains(t, out, "Error acquiring the state lock", "the second apply reports the held lock")
	assert.Contains(t, out, held.ID, "the second apply reports the holder's lock id")

	select {
	case err := <-holderDone:
		require.NoError(t, err, "the holding apply:\n%s", holderOut.String())
	case <-ctx.Done():
		t.Fatalf("the holding apply did not finish:\n%s", holderOut.String())
	}

	// Only the holder wrote: the state records its marker.
	status, state := client.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state: %s", state)
	assertStateHolds(t, state, holderMarker)

	// The holder released its lock: a new one is granted and released.
	free := newLockInfo(uniqueName("after"))
	status, body = client.lock(t, name, free)
	require.Equal(t, http.StatusOK, status, "LOCK after the holder finished: %s", body)
	require.Equal(t, http.StatusOK, client.unlock(t, name, free), "UNLOCK of the lock just taken")
}

// TestStateBackend_ForceUnlockReleasesAStuckLock leaves a lock behind, as an
// apply that was killed does: the next apply is refused, tofu force-unlock
// frees the lock, the apply that lost it can write nothing more, and the next
// apply takes the lock and stores its state.
func TestStateBackend_ForceUnlockReleasesAStuckLock(t *testing.T) {
	tenant := newStateTenant(t, "force")
	name := uniqueName("force")
	first := uniqueName("first")

	ws := newTofuWorkspace(t, restEndpoint(), name, tenant)
	requireNoState(t, tenant, name)
	ws.initBackend(t)
	ws.mustRun(t, applyArgs(first, 0)...)

	client := newStateClient(t, restEndpoint(), tenant)
	status, before := client.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state: %s", before)
	stuck := newLockInfo(uniqueName("stuck"))
	status, body := client.lock(t, name, stuck)
	require.Equal(t, http.StatusOK, status, "LOCK left behind: %s", body)

	out, err := ws.run(t, applyArgs(uniqueName("blocked"), 0, "-lock-timeout=0s")...)
	require.Error(t, err, "an apply must not run under the stuck lock:\n%s", out)
	assert.Contains(t, out, stuck.ID, "the refused apply reports the stuck lock's id")

	ws.mustRun(t, "force-unlock", "-force", "-no-color", stuck.ID)

	// The apply that lost its lock writes nothing more.
	status, body = client.do(t, http.MethodPost, statePath(name, stuck.ID), []byte(`{"version":4}`), nil)
	assert.Equal(t, http.StatusConflict, status, "POST under the released lock: %s", body)
	status, after := client.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state after the release: %s", after)
	assert.Equal(t, before, after, "neither the release nor the late write changed the state")

	out, err = ws.run(t, "force-unlock", "-force", "-no-color", stuck.ID)
	assert.Error(t, err, "force-unlock with no lock held must fail:\n%s", out)

	next := uniqueName("next")
	ws.mustRun(t, applyArgs(next, 0)...)
	status, state := client.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state after the next apply: %s", state)
	assertStateHolds(t, state, next)
}

// TestStateBackend_DeleteRemoves deletes a stored state: the state route and
// the object-storage API both find nothing afterwards, and tofu starts from
// an empty state.
func TestStateBackend_DeleteRemoves(t *testing.T) {
	tenant := newStateTenant(t, "delete")
	name := uniqueName("delete")

	ws := newTofuWorkspace(t, restEndpoint(), name, tenant)
	requireNoState(t, tenant, name)
	ws.initBackend(t)
	ws.mustRun(t, applyArgs(uniqueName("marker"), 0)...)

	client := newStateClient(t, restEndpoint(), tenant)
	status, body := client.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state before DELETE: %s", body)

	status, body = client.do(t, http.MethodDelete, statePath(name, ""), nil, nil)
	require.Equal(t, http.StatusOK, status, "DELETE the state: %s", body)

	status, body = client.getState(t, name)
	assert.Equal(t, http.StatusNotFound, status, "GET the state after DELETE: %s", body)
	status, body = client.getObject(t, name, tenant.id)
	assert.Equal(t, http.StatusNotFound, status, "GET the object after DELETE: %s", body)

	out, err := ws.run(t, "state", "list", "-no-color")
	require.Error(t, err, "tofu state list after DELETE: %s", out)
	assert.Contains(t, out, "No state file was found", "tofu finds no state once it is deleted")

	fresh := uniqueName("marker")
	ws.mustRun(t, applyArgs(fresh, 0)...)
	status, body = client.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state after a new apply: %s", body)
	assertStateHolds(t, body, fresh)
}

// TestStateBackend_NoClientCertRefused calls the endpoint over TLS that
// trusts the cluster but presents no client certificate: every method is
// refused, tofu cannot apply, and the stored state is unchanged.
func TestStateBackend_NoClientCertRefused(t *testing.T) {
	tenant := newStateTenant(t, "nocert")
	name := uniqueName("nocert")
	marker := uniqueName("marker")

	ws := newTofuWorkspace(t, restEndpoint(), name, tenant)
	requireNoState(t, tenant, name)
	ws.initBackend(t)
	ws.mustRun(t, applyArgs(marker, 0)...)
	owner := newStateClient(t, restEndpoint(), tenant)
	status, before := owner.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state as its owner: %s", before)

	anonymous := newStateClient(t, restEndpoint(), nil)
	refused := []int{http.StatusUnauthorized, http.StatusForbidden}
	status, body := anonymous.getState(t, name)
	assert.Contains(t, refused, status, "GET without a client certificate: %s", body)
	assert.NotContains(t, string(body), marker, "a refused GET leaks no state")
	status, body = anonymous.do(t, http.MethodPost, statePath(name, ""), []byte(`{"version":4}`), nil)
	assert.Contains(t, refused, status, "POST without a client certificate: %s", body)
	status, body = anonymous.lock(t, name, newLockInfo(uniqueName("anon")))
	assert.Contains(t, refused, status, "LOCK without a client certificate: %s", body)
	status, body = anonymous.do(t, http.MethodDelete, statePath(name, ""), nil, nil)
	assert.Contains(t, refused, status, "DELETE without a client certificate: %s", body)

	// A valid bearer of the tenant's operator, which holds the permission,
	// does not stand in for the certificate.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	bearer, err := helpers.NewTenantAdminSession(restEndpoint(), &helpers.ProvisionedTenant{
		TenantID: tenant.id, AdminCertPEM: tenant.certPEM, AdminKeyPEM: tenant.keyPEM,
	}).Bearer(ctx)
	require.NoError(t, err, "log the operator in")
	withBearer := http.Header{"Authorization": {"Bearer " + bearer}, "X-Tenant-Id": {tenant.id}}
	status, body = anonymous.do(t, http.MethodGet, "/api/v1/objects/"+stateKeyspace+name, nil, withBearer)
	require.Equal(t, http.StatusOK, status, "the bearer is valid and holds objstore:get: %s", body)
	status, body = anonymous.do(t, http.MethodGet, statePath(name, ""), nil, withBearer)
	assert.Equal(t, http.StatusForbidden, status, "GET with a bearer and no client certificate: %s", body)
	assert.NotContains(t, string(body), marker, "a refused GET leaks no state")

	certless := newTofuWorkspace(t, restEndpoint(), name, nil)
	out, err := certless.run(t, "init", "-input=false", "-no-color")
	if err == nil {
		out, err = certless.run(t, applyArgs(uniqueName("anon"), 0)...)
	}
	assert.Error(t, err, "tofu without a client certificate must not apply:\n%s", out)

	status, after := owner.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state as its owner afterwards: %s", after)
	assert.Equal(t, before, after, "refused callers changed nothing")
}

// TestStateBackend_OtherTenantRefused has a second tenant address the first
// tenant's state by name: it reads nothing, its lock and delete act on its own
// empty state, a tenant header naming the first tenant changes nothing, and
// the first tenant's state and lock are untouched.
func TestStateBackend_OtherTenantRefused(t *testing.T) {
	owner := newStateTenant(t, "owner")
	other := newStateTenant(t, "other")
	name := uniqueName("shared")
	marker := uniqueName("marker")

	ws := newTofuWorkspace(t, restEndpoint(), name, owner)
	requireNoState(t, owner, name)
	ws.initBackend(t)
	ws.mustRun(t, applyArgs(marker, 0)...)
	ownerClient := newStateClient(t, restEndpoint(), owner)
	status, before := ownerClient.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state as its owner: %s", before)

	// The owner holds the lock for the rest of the test.
	ownerLock := newLockInfo(uniqueName("owner"))
	status, body := ownerClient.lock(t, name, ownerLock)
	require.Equal(t, http.StatusOK, status, "LOCK as the owner: %s", body)

	otherClient := newStateClient(t, restEndpoint(), other)
	claimOwner := http.Header{}
	claimOwner.Set("X-Tenant-ID", owner.id)

	status, body = otherClient.getState(t, name)
	assert.Equal(t, http.StatusNotFound, status, "the other tenant's GET finds no state of its own: %s", body)
	assert.NotContains(t, string(body), marker, "the other tenant reads none of the owner's state")
	status, body = otherClient.do(t, http.MethodGet, statePath(name, ""), nil, claimOwner)
	assert.Equal(t, http.StatusNotFound, status, "a tenant header naming the owner does not change the tenant: %s", body)
	assert.NotContains(t, string(body), marker, "the tenant header reads none of the owner's state")
	status, body = otherClient.getObject(t, name, owner.id)
	assert.NotEqual(t, http.StatusOK, status, "the other tenant reads the owner's object: %s", body)
	assert.NotContains(t, string(body), marker, "the object API reads none of the owner's state")

	// The other tenant's lock is its own: the owner's lock neither blocks it
	// nor is reported to it, and releasing it leaves the owner's lock held.
	otherLock := newLockInfo(uniqueName("other"))
	status, body = otherClient.lock(t, name, otherLock)
	require.Equal(t, http.StatusOK, status, "the other tenant locks its own state of that name: %s", body)
	assert.NotContains(t, string(body), ownerLock.ID, "the other tenant is never shown the owner's lock")
	require.Equal(t, http.StatusOK, otherClient.unlock(t, name, otherLock), "the other tenant unlocks its own lock")
	assert.NotEqual(t, http.StatusOK, otherClient.unlock(t, name, ownerLock), "the other tenant cannot release the owner's lock")

	status, body = otherClient.do(t, http.MethodDelete, statePath(name, ""), nil, claimOwner)
	assert.Equal(t, http.StatusOK, status, "the other tenant's DELETE acts on its own empty state: %s", body)

	// The owner's state and lock are untouched.
	status, after := ownerClient.getState(t, name)
	require.Equal(t, http.StatusOK, status, "GET the state as its owner afterwards: %s", after)
	assert.Equal(t, before, after, "the other tenant changed nothing of the owner's state")
	probe := newLockInfo(uniqueName("probe"))
	status, body = ownerClient.lock(t, name, probe)
	require.Equal(t, http.StatusLocked, status, "the owner's lock is still held: %s", body)
	var held lockInfo
	require.NoError(t, json.Unmarshal(body, &held), "423 body is lock info: %s", body)
	assert.Equal(t, ownerLock.ID, held.ID, "the owner's own lock still holds")
	require.Equal(t, http.StatusOK, ownerClient.unlock(t, name, ownerLock), "the owner unlocks")
}
