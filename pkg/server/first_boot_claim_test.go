//go:build !integration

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

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// shortenFirstBootClaimTimings makes claims poll, renew and expire in
// milliseconds for the duration of a test. Tests calling it do not run in
// parallel: the timings are package variables.
func shortenFirstBootClaimTimings(t *testing.T) {
	t.Helper()
	lease, renew, poll := firstBootClaimLease, firstBootClaimRenewEvery, firstBootClaimPoll
	firstBootClaimLease = 200 * time.Millisecond
	firstBootClaimRenewEvery = 20 * time.Millisecond
	firstBootClaimPoll = 10 * time.Millisecond
	t.Cleanup(func() {
		firstBootClaimLease, firstBootClaimRenewEvery, firstBootClaimPoll = lease, renew, poll
	})
}

// bannerRecorder collects every first-boot banner printed while it is
// installed, from any goroutine.
type bannerRecorder struct {
	mu      sync.Mutex
	banners []adminEnrollmentBanner
}

func (r *bannerRecorder) all() []adminEnrollmentBanner {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]adminEnrollmentBanner(nil), r.banners...)
}

func recordFirstBootBanners(t *testing.T) *bannerRecorder {
	t.Helper()
	r := &bannerRecorder{}
	prev := writeFirstBootBannerFn
	writeFirstBootBannerFn = func(_ interface{ WriteString(string) (int, error) }, b adminEnrollmentBanner) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.banners = append(r.banners, b)
	}
	t.Cleanup(func() { writeFirstBootBannerFn = prev })
	return r
}

// firstBootNode is one replica: its own server and data dir, the shared CA.
func firstBootNode(t *testing.T, ca *fakeTrustedCA) *Server {
	t.Helper()
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	srv.xkmsCA = ca
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	return srv
}

func seedFirstBootClaim(t *testing.T, c *iamComponents, holder string, expiresAt time.Time) []byte {
	t.Helper()
	value, err := json.Marshal(firstBootClaimRecord{Holder: holder, ExpiresAt: expiresAt})
	require.NoError(t, err)
	stored, err := c.firstBootClaims.PutIfAbsent(context.Background(), firstBootClaimKey, value)
	require.NoError(t, err)
	require.True(t, stored)
	return value
}

func requireFirstBootClaimGone(t *testing.T, c *iamComponents) {
	t.Helper()
	value, err := c.firstBootClaims.Get(context.Background(), firstBootClaimKey)
	if err != nil {
		require.True(t, dberrors.IsNotFound(err), "reading the released claim: %v", err)
		return
	}
	assert.Nil(t, value, "the first-boot claim must be released")
}

func activeAdminAssignments(t *testing.T, c *iamComponents) []*iam.AdminAssignment {
	t.Helper()
	assignments, err := c.adminManager.ListAssignments(tenantctx.WithTenant(context.Background(), qrdbsdk.SystemTenantID), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	return assignments
}

func TestFirstBootBootstrap_ThreeNodesInParallelIssueOneCredential(t *testing.T) {
	// Replicas start in parallel. Before the claim, a node arriving while
	// another was between first boot and the grant reissued the credential,
	// revoking the one the first node was delivering.
	for i := 0; i < 5; i++ {
		t.Run(fmt.Sprintf("iteration-%d", i), func(t *testing.T) {
			shortenFirstBootClaimTimings(t)
			banners := recordFirstBootBanners(t)
			c, factors := buildTestIAMComponentsWithFactors(t)
			ca := newFakeTrustedCA(t)
			nodes := []*Server{firstBootNode(t, ca), firstBootNode(t, ca), firstBootNode(t, ca)}
			ctx := context.Background()

			start := make(chan struct{})
			errs := make([]error, len(nodes))
			var wg sync.WaitGroup
			for n, srv := range nodes {
				wg.Add(1)
				go func(n int, srv *Server) {
					defer wg.Done()
					<-start
					errs[n] = srv.firstBootBootstrap(ctx, c)
				}(n, srv)
			}
			close(start)
			wg.Wait()
			for n, err := range errs {
				require.NoError(t, err, "node %d", n)
			}

			var delivered []adminEnrollmentBanner
			for _, b := range banners.all() {
				if b.CertPath != "" && b.KeyPath != "" {
					delivered = append(delivered, b)
				}
			}
			require.Len(t, delivered, 1, "exactly one node delivers the admin credential")

			pem, err := os.ReadFile(delivered[0].CertPath)
			require.NoError(t, err)
			cert, err := parseCertLoginPEM(pem)
			require.NoError(t, err)
			admin, err := c.identityStore.GetUserByUsername(ctx, qrdbsdk.SystemTenantID, bootstrapAdminUsername)
			require.NoError(t, err)
			assert.Equal(t, qrdbsdk.ComputeSPKIThumbprint(cert), admin.SPKIThumbprint(),
				"the delivered certificate must be the one bound to the admin")
			requireActiveCertFactor(t, factors, cert)

			assert.Len(t, activeAdminAssignments(t, c), 1, "exactly one super-admin grant")
			requireFirstBootClaimGone(t, c)
		})
	}
}

func TestFirstBootBootstrap_ThreeNodesReEnteringInParallelReissueOneCredential(t *testing.T) {
	// The reviewer's race: a replica re-entering first boot (admin user
	// present, grant missing) while another re-enters too would reissue a
	// second certificate and revoke the one being delivered. The claim and
	// its recheck let exactly one node reissue.
	for i := 0; i < 5; i++ {
		t.Run(fmt.Sprintf("iteration-%d", i), func(t *testing.T) {
			shortenFirstBootClaimTimings(t)
			banners := recordFirstBootBanners(t)
			c, factors := buildTestIAMComponentsWithFactors(t)
			ca := newFakeTrustedCA(t)
			nodes := []*Server{firstBootNode(t, ca), firstBootNode(t, ca), firstBootNode(t, ca)}
			ctx := context.Background()

			// Boot 1, serial: makes the admin user exist.
			require.NoError(t, nodes[0].firstBootBootstrap(ctx, c))
			first := banners.all()
			require.Len(t, first, 1)
			firstPEM, err := os.ReadFile(first[0].CertPath)
			require.NoError(t, err)
			firstCert, err := parseCertLoginPEM(firstPEM)
			require.NoError(t, err)

			// Make it a re-entry: the user survives, the grant is gone.
			assignments := activeAdminAssignments(t, c)
			require.Len(t, assignments, 1)
			require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithTenant(ctx, qrdbsdk.SystemTenantID), assignments[0].ID))

			start := make(chan struct{})
			errs := make([]error, len(nodes))
			var wg sync.WaitGroup
			for n, srv := range nodes {
				wg.Add(1)
				go func(n int, srv *Server) {
					defer wg.Done()
					<-start
					errs[n] = srv.firstBootBootstrap(ctx, c)
				}(n, srv)
			}
			close(start)
			wg.Wait()
			for n, err := range errs {
				require.NoError(t, err, "node %d", n)
			}

			var delivered []adminEnrollmentBanner
			for _, b := range banners.all()[1:] {
				if b.CertPath != "" && b.KeyPath != "" {
					delivered = append(delivered, b)
				}
			}
			require.Len(t, delivered, 1, "exactly one node reissues and delivers the admin credential")

			pem, err := os.ReadFile(delivered[0].CertPath)
			require.NoError(t, err)
			cert, err := parseCertLoginPEM(pem)
			require.NoError(t, err)
			assert.NotEqual(t, qrdbsdk.ComputeSPKIThumbprint(firstCert), qrdbsdk.ComputeSPKIThumbprint(cert),
				"the delivered credential is the reissued one")

			admin, err := c.identityStore.GetUserByUsername(ctx, qrdbsdk.SystemTenantID, bootstrapAdminUsername)
			require.NoError(t, err)
			assert.Equal(t, qrdbsdk.ComputeSPKIThumbprint(cert), admin.SPKIThumbprint(),
				"the delivered certificate must be the one bound to the admin")
			requireActiveCertFactor(t, factors, cert)

			_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSCredentialKey(firstCert))
			require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError), "the superseded certificate must not resolve for login")
			_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSSPKICredentialKey(firstCert))
			require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError), "the superseded certificate must not resolve for login")

			assert.Len(t, activeAdminAssignments(t, c), 1, "exactly one super-admin grant")
			requireFirstBootClaimGone(t, c)
		})
	}
}

func TestFirstBootBootstrap_WaitsForAHeldClaimThenFindsTheAdministrator(t *testing.T) {
	shortenFirstBootClaimTimings(t)
	banners := recordFirstBootBanners(t)
	c, _ := buildTestIAMComponentsWithFactors(t)
	srv := firstBootNode(t, newFakeTrustedCA(t))
	ctx := context.Background()

	// Another node holds the claim and is mid-bootstrap.
	seeded := seedFirstBootClaim(t, c, "other-node", time.Now().Add(time.Minute))

	done := make(chan error, 1)
	go func() { done <- srv.firstBootBootstrap(ctx, c) }()

	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("first boot returned while another node held the claim: %v", err)
	default:
	}
	assert.Empty(t, banners.all(), "a waiting node delivers nothing")
	_, err := c.identityStore.GetUserByUsername(ctx, qrdbsdk.SystemTenantID, bootstrapAdminUsername)
	require.Error(t, err, "a waiting node creates no admin")

	// The other node finishes: the administrator exists, the claim is released.
	admin := seedActiveUser(t, c, bootstrapAdminUsername, "admin@example.test")
	_, err = c.adminManager.CreateAssignment(tenantctx.WithTenant(ctx, qrdbsdk.SystemTenantID), iam.CreateAdminAssignmentOptions{
		UserID:    admin.ID,
		AdminRole: iam.AdminRoleSuperAdmin,
		TenantIDs: nil,
		GrantedBy: "system:first-boot",
	})
	require.NoError(t, err)
	deleted, err := c.firstBootClaims.CompareAndDelete(ctx, firstBootClaimKey, seeded)
	require.NoError(t, err)
	require.True(t, deleted)

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("first boot did not finish after the claim was released")
	}
	assert.Empty(t, banners.all(), "the waiting node must not reissue the credential")
	after, err := c.identityStore.GetUserByUsername(ctx, qrdbsdk.SystemTenantID, bootstrapAdminUsername)
	require.NoError(t, err)
	assert.Equal(t, admin.SPKIThumbprint(), after.SPKIThumbprint(), "the admin's binding is untouched")
	assert.Len(t, activeAdminAssignments(t, c), 1)
}

func TestFirstBootBootstrap_TakesOverAnExpiredClaim(t *testing.T) {
	shortenFirstBootClaimTimings(t)
	banners := recordFirstBootBanners(t)
	c, _ := buildTestIAMComponentsWithFactors(t)
	srv := firstBootNode(t, newFakeTrustedCA(t))

	seedFirstBootClaim(t, c, "dead-node", time.Now().Add(-time.Hour))

	require.NoError(t, srv.firstBootBootstrap(context.Background(), c))
	recorded := banners.all()
	require.Len(t, recorded, 1)
	assert.NotEmpty(t, recorded[0].CertPath)
	assert.Len(t, activeAdminAssignments(t, c), 1)
	requireFirstBootClaimGone(t, c)
}

func TestFirstBootBootstrap_RefusesWithoutAGuardedStore(t *testing.T) {
	banners := recordFirstBootBanners(t)
	c, _ := buildTestIAMComponentsWithFactors(t)
	c.firstBootClaims = nil
	srv := firstBootNode(t, newFakeTrustedCA(t))
	ctx := context.Background()

	err := srv.firstBootBootstrap(ctx, c)
	var fbErr *FirstBootBootstrapError
	require.ErrorAs(t, err, &fbErr)
	assert.Equal(t, "take first-boot claim", fbErr.Op)
	assert.ErrorIs(t, err, ErrTenantStoreNotAtomic)

	_, lookupErr := c.identityStore.GetUserByUsername(ctx, qrdbsdk.SystemTenantID, bootstrapAdminUsername)
	assert.Error(t, lookupErr, "no admin may be created without the claim")
	assert.Empty(t, banners.all())
	assert.Empty(t, activeAdminAssignments(t, c))
}

func TestFirstBootClaim_LostClaimCancelsTheWork(t *testing.T) {
	shortenFirstBootClaimTimings(t)
	c, _ := buildTestIAMComponentsWithFactors(t)
	ctx := context.Background()

	claim, err := acquireFirstBootClaim(ctx, c.firstBootClaims, nil)
	require.NoError(t, err)
	held, stop := claim.hold(ctx)

	other, err := json.Marshal(firstBootClaimRecord{Holder: "other-node", ExpiresAt: time.Now().Add(time.Minute)})
	require.NoError(t, err)
	// Hold the claim's lock so a renewal cannot change the value in between.
	claim.mu.Lock()
	swapped, err := c.firstBootClaims.CompareAndSwap(ctx, firstBootClaimKey, claim.value, other)
	claim.mu.Unlock()
	require.NoError(t, err)
	require.True(t, swapped)

	select {
	case <-held.Done():
	case <-time.After(time.Second):
		t.Fatal("losing the claim must cancel the held context")
	}
	var lost *FirstBootClaimLostError
	assert.True(t, errors.As(context.Cause(held), &lost), "cause: %v", context.Cause(held))

	require.ErrorAs(t, stop(), &lost)
	value, err := c.firstBootClaims.Get(ctx, firstBootClaimKey)
	require.NoError(t, err)
	assert.Equal(t, other, value, "the other holder's claim must be left in place")
}

// stallingClaimStore stalls one node's claim renewals and claim reads until
// release is closed, as a store or a runtime pause would stall a holder. The
// stalled call then runs with the context it was given.
type stallingClaimStore struct {
	firstBootClaimStore
	paused  chan struct{} // closed when the first claim read stalls
	release chan struct{}
	once    sync.Once
}

func newStallingClaimStore(inner firstBootClaimStore) *stallingClaimStore {
	return &stallingClaimStore{firstBootClaimStore: inner, paused: make(chan struct{}), release: make(chan struct{})}
}

func (s *stallingClaimStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	<-s.release
	return s.firstBootClaimStore.CompareAndSwap(ctx, key, expected, next)
}

func (s *stallingClaimStore) Get(ctx context.Context, key string) ([]byte, error) {
	if key == firstBootClaimKey {
		s.once.Do(func() { close(s.paused) })
		<-s.release
	}
	return s.firstBootClaimStore.Get(ctx, key)
}

func TestFirstBootBootstrap_PausedHolderLosesTheClaimToATakeover(t *testing.T) {
	// The reviewer's race: node A holds the claim, its renewal stalls past
	// the lease and A itself is paused inside the bootstrap. Node B takes the
	// expired claim over and completes first boot. When A resumes it must stop
	// without delivering a second credential or granting a second admin.
	shortenFirstBootClaimTimings(t)
	banners := recordFirstBootBanners(t)
	c, _ := buildTestIAMComponentsWithFactors(t)
	ca := newFakeTrustedCA(t)
	nodeA, nodeB := firstBootNode(t, ca), firstBootNode(t, ca)
	ctx := context.Background()

	stalling := newStallingClaimStore(c.firstBootClaims)
	componentsA := *c
	componentsA.firstBootClaims = stalling

	errA := make(chan error, 1)
	go func() { errA <- nodeA.firstBootBootstrap(ctx, &componentsA) }()

	var resultA error
	finishedA := false
	select {
	case <-stalling.paused:
	case resultA = <-errA:
		// A reached its fence before the claim check: it already stopped.
		finishedA = true
	case <-time.After(10 * time.Second):
		t.Fatal("node A never reached the claim check")
	}

	require.NoError(t, nodeB.firstBootBootstrap(ctx, c), "node B takes over the stalled claim")

	close(stalling.release)
	if !finishedA {
		select {
		case resultA = <-errA:
		case <-time.After(10 * time.Second):
			t.Fatal("node A never returned after it resumed")
		}
	}
	var lost *FirstBootClaimLostError
	require.ErrorAs(t, resultA, &lost, "node A must stop on the lost claim")

	var delivered []adminEnrollmentBanner
	for _, b := range banners.all() {
		if b.CertPath != "" && b.KeyPath != "" {
			delivered = append(delivered, b)
		}
	}
	require.Len(t, delivered, 1, "exactly one admin credential is delivered")
	assert.Len(t, activeAdminAssignments(t, c), 1, "exactly one super-admin grant")
	requireFirstBootClaimGone(t, c)
}
