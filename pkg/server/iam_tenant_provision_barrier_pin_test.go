//go:build !integration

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

import (
	"bytes"
	"context"
	"crypto"
	"crypto/tls"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/pkg/barrierinit"
	"github.com/jeremyhahn/go-qrdb/pkg/bootstrap"
	"github.com/jeremyhahn/go-qrdb/pkg/clusterseal"
	"github.com/jeremyhahn/go-qrdb/pkg/seal"
	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	"github.com/jeremyhahn/go-qrdb/pkg/user"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// adminKeyThumbprint is the thumbprint of the key an admin CSR carried.
func adminKeyThumbprint(t *testing.T, admin tls.Certificate) string {
	t.Helper()
	signer, ok := admin.PrivateKey.(crypto.Signer)
	require.True(t, ok, "the admin key %T signs", admin.PrivateKey)
	thumbprint, err := user.PublicKeySPKIThumbprint(signer.Public())
	require.NoError(t, err)
	return thumbprint
}

// startSealEnabledCAServer starts a whole server whose node has a system
// barrier, so it serves tenant barriers, and whose CA signs admin CSRs.
func startSealEnabledCAServer(t *testing.T) *Server {
	t.Helper()
	cfg := createTestConfig(t)
	certFile, keyFile := writeOperatorPair(t, t.TempDir())
	cfg.Security.TLSEnabled = true
	cfg.Security.TLSClientAuth = false
	cfg.Security.TLSCertFile = certFile
	cfg.Security.TLSKeyFile = keyFile
	cfg.Security.TLSCAFile = certFile
	cfg.IAM.SPIFFETrustDomain = testTrustDomain
	cfg.CA.KeysDir = filepath.Join(t.TempDir(), "ca-keys")
	return startSealEnabledServer(t, cfg)
}

// TestTenantProvisioner_CertModePinsTheAdminKeyOnTheNode proves that the node
// that provisioned a tenant from an admin CSR verifies the first init of that
// tenant's barrier against the key in the CSR: the init another tenant's admin
// signed is refused, and the one the tenant's own admin signed initializes the
// barrier.
func TestTenantProvisioner_CertModePinsTheAdminKeyOnTheNode(t *testing.T) {
	srv := startSealEnabledCAServer(t)
	ctx := context.Background()
	acme := provisionCertModeTenant(t, srv.iamComponents, "acme")
	globex := provisionCertModeTenant(t, srv.iamComponents, "globex")

	node := srv.qrdbNodeServices()
	require.NotNil(t, node)
	require.NotNil(t, node.BarrierInit, "a node with a system barrier serves tenant barriers")
	for tenantID, admin := range map[string]tls.Certificate{"acme": acme, "globex": globex} {
		pinned, err := node.BarrierInit.TenantFirstAdmin(ctx, tenantID)
		require.NoError(t, err)
		assert.Equal(t, adminKeyThumbprint(t, admin), pinned, "the barrier of %s is pinned to the key in its admin's CSR", tenantID)
	}

	initAcme := func(signer crypto.PrivateKey) error {
		statement, err := barrierinit.SignTenantInit(signer.(crypto.Signer), "acme", string(seal.StrategyNone), time.Now())
		require.NoError(t, err)
		_, err = node.Tenant.TenantBarrierInitWithStrategy(ctx, "acme", nil, 0, 0, seal.StrategyNone, nil,
			qrdbtenant.WithInitStatement(statement))
		return err
	}
	var refused *barrierinit.InitStatementError
	require.ErrorAs(t, initAcme(globex.PrivateKey), &refused, "another tenant's admin cannot sign the init")
	assert.Equal(t, barrierinit.ReasonWrongSigner, refused.Reason)
	require.NoError(t, initAcme(acme.PrivateKey), "the tenant's own admin signs the init")
}

// A pin failure on a running node leaves nothing that stands in the way of a
// retry with the same CSR: the admin's login factor goes with the admin.
func TestTenantProvisioner_CertModePinFailureOnTheNodeRecoversWithTheSameCSR(t *testing.T) {
	srv := startSealEnabledCAServer(t)
	ctx := context.Background()
	components, ok := srv.iamComponents.(*iamComponents)
	require.True(t, ok, "%T", srv.iamComponents)
	p := srv.newTenantProvisioner(components)
	nodePins := p.barrierPins
	p.barrierPins = func() (bootstrap.FirstAdminPinner, error) {
		return barrierinit.NewPins(&memoryPinKV{refuse: true}), nil
	}
	req := certRequest(t, "admin")
	_, err := p.Provision(ctx, req)
	require.ErrorIs(t, err, errPinStore)

	p.barrierPins = nodePins
	retried, err := p.Provision(ctx, req)
	require.NoError(t, err)
	pin, err := srv.qrdbNodeServices().BarrierInit.TenantFirstAdmin(ctx, provisionTenantID)
	require.NoError(t, err)
	assert.Equal(t, retried.AdminCertThumbprint, pin)
}

var errPinStore = errors.New("system store unavailable")

// memoryPinKV is an in-memory system store for barrier pins. It refuses every
// write with errPinStore while refuse is set.
type memoryPinKV struct {
	mu     sync.Mutex
	values map[string][]byte
	refuse bool
}

func (kv *memoryPinKV) Get(_ context.Context, key string) ([]byte, bool, error) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	value, found := kv.values[key]
	return value, found, nil
}

func (kv *memoryPinKV) PutIf(_ context.Context, key string, expected, value []byte) (bool, error) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	if kv.refuse {
		return false, errPinStore
	}
	if !bytes.Equal(kv.values[key], expected) {
		return false, nil
	}
	kv.values[key] = bytes.Clone(value)
	return true, nil
}

func (kv *memoryPinKV) Scan(_ context.Context, prefix string) (map[string][]byte, error) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	found := make(map[string][]byte)
	for key, value := range kv.values {
		if strings.HasPrefix(key, prefix) {
			found[key] = value
		}
	}
	return found, nil
}

// withBarrierPins gives the fixture's provisioner go-qrdb's own pins over an in-memory
// system store, and returns both.
func withBarrierPins(f *provisionFixture) (*barrierinit.Pins, *memoryPinKV) {
	kv := &memoryPinKV{values: make(map[string][]byte)}
	pins := barrierinit.NewPins(kv)
	f.p.barrierPins = func() (bootstrap.FirstAdminPinner, error) { return pins, nil }
	return pins, kv
}

// requirePin asserts that thumbprint is the pin of the tenant's barrier.
func requirePin(t *testing.T, pins *barrierinit.Pins, thumbprint string) {
	t.Helper()
	pin, err := pins.FirstAdmin(context.Background(), clusterseal.TenantBarrier(provisionTenantID))
	require.NoError(t, err)
	require.Equal(t, thumbprint, pin)
}

// certRequest is a cert-mode provision of username into the tenant, with a CSR
// over a new key.
func certRequest(t *testing.T, username string) *service.IAMProvisionTenantRequest {
	t.Helper()
	return &service.IAMProvisionTenantRequest{
		IsolationType: qrdbsdk.TenantIsolationPrefix,
		TenantID:      provisionTenantID,
		AdminUsername: username,
		AdminCSRPEM:   string(makeCSRPEM(t, username)),
	}
}

func TestTenantProvisioner_CertModeRerunKeepsThePin(t *testing.T) {
	f := newProvisionFixture(t)
	pins, _ := withBarrierPins(f)
	req := certRequest(t, "admin")
	first, err := f.p.Provision(context.Background(), req)
	require.NoError(t, err)
	requirePin(t, pins, first.AdminCertThumbprint)

	_, err = f.p.Provision(context.Background(), req)
	require.NoError(t, err, "the same call again succeeds")
	requirePin(t, pins, first.AdminCertThumbprint)

	_, err = f.p.Provision(context.Background(), certRequest(t, "admin"))
	require.NoError(t, err, "a re-run certifies no key, so the key in its CSR is not pinned either")
	requirePin(t, pins, first.AdminCertThumbprint)
}

// A tenant provisioned before its admin was pinned gets the pin from a re-run:
// the key bound to the admin, not the one in the re-run's CSR.
func TestTenantProvisioner_CertModeRerunPinsTheKeyOfTheExistingAdmin(t *testing.T) {
	f := newProvisionFixture(t)
	first, _ := provisionCertTenant(t, f, provisionTenantID)
	pins, _ := withBarrierPins(f)
	requirePin(t, pins, "")

	_, err := f.p.Provision(context.Background(), certRequest(t, "admin"))
	require.NoError(t, err)
	requirePin(t, pins, first.AdminCertThumbprint)
}

func TestTenantProvisioner_CertModeRefusesAKeyOtherThanThePinnedOne(t *testing.T) {
	f := newProvisionFixture(t)
	ctx := context.Background()
	pins, _ := withBarrierPins(f)
	first, err := f.p.Provision(ctx, certRequest(t, "admin"))
	require.NoError(t, err)

	resp, err := f.p.Provision(ctx, certRequest(t, "operator"))
	assert.Nil(t, resp, "a certificate over a key that is not pinned is not handed out")
	var pinErr *TenantProvisionBarrierPinError
	require.ErrorAs(t, err, &pinErr)
	assert.Equal(t, provisionTenantID, pinErr.TenantID)
	assert.Contains(t, err.Error(), provisionTenantID)
	var conflict *barrierinit.AnchorConflictError
	require.ErrorAs(t, err, &conflict)
	requirePin(t, pins, first.AdminCertThumbprint)

	_, err = f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "operator")
	assert.Error(t, err, "the admin the refused call created is rolled back")
	kept, err := f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "admin")
	require.NoError(t, err)
	assert.Equal(t, first.AdminUserID, kept.ID)
}

// A re-run whose existing admin holds a key other than the pinned one is
// refused, and the admin, which the call did not create, is kept.
func TestTenantProvisioner_CertModeRerunConflictKeepsTheExistingAdmin(t *testing.T) {
	f := newProvisionFixture(t)
	ctx := context.Background()
	first, _ := provisionCertTenant(t, f, provisionTenantID)
	pins, _ := withBarrierPins(f)
	require.NoError(t, pins.PinFirstAdmin(ctx, clusterseal.TenantBarrier(provisionTenantID), "another-key"))

	resp, err := f.p.Provision(ctx, certRequest(t, "admin"))
	assert.Nil(t, resp)
	var conflict *barrierinit.AnchorConflictError
	require.ErrorAs(t, err, &conflict)
	requirePin(t, pins, "another-key")
	kept, err := f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "admin")
	require.NoError(t, err)
	assert.Equal(t, first.AdminUserID, kept.ID)
}

func TestTenantProvisioner_CertModePinFailureRollsBackAndARetryRecovers(t *testing.T) {
	f := newProvisionFixture(t)
	ctx := context.Background()
	pins, kv := withBarrierPins(f)
	kv.refuse = true
	req := certRequest(t, "admin")

	resp, err := f.p.Provision(ctx, req)
	assert.Nil(t, resp, "a tenant whose admin could not be pinned is not reported as provisioned")
	var pinErr *TenantProvisionBarrierPinError
	require.ErrorAs(t, err, &pinErr)
	assert.ErrorIs(t, err, errPinStore)
	_, err = f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "admin")
	assert.Error(t, err, "the admin is rolled back")
	_, err = f.c.tenantManager.GetTenant(ctx, provisionTenantID)
	assert.NoError(t, err, "the tenant is kept for the retry")

	kv.refuse = false
	retried, err := f.p.Provision(ctx, req)
	require.NoError(t, err)
	assert.NotEmpty(t, retried.AdminCertPEM)
	requirePin(t, pins, retried.AdminCertThumbprint)
}

func TestTenantProvisioner_CertModePinFailureWithAFailedRollbackSaysSo(t *testing.T) {
	storage := iam.NewMemoryStorage()
	f := newProvisionFixtureOver(t, storage, undeletableUserStorage{storage})
	_, kv := withBarrierPins(f)
	kv.refuse = true

	_, err := f.p.Provision(context.Background(), certRequest(t, "admin"))
	var rollbackErr *TenantProvisionRollbackError
	require.ErrorAs(t, err, &rollbackErr)
	assert.ErrorIs(t, err, errPinStore)
	assert.ErrorIs(t, err, errUserDelete)
}

// undeletableFactors refuses every factor deletion with errFactorStore.
type undeletableFactors struct{ qrdbsdk.UserAuthFactorServicer }

func (undeletableFactors) Delete(context.Context, string, bool) error { return errFactorStore }

// A login factor the rollback cannot delete is reported, and the account it
// belonged to is deleted all the same.
func TestTenantProvisioner_CertModePinFailureReportsAFactorItCannotDelete(t *testing.T) {
	f := newProvisionFixture(t)
	ctx := context.Background()
	_, kv := withBarrierPins(f)
	kv.refuse = true
	f.p.factors = func() qrdbsdk.UserAuthFactorServicer { return undeletableFactors{f.factors} }

	_, err := f.p.Provision(ctx, certRequest(t, "admin"))
	var rollbackErr *TenantProvisionRollbackError
	require.ErrorAs(t, err, &rollbackErr)
	assert.ErrorIs(t, err, errPinStore)
	assert.ErrorIs(t, err, errFactorStore)
	_, err = f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "admin")
	assert.Error(t, err, "the account is deleted")
}

// A call that fails before the pin leaves none: the retry may bring a new key.
func TestTenantProvisioner_CertModeFailedEnrollmentLeavesNoPin(t *testing.T) {
	f := newProvisionFixture(t)
	pins, _ := withBarrierPins(f)
	f.p.certLoginFactors = newFailingCertLoginFactorEnroller(t)

	_, err := f.p.Provision(context.Background(), certRequest(t, "admin"))
	require.ErrorIs(t, err, errFactorStore)
	requirePin(t, pins, "")
}

func TestTenantProvisioner_InviteModePinsNothing(t *testing.T) {
	f := newProvisionFixture(t)
	pins, _ := withBarrierPins(f)
	_, err := f.p.Provision(context.Background(), inviteRequest())
	require.NoError(t, err)
	requirePin(t, pins, "")
}

// A server whose node was built with the seal but has no pins to offer refuses
// the provision before it writes anything.
func TestTenantProvisioner_CertModeNeedsTheBarrierPinsOfASealedNode(t *testing.T) {
	f := newProvisionFixture(t)
	f.srv.nodeSealEnabled = true

	_, err := f.p.Provision(context.Background(), certRequest(t, "admin"))
	var unavailableErr *TenantProvisionUnavailableError
	require.ErrorAs(t, err, &unavailableErr)
	assert.Equal(t, "tenant barrier pins", unavailableErr.Seam)
	f.requireNoTenant(t)
}
