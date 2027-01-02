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
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// =============================================================================
// A server with no administrator does not start (#57)
// =============================================================================
//
// Reproduced from a real boot: a data directory with no iam.spiffe_trust_domain
// configured logged
//
//	"First-boot bootstrap failed — no admin credential will be created this boot"
//
// at WARN and then CARRIED ON SERVING, answering /health/ready with 200 while no
// admin user, no admin assignment and no certificate existed. Readiness knows
// only about raft, so it had nothing to say about administrability.
//
// The warning was also visible only because that boot ran at --log-level warn.
// At error level it would have been silent, while the sibling branch in
// firstBootBootstrap deliberately writes its banner to stderr "NOT the
// structured logger — so operators see it regardless of log level".
//
// Two halves, two harnesses. The startService tests below stub the IAM seam,
// so they prove that a *NoAdministratorError reaching startService refuses the
// boot. That initializeIAMComponents PRODUCES one is proved against the
// fresh-install fixture (first_boot_fresh_install_test.go), which reaches the
// refusal on a real node where no first-boot has run. Reverting the producer to
// warn-and-carry-on fails
// TestInitializeIAMComponents_RefusesWhenFirstBootFailsOnAFreshInstall.

// serverReadyForIAMInit builds a server whose qrdb node is up, which is what
// startService requires before it reaches IAM initialization at all.
func serverReadyForIAMInit(t *testing.T) *Server {
	t.Helper()
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { closeStartedService(t, srv) })
	return srv
}

// stubIAMSeamErr makes the IAM seam fail with err.
func stubIAMSeamErr(err error) {
	seamMu.Lock()
	initIAMComponentsFn = func(_ *Server) (service.IAMComponents, error) { return nil, err }
	seamMu.Unlock()
}

// TestStartService_RefusesWhenFirstBootCreatedNoAdministrator is the
// reproduction of the observed sequence.
func TestStartService_RefusesWhenFirstBootCreatedNoAdministrator(t *testing.T) {
	saveAndRestoreLifecycleSeams(t)
	// THE SHAPE PRODUCTION ACTUALLY BUILDS. firstBootBootstrap wraps the
	// sentinel in a *FirstBootBootstrapError before initializeIAMComponents
	// wraps that. A fake that hands the sentinel over directly skips the
	// intermediate wrapper — and it was exactly that shortcut which hid the fact
	// that the cause used to be unreachable through it.
	stubIAMSeamErr(&NoAdministratorError{Cause: &FirstBootBootstrapError{
		Op:    "issue admin certificate",
		Cause: ErrNoSPIFFETrustDomain,
	}})

	err := serverReadyForIAMInit(t).startService()
	require.Error(t, err, "the server started with no administrator; it must refuse")

	var noAdmin *NoAdministratorError
	require.True(t, errors.As(err, &noAdmin),
		"err = %v, want a *NoAdministratorError — asserting merely that startup "+
			"failed would pass on any unrelated failure", err)
	// Both must resolve THROUGH the real wrapper chain: the class of failure and
	// the specific cause.
	assert.ErrorIs(t, err, ErrFirstBootBootstrap,
		"the failure class is unreachable via errors.Is")
	assert.ErrorIs(t, err, ErrNoSPIFFETrustDomain,
		"the specific cause is unreachable via errors.Is — a program cannot tell "+
			"a misconfiguration from any other boot failure, even though the "+
			"message prints it")
}

// TestStartService_RefusesForANonConfigBootstrapFailureToo defends the WIDTH of
// the rule.
//
// The cause does not grade the severity: a missing config line and corrupt
// storage leave the same hole. This exists so a future "surely corrupt storage
// can carry on" change has to argue with a test rather than with a comment.
func TestStartService_RefusesForANonConfigBootstrapFailureToo(t *testing.T) {
	saveAndRestoreLifecycleSeams(t)
	corrupt := errors.New("first-boot: admin assignment store is corrupt")
	stubIAMSeamErr(&NoAdministratorError{Cause: corrupt})

	err := serverReadyForIAMInit(t).startService()

	var noAdmin *NoAdministratorError
	require.True(t, errors.As(err, &noAdmin),
		"a non-config bootstrap failure was tolerated: %v", err)
	assert.ErrorIs(t, err, corrupt, "the cause is unreachable")
}

// TestStartService_MustNotReportSuccessWithNoAdministrator is the PROPERTY.
//
// The defect was never "a warning was logged" — it was a live server answering
// /health/ready with 200 while nobody could administer it. Start() builds the
// service facade and only then starts the API servers, so the single thing that
// keeps a listener from ever coming up is startService REFUSING. Success here is
// what would let the boot walk on to startRESTServer.
//
// SCOPE, STATED RATHER THAN IMPLIED: this does NOT assert that nothing capable
// of answering readiness exists. The QuicBaaS facade is wired EARLIER in
// startService than the IAM initialization, so at the moment of refusal it is
// already constructed. The guarantee comes from Start() aborting before
// startRESTServer, not from the facade being absent.
func TestStartService_MustNotReportSuccessWithNoAdministrator(t *testing.T) {
	saveAndRestoreLifecycleSeams(t)
	stubIAMSeamErr(&NoAdministratorError{Cause: ErrNoSPIFFETrustDomain})

	srv := serverReadyForIAMInit(t)

	require.Error(t, srv.startService(),
		"startService reported SUCCESS with no administrator. Start() treats that "+
			"as permission to continue, so the next step is startRESTServer and "+
			"the result is a live /health/ready answering 200 for a server nobody "+
			"can administer — the defect itself")
}

// TestStartService_StartsWhenIAMInitSucceeds is the REGRESSION DIRECTION THAT
// MATTERS MOST: a false refusal bricks a deployment.
//
// The refusal must be reachable only through an IAM failure. With the seam
// reporting success, startService must complete — otherwise every healthy boot
// is now a failed boot.
func TestStartService_StartsWhenIAMInitSucceeds(t *testing.T) {
	saveAndRestoreLifecycleSeams(t)
	seamMu.Lock()
	initIAMComponentsFn = func(_ *Server) (service.IAMComponents, error) { return nil, nil }
	seamMu.Unlock()

	require.NoError(t, serverReadyForIAMInit(t).startService(),
		"a boot whose IAM initialization succeeded was refused")
}

// TestNoAdministratorError_TellsTheOperatorWhatToDo covers the text itself,
// because it is the first thing every misconfigured operator reads.
func TestNoAdministratorError_TellsTheOperatorWhatToDo(t *testing.T) {
	msg := (&NoAdministratorError{Cause: ErrNoSPIFFETrustDomain}).Error()

	for _, want := range []string{
		"refuses to start",        // what happened
		"nobody can administer",   // why it is fatal
		"iam.spiffe_trust_domain", // the cause carries its own remedy
		"will resume",             // true in the fresh AND the partial case
	} {
		assert.Contains(t, msg, want,
			"the message omits %q, leaving the operator without it", want)
	}

	// The remedy belongs to the CAUSE, not to this wrapper: a hardcoded example
	// would be wrong for every other cause.
	generic := (&NoAdministratorError{Cause: errors.New("storage is corrupt")}).Error()
	assert.NotContains(t, generic, "iam.spiffe_trust_domain",
		"the wrapper hardcodes one cause's remedy")
	assert.Contains(t, generic, "storage is corrupt")
}

// TestNoAdministratorError_CauselessStillReads is the invalid-input half: a
// wrapper built with no cause must still produce a usable message and must not
// panic reaching for one.
func TestNoAdministratorError_CauselessStillReads(t *testing.T) {
	err := &NoAdministratorError{}

	msg := err.Error()
	assert.Contains(t, msg, "refuses to start")
	assert.NotContains(t, msg, "cause:", "no cause must not be printed as an empty one")
	assert.NoError(t, errors.Unwrap(err), "a causeless wrapper unwraps to nothing")
}

// TestNoAdministratorError_WithholdsResumeForTheOneUnresumableCause covers the
// single cause the closing reassurance is FALSE for. An undelivered bundle
// cannot be resumed by restarting: the certificate is already bound and qrdb's
// idempotent first-boot will not reissue it, so every restart lands on the same
// refusal. The composed message used to carry both remedies at once, with the
// wrong one last, and an operator who follows the last one restarts forever.
func TestNoAdministratorError_WithholdsResumeForTheOneUnresumableCause(t *testing.T) {
	// The shape the refusal actually reaches the operator in: the bundle failure
	// wrapped by the bootstrap wrapper, wrapped by the refusal.
	err := &NoAdministratorError{Cause: &FirstBootBootstrapError{
		Op:    "deliver admin bundle",
		Cause: &AdminBundleNotDeliveredError{},
	}}

	msg := err.Error()
	assert.NotContains(t, msg, "will resume",
		"the operator is told to restart into a boot that refuses identically, "+
			"contradicting the wipe-and-re-bootstrap remedy in the same sentence")
	assert.Contains(t, msg, "wipe and re-bootstrap",
		"withholding the reassurance must not also lose the real remedy")
	assert.Contains(t, msg, "refuses to start", "the refusal itself must still be stated")

	// The suppression is keyed on the SENTINEL, so it survives the wrapping
	// above rather than depending on a direct-cause comparison.
	assert.ErrorIs(t, err, ErrAdminBundleNotDelivered)
}

// TestNoAdministratorError_KeepsResumeForEveryOtherCause is the other half, and
// the one that matters more: withholding the reassurance too widely sends an
// operator to wipe state that a restart would have recovered.
func TestNoAdministratorError_KeepsResumeForEveryOtherCause(t *testing.T) {
	for name, cause := range map[string]error{
		"a missing config value": ErrNoSPIFFETrustDomain,
		"an unrelated failure":   errors.New("storage is corrupt"),
		"a wrapped failure":      &FirstBootBootstrapError{Op: "list admin assignments", Cause: errors.New("no leader")},
	} {
		t.Run(name, func(t *testing.T) {
			msg := (&NoAdministratorError{Cause: cause}).Error()
			assert.Contains(t, msg, "will resume",
				"a resumable failure must say so, or the operator wipes recoverable state")
		})
	}
}

// =============================================================================
// FirstBootBootstrapError must not swallow its cause
// =============================================================================

// TestFirstBootBootstrapError_ReachesBothSentinelAndCause is the regression for
// the Unwrap fix. It used to return the sentinel ALONE, so the specific cause
// was legible to a human in the message and invisible to errors.Is.
func TestFirstBootBootstrapError_ReachesBothSentinelAndCause(t *testing.T) {
	err := &FirstBootBootstrapError{Op: "issue admin certificate", Cause: ErrNoSPIFFETrustDomain}

	assert.ErrorIs(t, err, ErrFirstBootBootstrap, "the failure class must stay reachable")
	assert.ErrorIs(t, err, ErrNoSPIFFETrustDomain,
		"the cause is unreachable: a program cannot act on a failure it cannot identify")
}

// TestFirstBootBootstrapError_CauselessIsStillTheFailureClass covers the
// invalid-input half: a wrapper built without a cause must still report the
// class and must not panic formatting a nil.
func TestFirstBootBootstrapError_CauselessIsStillTheFailureClass(t *testing.T) {
	err := &FirstBootBootstrapError{Op: "list admin assignments"}

	assert.ErrorIs(t, err, ErrFirstBootBootstrap)
	assert.Equal(t, "first-boot bootstrap: list admin assignments", err.Error())
	assert.False(t, errors.Is(err, ErrNoSPIFFETrustDomain),
		"a causeless wrapper must not match an unrelated cause")
}

// TestAdminBundleNotDeliveredError_SaysWhatToDo covers the message an operator
// sees in the state it describes, and the sentinel a program matches on.
func TestAdminBundleNotDeliveredError_SaysWhatToDo(t *testing.T) {
	err := &AdminBundleNotDeliveredError{}

	for _, want := range []string{
		"no private key",        // what is missing
		"bound certificate",     // why it matters — the cert is live without its key
		"wipe and re-bootstrap", // the remedy when even a reissue delivered nothing
	} {
		assert.Contains(t, err.Error(), want, "the message omits %q", want)
	}
	assert.ErrorIs(t, err, ErrAdminBundleNotDelivered, "must unwrap to the sentinel")
}

// =============================================================================
// A count is not an administrator
// =============================================================================

// seedActiveUser creates a user who may authenticate, which is what
// hasSystemAdministrator requires of the principal a grant names. It returns the
// record so callers use the id the STORE assigned: the identity store owns the
// identifier space (qrdb's Snowflake in production), so a grant built from an id
// the caller picked would name nobody.
func seedActiveUser(t *testing.T, c *iamComponents, username, email string) *iam.User {
	t.Helper()
	user, err := c.identityStore.CreateUser(context.Background(), qrdbsdk.SystemTenantID,
		iam.CreateUserOptions{
			Email:     email,
			Username:  username,
			Lifecycle: iam.LifecycleActive,
		})
	require.NoError(t, err, "seeding the admin user")
	require.True(t, user.CanAuthenticate(), "the seeded user must be able to authenticate")
	return user
}

// TestHasSystemAdministrator_ACountIsNotAnAdministrator is the core regression.
//
// The check this replaced received `len(assignments)` and asked whether it was
// positive. ListAssignments accepts ANY active admin assignment, so an orphaned
// grant whose user was deleted — or a tenant-scoped administrator with no system
// authority — satisfied it, and bootstrap was skipped for a platform nobody
// could administer. That is the same fail-open #57 exists to remove, reached by
// a longer route.
func TestHasSystemAdministrator_ACountIsNotAnAdministrator(t *testing.T) {
	c := buildTestIAMComponents(t)
	ctx := context.Background()

	adminID := seedActiveUser(t, c, "admin", bootstrapAdminEmail).ID

	systemGrant := &iam.AdminAssignment{UserID: adminID, AdminRole: iam.AdminRoleSuperAdmin}

	cases := map[string]struct {
		assignments []*iam.AdminAssignment
		want        bool
		why         string
	}{
		"a real system administrator": {
			[]*iam.AdminAssignment{systemGrant}, true,
			"a super-admin grant on an existing authenticating user IS an administrator",
		},
		"orphaned grant — the user was deleted": {
			[]*iam.AdminAssignment{{UserID: 424243, AdminRole: iam.AdminRoleSuperAdmin}}, false,
			"an assignment that outlived its user confers nothing, but it is still ACTIVE and still counted by len()",
		},
		"tenant administrator, not a system one": {
			[]*iam.AdminAssignment{{UserID: adminID, AdminRole: iam.AdminRoleSuperAdmin, TenantIDs: []string{"acme"}}}, false,
			"a tenant-scoped grant cannot administer the platform, and first-boot creates the system grant with NO tenant scoping",
		},
		"lower-privilege role": {
			[]*iam.AdminAssignment{{UserID: adminID, AdminRole: iam.AdminRoleTenantAdmin}}, false,
			"a non-super-admin role is not the bootstrap administrator",
		},
		"a nil entry in the listing": {
			[]*iam.AdminAssignment{nil}, false,
			"a nil assignment is not an administrator, and must not panic on the way to that answer",
		},
		"nothing at all": {nil, false, "a fresh install has no administrator"},
		"an orphan ahead of a real administrator": {
			[]*iam.AdminAssignment{
				{UserID: 424243, AdminRole: iam.AdminRoleSuperAdmin},
				systemGrant,
			}, true,
			"the scan must not stop at the first grant that confers nothing — that is " +
				"how a truncated listing would send an administered node back through first-boot",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := hasSystemAdministrator(ctx, c, tc.assignments)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got, tc.why)
		})
	}
}

// TestHasSystemAdministrator_ASuspendedAdminIsNotAnAdministrator covers the
// lifecycle half of the rule.
//
// The account exists and the grant is the right shape, so every structural check
// passes — but the store will not let it log in, so it administers nothing. The
// question is asked of iam.User.CanAuthenticate rather than compared here, so
// this stays true for any non-authenticating lifecycle.
func TestHasSystemAdministrator_ASuspendedAdminIsNotAnAdministrator(t *testing.T) {
	c := buildTestIAMComponents(t)
	ctx := context.Background()

	adminID := seedActiveUser(t, c, "suspended", "suspended@"+qrdbsdk.SystemTenantID+".qrdb.local").ID
	suspended := iam.LifecycleSuspended
	_, err := c.identityStore.UpdateUser(ctx, qrdbsdk.SystemTenantID, adminID,
		iam.UpdateUserOptions{Lifecycle: &suspended})
	require.NoError(t, err, "suspending the admin")

	got, err := hasSystemAdministrator(ctx, c,
		[]*iam.AdminAssignment{{UserID: adminID, AdminRole: iam.AdminRoleSuperAdmin}})
	require.NoError(t, err)
	assert.False(t, got,
		"a grant on an account that cannot authenticate was read as an administrator")
}

// TestHasSystemAdministrator_AnUnreadableStoreFailsClosed is the error-handling
// half: "I could not check" must never be reported as "there is nobody".
//
// Reading it as absence would send an already-bootstrapped node back through
// first-boot on a transient storage fault, and bootstrap would then fail on the
// state it finds — a storage blip escalating into a refused boot.
// errUserRead is unreadableUserStorage's read failure.
var errUserRead = errors.New("user store cannot be read")

// unreadableUserStorage is a user store whose reads fail.
type unreadableUserStorage struct {
	*iam.MemoryStorage
}

func (unreadableUserStorage) GetUser(context.Context, string, uint64) (*iam.User, error) {
	return nil, errUserRead
}

func TestHasSystemAdministrator_AnUnreadableStoreFailsClosed(t *testing.T) {
	c := buildTestIAMComponents(t)
	// A store whose reads fail answers neither "found" nor "not found", which
	// is exactly the "unreadable" class this must fail closed on.
	c.identityStore = iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: unreadableUserStorage{MemoryStorage: iam.NewMemoryStorage()},
		RoleStorage: iam.NewMemoryStorage(),
	})

	got, err := hasSystemAdministrator(context.Background(), c,
		[]*iam.AdminAssignment{{UserID: 40001, AdminRole: iam.AdminRoleSuperAdmin}})

	assert.False(t, got, "no administrator may be reported when the check could not run")
	require.Error(t, err, "an unresolved lookup must be surfaced, not swallowed as absence")
	assert.ErrorIs(t, err, errUserRead, "the store's own failure must stay inspectable")
	assert.ErrorIs(t, err, ErrFirstBootBootstrap,
		"the failure must arrive as a first-boot bootstrap failure so the boot refuses")
	var fb *FirstBootBootstrapError
	require.True(t, errors.As(err, &fb))
	assert.Equal(t, "verify bootstrap administrator", fb.Op,
		"the operation must name the check that could not answer")
}

func TestHasSystemAdministrator_AZeroUserAssignmentConfersNothing(t *testing.T) {
	c := buildTestIAMComponents(t)

	got, err := hasSystemAdministrator(context.Background(), c,
		[]*iam.AdminAssignment{{UserID: 0, AdminRole: iam.AdminRoleSuperAdmin}})

	require.NoError(t, err, "an assignment naming no user is an answer, not a failure")
	assert.False(t, got, "an assignment naming no user makes nobody an administrator")
}

// TestHasSystemAdministrator_AnUnreadableGrantDoesNotHideARealOne keeps the
// fail-closed rule from over-firing.
//
// An unresolved lookup is remembered, not returned immediately: if another
// assignment confirms an administrator outright, the answer is known regardless.
// Returning the error first would refuse a boot that has a perfectly good
// administrator.
func TestHasSystemAdministrator_AnUnreadableGrantDoesNotHideARealOne(t *testing.T) {
	c := buildTestIAMComponents(t)

	adminID := seedActiveUser(t, c, "admin", bootstrapAdminEmail).ID

	got, err := hasSystemAdministrator(context.Background(), c, []*iam.AdminAssignment{
		{UserID: 0, AdminRole: iam.AdminRoleSuperAdmin}, // names no user
		{UserID: adminID, AdminRole: iam.AdminRoleSuperAdmin},
	})

	require.NoError(t, err, "a confirmed administrator settles the question")
	assert.True(t, got)
}

// =============================================================================
// The re-entry that the ordering makes safe
// =============================================================================

// TestFirstBootBootstrap_ReEntersAfterAPostGrantFailureCannotHappen is the
// ordering regression.
//
// Three steps used to run AFTER the super-admin grant was persisted — PIV
// binding, hardware-factor enrollment and bundle delivery — so a failure in any
// of them left the grant behind, and the next boot read it as "already
// bootstrapped" and served with an administrator who had no usable credential.
// The grant is now the LAST step, which is what makes a failed bootstrap
// resumable: this drives a failure at PIV binding and requires that NO grant was
// created, then restarts and requires the retry to complete.
func TestFirstBootBootstrap_ReEntersAfterAPostGrantFailureCannotHappen(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	c := buildTestIAMComponents(t)
	ctx := context.Background()

	var bannerCalled bool
	origPrint := writeFirstBootBannerFn
	writeFirstBootBannerFn = func(_ interface{ WriteString(string) (int, error) }, _ adminEnrollmentBanner) {
		bannerCalled = true
	}
	defer func() { writeFirstBootBannerFn = origPrint }()

	// Boot 1: fails at the PIV binding step.
	srv.config.Auth.BootstrapAdminPIVCertPath = "/no/such/file.pem"
	firstErr := srv.firstBootBootstrap(ctx, c)
	require.Error(t, firstErr, "a missing PIV cert must fail the boot")
	var fb *FirstBootBootstrapError
	require.True(t, errors.As(firstErr, &fb))
	require.Equal(t, "bind bootstrap admin PIV cert", fb.Op,
		"the test must fail at the intended step, not an earlier one")

	assignments, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	assert.Empty(t, assignments,
		"a bootstrap that failed before it finished left a super-admin grant behind. "+
			"The next boot reads that as completion and serves with an administrator "+
			"who never received a credential")

	// Boot 2: the operator fixes the cause and restarts.
	srv.config.Auth.BootstrapAdminPIVCertPath = ""
	require.NoError(t, srv.firstBootBootstrap(ctx, c),
		"re-entry must complete rather than fail on the state boot 1 left behind")
	assert.True(t, bannerCalled, "the restart did not resume bootstrap")

	assignments, err = c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	require.Len(t, assignments, 1, "the completed retry must leave exactly one grant")
	assert.Equal(t, iam.AdminRoleSuperAdmin, assignments[0].AdminRole)
}

// TestFirstBootBootstrap_ReEntryReissuesTheAdminCredential covers a re-entered
// bootstrap: an earlier boot created the admin but the grant is missing.
//
// qrdb's first-boot is idempotent: once the admin user exists it returns no
// certificate, so the operator would hold no private key for the certificate
// bound to them. The re-entry therefore reissues a credential, binds it,
// delivers it before the grant, and revokes the old certificate's login factor
// so the superseded certificate can no longer open an administrator session.
func TestFirstBootBootstrap_ReEntryReissuesTheAdminCredential(t *testing.T) {
	// qrdb's idempotent first boot issues no certificate for an admin
	// that already exists, so a re-entered bootstrap used to have nothing to
	// deliver. The re-entry issues a fresh admin credential, binds its SPKI
	// in place of the undelivered one, delivers it before the grant, and
	// revokes the old certificate's login factor.
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	srv.xkmsCA = newFakeTrustedCA(t)
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	c, factors := buildTestIAMComponentsWithFactors(t)
	ctx := context.Background()

	var banner adminEnrollmentBanner
	restore := captureFirstBootBanner(t, &banner)
	defer restore()

	// Boot 1 completes, which is what makes the admin user exist.
	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	require.NotEmpty(t, banner.CertPath, "boot 1 must have delivered a bundle")
	firstCert, err := os.ReadFile(banner.CertPath)
	require.NoError(t, err)
	admin, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID)
	require.NoError(t, err)
	firstThumb := admin.SPKIThumbprint()
	require.NotEmpty(t, firstThumb)

	// Now destroy the grant, exactly as an operator deleting the assignment (or a
	// boot that failed before writing it) leaves the store. The user survives, so
	// qrdb's first-boot itself has nothing to reissue.
	assignments, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	require.Len(t, assignments, 1)
	require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), assignments[0].ID))
	banner = adminEnrollmentBanner{}

	require.NoError(t, srv.firstBootBootstrap(ctx, c), "a re-entered first boot must deliver a credential")
	require.NotEmpty(t, banner.CertPath, "the re-entry must deliver the reissued bundle")
	require.NotEmpty(t, banner.KeyPath, "the reissued bundle carries its private key")
	secondCert, err := os.ReadFile(banner.CertPath)
	require.NoError(t, err)
	assert.NotEqual(t, firstCert, secondCert, "the delivered certificate must be the reissued one")
	_, err = tls.LoadX509KeyPair(banner.CertPath, banner.KeyPath)
	require.NoError(t, err, "the delivered key must match the reissued certificate")

	admin, err = c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID)
	require.NoError(t, err)
	cert, err := parseCertLoginPEM(secondCert)
	require.NoError(t, err)
	assert.Equal(t, qrdbsdk.ComputeSPKIThumbprint(cert), admin.SPKIThumbprint(),
		"the admin must be bound to the reissued certificate")
	assert.NotEqual(t, firstThumb, admin.SPKIThumbprint())

	after, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Len(t, after, 1, "a delivered re-entry completes with the grant")

	oldCert, err := parseCertLoginPEM(firstCert)
	require.NoError(t, err)
	_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSCredentialKey(oldCert))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError), "the superseded certificate must not resolve for login")
	_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSSPKICredentialKey(oldCert))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError), "the superseded certificate must not resolve for login")
	requireActiveCertFactor(t, factors, cert)
}

func TestFirstBootBootstrap_CSRRetryRemovesTheStaleGeneratedKey(t *testing.T) {
	// A generated-key boot wrote admin.crt and admin.key and stopped before
	// the grant. The retry signs the operator's CSR instead: it must not leave
	// the generated key beside the CSR-signed certificate.
	srv, c, _, _ := bootOnceAndDropTheGrant(t)
	ctx := context.Background()
	keyPath := filepath.Join(srv.config.Storage.DataDir, adminBundleDirName, adminKeyFileName)
	_, err := os.Stat(keyPath)
	require.NoError(t, err, "the generated-key boot must have written admin.key")

	csrPath, operatorKeyPEM := writeTestAdminCSRWithKey(t, t.TempDir())
	srv.config.Auth.BootstrapAdminCSRPath = csrPath

	var banner adminEnrollmentBanner
	restore := captureFirstBootBanner(t, &banner)
	defer restore()

	require.NoError(t, srv.firstBootBootstrap(ctx, c), "the CSR retry must complete")
	require.NotEmpty(t, banner.CertPath)
	assert.Empty(t, banner.KeyPath, "the CSR retry delivers no private key")
	_, err = os.Stat(keyPath)
	require.True(t, os.IsNotExist(err), "the stale generated admin.key must be removed, got %v", err)

	certPEM, err := os.ReadFile(banner.CertPath)
	require.NoError(t, err)
	_, err = tls.X509KeyPair(certPEM, operatorKeyPEM)
	require.NoError(t, err, "admin.crt must be the certificate for the operator's key")

	after, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Len(t, after, 1, "the CSR retry completes with the grant")
}

// requireActiveCertFactor asserts cert resolves to an active mtls factor by
// both its certificate and its SPKI credential key.
func requireActiveCertFactor(t *testing.T, factors *testutil.MemoryUserAuthFactors, cert *x509.Certificate) {
	t.Helper()
	ctx := context.Background()
	for _, key := range [][]byte{iam.MTLSCredentialKey(cert), iam.MTLSSPKICredentialKey(cert)} {
		f, err := factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, key)
		require.NoError(t, err)
		require.NotNil(t, f)
		require.True(t, f.IsActive())
	}
}

func TestFirstBootBootstrap_ReEntryRefusesAnAdminWhoCannotLogIn(t *testing.T) {
	// hasSystemAdministrator reads a suspended, locked or disabled admin as no
	// administrator, so first boot re-enters. qrdb's idempotent first boot
	// accepts the existing user; the re-entry must refuse it before it
	// reissues, delivers or grants anything.
	for _, lifecycle := range []iam.Lifecycle{
		iam.LifecycleSuspended, iam.LifecycleLocked, iam.LifecycleDisabled,
	} {
		t.Run(string(lifecycle), func(t *testing.T) {
			srv := withTempServer(t)
			srv.config.Auth.AllowPasswordAuth = false
			srv.config.Auth.InsecureDevMode = false
			srv.xkmsCA = newFakeTrustedCA(t)
			srv.config.IAM.SPIFFETrustDomain = testTrustDomain
			c, factors := buildTestIAMComponentsWithFactors(t)
			ctx := context.Background()

			var banner adminEnrollmentBanner
			restore := captureFirstBootBanner(t, &banner)
			defer restore()

			require.NoError(t, srv.firstBootBootstrap(ctx, c))
			require.NotEmpty(t, banner.CertPath)
			firstCertPEM, err := os.ReadFile(banner.CertPath)
			require.NoError(t, err)
			firstCert, err := parseCertLoginPEM(firstCertPEM)
			require.NoError(t, err)
			adminID := srv.bootstrapAdminUserID
			admin, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, adminID)
			require.NoError(t, err)
			firstThumb := admin.SPKIThumbprint()
			require.NotEmpty(t, firstThumb)

			l := lifecycle
			_, err = c.identityStore.UpdateUser(ctx, qrdbsdk.SystemTenantID, adminID,
				iam.UpdateUserOptions{Lifecycle: &l})
			require.NoError(t, err, "moving the admin to %s", lifecycle)

			assignments, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{})
			require.NoError(t, err)
			require.Len(t, assignments, 1)
			require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), assignments[0].ID))
			banner = adminEnrollmentBanner{}

			err = srv.firstBootBootstrap(ctx, c)
			require.ErrorIs(t, err, ErrBootstrapAdminUnusable)
			var unusable *BootstrapAdminUnusableError
			require.ErrorAs(t, err, &unusable)
			assert.Equal(t, adminID, unusable.UserID)
			assert.Equal(t, lifecycle, unusable.Lifecycle)

			active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
			require.NoError(t, err)
			assert.Empty(t, active, "an admin nobody can log in as must not be granted super_admin")
			admin, err = c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, adminID)
			require.NoError(t, err)
			assert.Equal(t, firstThumb, admin.SPKIThumbprint(), "nothing may be reissued or rebound")
			assert.Empty(t, banner.CertPath, "no bundle may be delivered")
			requireActiveCertFactor(t, factors, firstCert)
		})
	}
}

func TestBootstrapAdminUnusableError_SaysWhatToDo(t *testing.T) {
	err := &BootstrapAdminUnusableError{UserID: 42, Email: "admin@system.qrdb.local", Lifecycle: iam.LifecycleSuspended}
	msg := err.Error()
	assert.Contains(t, msg, "42")
	assert.Contains(t, msg, "admin@system.qrdb.local")
	assert.Contains(t, msg, string(iam.LifecycleSuspended))
	assert.Contains(t, msg, "reactivate")
	assert.ErrorIs(t, err, ErrBootstrapAdminUnusable)
}

// removeFailingFactorServicer is a factor store whose revocations fail.
type removeFailingFactorServicer struct {
	*testutil.MemoryUserAuthFactors
}

func (removeFailingFactorServicer) Remove(context.Context, string, bool) error {
	return errors.New("injected remove failure")
}

func TestFirstBootBootstrap_ReEntryFailsClosedWhenTheOldFactorCannotBeRevoked(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	srv.xkmsCA = newFakeTrustedCA(t)
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	c, factors := buildTestIAMComponentsWithFactors(t)
	ctx := context.Background()

	var banner adminEnrollmentBanner
	restore := captureFirstBootBanner(t, &banner)
	defer restore()

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	require.NotEmpty(t, banner.CertPath)
	firstPEM, err := os.ReadFile(banner.CertPath)
	require.NoError(t, err)
	firstCert, err := parseCertLoginPEM(firstPEM)
	require.NoError(t, err)

	assignments, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	require.Len(t, assignments, 1)
	require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), assignments[0].ID))
	banner = adminEnrollmentBanner{}

	normal := c.certLoginFactors
	failing, err := iam.NewCertLoginFactorEnroller(removeFailingFactorServicer{factors})
	require.NoError(t, err)
	c.certLoginFactors = failing

	err = srv.firstBootBootstrap(ctx, c)
	var bootErr *FirstBootBootstrapError
	require.ErrorAs(t, err, &bootErr)
	// The bound factor is revoked before the rebind, so its failure is the
	// first one the boot meets.
	assert.Equal(t, "revoke the bound admin login factor", bootErr.Op)
	active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Empty(t, active, "a failed revocation must stop the boot before the grant")
	requireActiveCertFactor(t, factors, firstCert)

	c.certLoginFactors = normal
	require.NoError(t, srv.firstBootBootstrap(ctx, c), "the next boot retries the revocation")
	active, err = c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Len(t, active, 1)
	_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSCredentialKey(firstCert))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError), "the superseded certificate must not resolve for login")
}

// listOmittingFactorServicer lists no factors, as the pinned qrdb List does
// when it skips a factor it cannot read.
type listOmittingFactorServicer struct {
	*testutil.MemoryUserAuthFactors
}

func (listOmittingFactorServicer) List(context.Context, uint64) ([]*qrdbsdk.AuthFactor, error) {
	return nil, nil
}

// oldFactorUnreadableServicer lists no factors and cannot read the factor
// indexed under one credential key.
type oldFactorUnreadableServicer struct {
	*testutil.MemoryUserAuthFactors
	unreadable []byte
}

func (oldFactorUnreadableServicer) List(context.Context, uint64) ([]*qrdbsdk.AuthFactor, error) {
	return nil, nil
}

func (s oldFactorUnreadableServicer) LookupByCredentialKey(ctx context.Context, t qrdbsdk.AuthFactorType, key []byte) (*qrdbsdk.AuthFactor, error) {
	if bytes.Equal(key, s.unreadable) {
		return nil, errors.New("injected unreadable factor")
	}
	return s.MemoryUserAuthFactors.LookupByCredentialKey(ctx, t, key)
}

// bootOnceAndDropTheGrant runs a first boot, deletes its grant so the next
// boot re-enters, and returns the issued certificate.
func bootOnceAndDropTheGrant(t *testing.T) (*Server, *iamComponents, *testutil.MemoryUserAuthFactors, *x509.Certificate) {
	t.Helper()
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	srv.xkmsCA = newFakeTrustedCA(t)
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	c, factors := buildTestIAMComponentsWithFactors(t)
	ctx := context.Background()

	var banner adminEnrollmentBanner
	restore := captureFirstBootBanner(t, &banner)
	t.Cleanup(restore)

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	require.NotEmpty(t, banner.CertPath)
	firstPEM, err := os.ReadFile(banner.CertPath)
	require.NoError(t, err)
	firstCert, err := parseCertLoginPEM(firstPEM)
	require.NoError(t, err)

	assignments, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	require.Len(t, assignments, 1)
	require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), assignments[0].ID))
	return srv, c, factors, firstCert
}

// TestFirstBootBootstrap_ReEntryRevokesTheBoundFactorAListOmits is the
// regression for a List that skips an unreadable factor: the re-entered boot
// must still revoke the admin's bound certificate factor, by its key.
func TestFirstBootBootstrap_ReEntryRevokesTheBoundFactorAListOmits(t *testing.T) {
	srv, c, factors, firstCert := bootOnceAndDropTheGrant(t)
	ctx := context.Background()

	omitting, err := iam.NewCertLoginFactorEnroller(listOmittingFactorServicer{factors})
	require.NoError(t, err)
	c.certLoginFactors = omitting

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSCredentialKey(firstCert))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError), "the old certificate must not resolve by its cert key")
	_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSSPKICredentialKey(firstCert))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError), "the old certificate must not resolve by its SPKI key")

	admin, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID)
	require.NoError(t, err)
	assert.NotEqual(t, qrdbsdk.ComputeSPKIThumbprint(firstCert), admin.SPKIThumbprint())
	active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Len(t, active, 1)
}

// TestFirstBootBootstrap_ReEntryKeepsTheAdminActiveWhenItsOnlyFactorIsReplaced
// covers Codex round 6 finding 2: with password login off, the bound mtls
// factor is the admin's only one. qrdb disables a user whose last factor is
// force-removed, and the fake now refuses a non-forced removal of a last
// factor, so the re-entry must enroll the successor before it revokes.
func TestFirstBootBootstrap_ReEntryKeepsTheAdminActiveWhenItsOnlyFactorIsReplaced(t *testing.T) {
	srv, c, factors, firstCert := bootOnceAndDropTheGrant(t)
	ctx := context.Background()
	requireActiveCertFactor(t, factors, firstCert)

	var banner adminEnrollmentBanner
	restore := captureFirstBootBanner(t, &banner)
	defer restore()

	require.NoError(t, srv.firstBootBootstrap(ctx, c), "replacing the only factor must not fail or disable the admin")
	_, err := factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSSPKICredentialKey(firstCert))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError), "the old factor must be revoked")

	require.NotEmpty(t, banner.CertPath)
	secondPEM, err := os.ReadFile(banner.CertPath)
	require.NoError(t, err)
	second, err := parseCertLoginPEM(secondPEM)
	require.NoError(t, err)
	requireActiveCertFactor(t, factors, second)

	admin, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID)
	require.NoError(t, err)
	assert.True(t, admin.CanAuthenticate(), "the admin must still be able to log in")
}

// TestFirstBootBootstrap_ReEntryStopsWhenTheBoundFactorCannotBeRead ensures a
// bound factor the store cannot read stops the boot before the grant and
// before the rebind, so the next boot retries the same factor.
func TestFirstBootBootstrap_ReEntryStopsWhenTheBoundFactorCannotBeRead(t *testing.T) {
	srv, c, factors, firstCert := bootOnceAndDropTheGrant(t)
	ctx := context.Background()
	firstThumb := qrdbsdk.ComputeSPKIThumbprint(firstCert)

	normal := c.certLoginFactors
	unreadable, err := iam.NewCertLoginFactorEnroller(oldFactorUnreadableServicer{
		MemoryUserAuthFactors: factors,
		unreadable:            iam.MTLSSPKICredentialKey(firstCert),
	})
	require.NoError(t, err)
	c.certLoginFactors = unreadable

	err = srv.firstBootBootstrap(ctx, c)
	var bootErr *FirstBootBootstrapError
	require.ErrorAs(t, err, &bootErr)
	assert.Equal(t, "revoke the bound admin login factor", bootErr.Op)
	active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Empty(t, active, "an unreadable bound factor must stop the boot before the grant")
	admin, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID)
	require.NoError(t, err)
	assert.Equal(t, firstThumb, admin.SPKIThumbprint(), "the binding must stay on the unrevoked certificate")
	requireActiveCertFactor(t, factors, firstCert)

	c.certLoginFactors = normal
	require.NoError(t, srv.firstBootBootstrap(ctx, c), "the next boot retries the bound factor")
	_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSCredentialKey(firstCert))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError))
	_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSSPKICredentialKey(firstCert))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError))
	active, err = c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Len(t, active, 1)
}

// strictListFailingServicer is a factor store whose strict enumeration hits
// an unreadable factor, while its List (like the pinned qrdb List) skips the
// factor and answers with a nil error.
type strictListFailingServicer struct {
	*testutil.MemoryUserAuthFactors
}

var errStrictListUnreadable = errors.New("injected unreadable old factor")

func (strictListFailingServicer) ListStrict(context.Context, uint64) ([]*qrdbsdk.AuthFactor, error) {
	return nil, errStrictListUnreadable
}

// lenientOnlyFactorServicer has no strict enumeration, as go-qrdb's
// UserAuthFactor service does not today.
type lenientOnlyFactorServicer struct {
	qrdbsdk.UserAuthFactorServicer
}

// TestFirstBootBootstrap_ReEntryStopsWhenFactorEnumerationIsIncomplete is the
// go-quicbaas#2992 regression: a re-entered first boot whose superseded-factor
// sweep cannot enumerate every factor of the admin stops before the
// super-admin grant, and the next boot, with a complete enumeration, finishes.
func TestFirstBootBootstrap_ReEntryStopsWhenFactorEnumerationIsIncomplete(t *testing.T) {
	cases := []struct {
		name  string
		wrap  func(*testutil.MemoryUserAuthFactors) qrdbsdk.UserAuthFactorServicer
		cause error
	}{
		{
			name: "an unreadable old factor",
			wrap: func(f *testutil.MemoryUserAuthFactors) qrdbsdk.UserAuthFactorServicer {
				return strictListFailingServicer{f}
			},
			cause: errStrictListUnreadable,
		},
		{
			name: "no strict enumeration",
			wrap: func(f *testutil.MemoryUserAuthFactors) qrdbsdk.UserAuthFactorServicer {
				return lenientOnlyFactorServicer{f}
			},
			cause: iam.ErrStrictFactorListingUnavailable,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, c, factors, _ := bootOnceAndDropTheGrant(t)
			ctx := context.Background()

			normal := c.certLoginFactors
			incomplete, err := iam.NewCertLoginFactorEnroller(tc.wrap(factors))
			require.NoError(t, err)
			c.certLoginFactors = incomplete

			err = srv.firstBootBootstrap(ctx, c)
			var bootErr *FirstBootBootstrapError
			require.ErrorAs(t, err, &bootErr)
			assert.Equal(t, "enumerate admin login factors", bootErr.Op)
			require.ErrorAs(t, err, new(*iam.CertLoginFactorEnumerationError))
			require.ErrorIs(t, err, tc.cause)
			active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
			require.NoError(t, err)
			assert.Empty(t, active, "an incomplete factor enumeration must stop the boot before the grant")

			c.certLoginFactors = normal
			require.NoError(t, srv.firstBootBootstrap(ctx, c), "the next boot retries the sweep")
			active, err = c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
			require.NoError(t, err)
			assert.Len(t, active, 1)
		})
	}
}

// TestFirstBootBootstrap_CreatingBootSkipsTheSupersededSweep pins that the
// boot which creates the admin does not need a strict enumeration: the user
// it just created has no factor an earlier boot enrolled.
func TestFirstBootBootstrap_CreatingBootSkipsTheSupersededSweep(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	srv.xkmsCA = newFakeTrustedCA(t)
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	c, factors := buildTestIAMComponentsWithFactors(t)
	lenient, err := iam.NewCertLoginFactorEnroller(lenientOnlyFactorServicer{factors})
	require.NoError(t, err)
	c.certLoginFactors = lenient
	ctx := context.Background()

	var banner adminEnrollmentBanner
	restore := captureFirstBootBanner(t, &banner)
	defer restore()

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	require.NotEmpty(t, banner.CertPath)
	pemBytes, err := os.ReadFile(banner.CertPath)
	require.NoError(t, err)
	cert, err := parseCertLoginPEM(pemBytes)
	require.NoError(t, err)
	requireActiveCertFactor(t, factors, cert)
	active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Len(t, active, 1)
}

// TestFirstBoot_EnumerationErrorKeepsPriorCredential pins that a re-entered
// first boot enumerates the admin's factors strictly BEFORE it changes any
// credential: when the enumeration fails, the certificate bound by the
// earlier boot stays bound and its factor stays active, so the bundle the
// operator already holds still logs in.
func TestFirstBoot_EnumerationErrorKeepsPriorCredential(t *testing.T) {
	srv, c, factors, firstCert := bootOnceAndDropTheGrant(t)
	ctx := context.Background()
	firstThumb := qrdbsdk.ComputeSPKIThumbprint(firstCert)

	incomplete, err := iam.NewCertLoginFactorEnroller(strictListFailingServicer{factors})
	require.NoError(t, err)
	c.certLoginFactors = incomplete

	err = srv.firstBootBootstrap(ctx, c)
	require.ErrorAs(t, err, new(*FirstBootBootstrapError))
	require.ErrorAs(t, err, new(*iam.CertLoginFactorEnumerationError))
	require.ErrorIs(t, err, errStrictListUnreadable)

	admin, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID)
	require.NoError(t, err)
	assert.Equal(t, firstThumb, admin.SPKIThumbprint(), "a failed enumeration must leave the prior binding untouched")
	requireActiveCertFactor(t, factors, firstCert)
	all, err := factors.List(ctx, srv.bootstrapAdminUserID)
	require.NoError(t, err)
	activeFactors := 0
	for _, f := range all {
		if f.IsActive() {
			activeFactors++
		}
	}
	assert.Equal(t, 1, activeFactors, "a failed enumeration must enroll no new factor")
	active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Empty(t, active)
}

// strictListOnceServicer is a factor store whose strict enumeration answers
// completely once and fails on every later call: the enumeration a re-entry
// takes before it changes the credential succeeds, and any second one after
// the change would fail.
type strictListOnceServicer struct {
	*testutil.MemoryUserAuthFactors
	calls *int
}

func (s strictListOnceServicer) ListStrict(ctx context.Context, userID uint64) ([]*qrdbsdk.AuthFactor, error) {
	*s.calls++
	if *s.calls > 1 {
		return nil, errStrictListUnreadable
	}
	return s.MemoryUserAuthFactors.ListStrict(ctx, userID)
}

// TestFirstBoot_SweepUsesTheEnumerationTakenBeforeTheCredentialChange pins
// that a re-entered first boot sweeps superseded factors from the
// enumeration it took before it changed any credential. An enumeration
// failing after the rebind would leave the delivered bundle dead and the
// successor undelivered; with the snapshot the boot completes, the
// superseded and the bound factors are revoked, and the store is
// enumerated only once.
func TestFirstBoot_SweepUsesTheEnumerationTakenBeforeTheCredentialChange(t *testing.T) {
	srv, c, factors, firstCert := bootOnceAndDropTheGrant(t)
	ctx := context.Background()
	old := enrollSupersededFirstBootFactor(t, c, srv.bootstrapAdminUserID)

	calls := 0
	once, err := iam.NewCertLoginFactorEnroller(strictListOnceServicer{MemoryUserAuthFactors: factors, calls: &calls})
	require.NoError(t, err)
	c.certLoginFactors = once

	var banner adminEnrollmentBanner
	restore := captureFirstBootBanner(t, &banner)
	defer restore()

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	assert.Equal(t, 1, calls, "the sweep must reuse the enumeration taken before the credential change")
	for _, cert := range []*x509.Certificate{firstCert, old} {
		_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSSPKICredentialKey(cert))
		require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError))
	}
	require.NotEmpty(t, banner.CertPath)
	secondPEM, err := os.ReadFile(banner.CertPath)
	require.NoError(t, err)
	second, err := parseCertLoginPEM(secondPEM)
	require.NoError(t, err)
	requireActiveCertFactor(t, factors, second)
	active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Len(t, active, 1)
}

// enrollSupersededFirstBootFactor enrolls, for the admin, a first-boot mtls
// factor of a certificate that is not bound: the factor an earlier boot
// enrolled and a sweep has not yet revoked.
func enrollSupersededFirstBootFactor(t *testing.T, c *iamComponents, userID uint64) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	old := selfSigned(t, key, big.NewInt(2992))
	require.NoError(t, enrollAdminCertLoginFactor(context.Background(), c, qrdbsdk.SystemTenantID, userID, old, adminCertBindingSourceFirstBoot))
	return old
}

// TestFirstBoot_CALessRetryAfterFailedSweepRefusesGrant pins that a boot
// without a certificate authority, re-entering after a boot whose
// superseded-factor sweep did not complete, never grants super-admin while
// a superseded first-boot factor may still log in. A later boot with the CA
// completes the recovery.
func TestFirstBoot_CALessRetryAfterFailedSweepRefusesGrant(t *testing.T) {
	srv, c, factors, _ := bootOnceAndDropTheGrant(t)
	ctx := context.Background()
	old := enrollSupersededFirstBootFactor(t, c, srv.bootstrapAdminUserID)

	normal := c.certLoginFactors
	incomplete, err := iam.NewCertLoginFactorEnroller(strictListFailingServicer{factors})
	require.NoError(t, err)
	c.certLoginFactors = incomplete
	require.Error(t, srv.firstBootBootstrap(ctx, c), "the sweep cannot enumerate")

	ca := srv.xkmsCA
	srv.xkmsCA = nil
	for _, tc := range []struct {
		name     string
		enroller *iam.CertLoginFactorEnroller
	}{
		{name: "enumeration still failing", enroller: incomplete},
		{name: "enumeration complete", enroller: normal},
	} {
		c.certLoginFactors = tc.enroller
		err = srv.firstBootBootstrap(ctx, c)
		var bootErr *FirstBootBootstrapError
		require.ErrorAs(t, err, &bootErr, tc.name)
		active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
		require.NoError(t, err)
		assert.Empty(t, active, "%s: a CA-less retry must not grant while a superseded factor may log in", tc.name)
		requireActiveCertFactor(t, factors, old)
	}

	srv.xkmsCA = ca
	c.certLoginFactors = normal
	require.NoError(t, srv.firstBootBootstrap(ctx, c), "a boot with the CA completes the recovery")
	_, err = factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSSPKICredentialKey(old))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError))
	active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	require.Len(t, active, 1)

	// With the recovery complete, only the bound factor is active, so a
	// CA-less re-entry is no longer refused.
	require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), active[0].ID))
	srv.xkmsCA = nil
	require.NoError(t, srv.firstBootBootstrap(ctx, c), "a CA-less retry after a completed recovery")
	active, err = c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Len(t, active, 1)
}

// TestFirstBoot_CALessRetryWithoutIssuedCertificateCompletes pins that a
// deployment without a certificate authority, which never issued a
// certificate, still completes a re-entered first boot, with no strict
// enumeration needed.
func TestFirstBoot_CALessRetryWithoutIssuedCertificateCompletes(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	srv.xkmsCA = nil
	c, factors := buildTestIAMComponentsWithFactors(t)
	checked, err := iam.NewCertLoginFactorEnroller(checkedLenientFactorServicer{factors, factors})
	require.NoError(t, err)
	c.certLoginFactors = checked
	ctx := context.Background()

	var banner adminEnrollmentBanner
	restore := captureFirstBootBanner(t, &banner)
	defer restore()

	for boot := 1; boot <= 2; boot++ {
		require.NoError(t, srv.firstBootBootstrap(ctx, c), "boot %d", boot)
		assignments, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{})
		require.NoError(t, err)
		require.Len(t, assignments, 1, "boot %d", boot)
		if boot == 1 {
			require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), assignments[0].ID))
		}
	}
}

// checkedLenientFactorServicer offers what go-qrdb's UserAuthFactor service
// does: the lenient List and the fail-closed active-factor check, and no
// strict enumeration.
type checkedLenientFactorServicer struct {
	qrdbsdk.UserAuthFactorServicer
	qrdbsdk.ActiveFactorChecker
}

// activeCheckFailingServicer fails only the active-factor check.
type activeCheckFailingServicer struct {
	*testutil.MemoryUserAuthFactors
}

var errActiveCheckUnreadable = errors.New("injected unreadable active-factor check")

func (activeCheckFailingServicer) HasActiveFactor(context.Context, uint64) (bool, error) {
	return false, errActiveCheckUnreadable
}

// clearAdminCertBinding empties the SPKI binding of the bootstrap admin.
func clearAdminCertBinding(t *testing.T, srv *Server, c *iamComponents) {
	t.Helper()
	ctx := context.Background()
	empty := ""
	_, err := c.identityStore.UpdateUser(ctx, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID, iam.UpdateUserOptions{SPKICertThumbprint: &empty})
	require.NoError(t, err)
	user, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID)
	require.NoError(t, err)
	require.Empty(t, user.SPKIThumbprint())
}

// TestFirstBoot_CALessRetryWithEmptyBindingRefusesActiveFirstBootFactor pins
// that an admin with no certificate binding is not taken for one that never
// had a certificate: an active first-boot factor, or a store that cannot say
// whether there is one, refuses the grant without a CA.
func TestFirstBoot_CALessRetryWithEmptyBindingRefusesActiveFirstBootFactor(t *testing.T) {
	srv, c, factors, firstCert := bootOnceAndDropTheGrant(t)
	ctx := context.Background()
	clearAdminCertBinding(t, srv, c)
	requireActiveCertFactor(t, factors, firstCert)

	ca, normal := srv.xkmsCA, c.certLoginFactors
	srv.xkmsCA = nil
	for _, tc := range []struct {
		name  string
		store qrdbsdk.UserAuthFactorServicer
		want  error
	}{
		{name: "complete store", store: factors},
		{name: "strict enumeration fails", store: strictListFailingServicer{factors}, want: errStrictListUnreadable},
		{name: "active-factor check fails", store: activeCheckFailingServicer{factors}, want: errActiveCheckUnreadable},
		{name: "no active-factor check", store: lenientOnlyFactorServicer{factors}, want: iam.ErrActiveFactorCheckUnavailable},
	} {
		enroller, err := iam.NewCertLoginFactorEnroller(tc.store)
		require.NoError(t, err)
		c.certLoginFactors = enroller
		err = srv.firstBootBootstrap(ctx, c)
		require.ErrorAs(t, err, new(*FirstBootBootstrapError), tc.name)
		if tc.want == nil {
			require.ErrorAs(t, err, new(*adminCertRecoveryPendingError), tc.name)
		} else {
			require.ErrorIs(t, err, tc.want, tc.name)
		}
		assert.Empty(t, activeAdminAssignments(t, c), "%s: nothing may be granted", tc.name)
		requireActiveCertFactor(t, factors, firstCert)
	}

	srv.xkmsCA = ca
	c.certLoginFactors = normal
	require.NoError(t, srv.firstBootBootstrap(ctx, c), "a boot with the CA completes the recovery")
	require.Len(t, activeAdminAssignments(t, c), 1)
	_, err := factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSSPKICredentialKey(firstCert))
	require.ErrorAs(t, err, new(*qrdbsdk.FactorRevokedError))
}

// TestFirstBoot_CALessRetryWithEmptyBindingAcceptsOperatorFactor pins that a
// certificate the operator supplied is not a first-boot credential: with no
// binding and no first-boot factor, the re-entry completes without a CA.
func TestFirstBoot_CALessRetryWithEmptyBindingAcceptsOperatorFactor(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	srv.xkmsCA = nil
	c, factors := buildTestIAMComponentsWithFactors(t)
	ctx := context.Background()
	var banner adminEnrollmentBanner
	defer captureFirstBootBanner(t, &banner)()

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	granted := activeAdminAssignments(t, c)
	require.Len(t, granted, 1)
	require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), granted[0].ID))

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	cert := selfSigned(t, key, big.NewInt(2993))
	require.NoError(t, enrollAdminCertLoginFactor(ctx, c, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID, cert, adminCertBindingSourceBootstrap))
	clearAdminCertBinding(t, srv, c)
	requireActiveCertFactor(t, factors, cert)

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	assert.Len(t, activeAdminAssignments(t, c), 1)
}

// caLessServerWithoutGrant boots a server without a CA and drops the grant, so
// its admin has no certificate, no factor and no delivery record.
func caLessServerWithoutGrant(t *testing.T) (*Server, *iamComponents) {
	t.Helper()
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	srv.xkmsCA = nil
	c, _ := buildTestIAMComponentsWithFactors(t)
	ctx := context.Background()
	var banner adminEnrollmentBanner
	t.Cleanup(captureFirstBootBanner(t, &banner))
	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	granted := activeAdminAssignments(t, c)
	require.Len(t, granted, 1)
	require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), granted[0].ID))
	return srv, c
}

// bindNewAdminCert binds the bootstrap admin to a new certificate without
// enrolling a factor for it.
func bindNewAdminCert(t *testing.T, srv *Server, c *iamComponents) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	cert := selfSigned(t, key, big.NewInt(2994))
	thumbprint := qrdbsdk.ComputeSPKIThumbprint(cert)
	_, err = c.identityStore.UpdateUser(context.Background(), qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID, iam.UpdateUserOptions{SPKICertThumbprint: &thumbprint})
	require.NoError(t, err)
	return cert
}

// TestFirstBoot_CALessRetryAfterFailedDeliveryRefusesGrant pins that a bound
// and enrolled first-boot certificate whose key never reached the operator
// does not make an administrator on a retry without the CA.
func TestFirstBoot_CALessRetryAfterFailedDeliveryRefusesGrant(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Auth.AllowPasswordAuth = false
	srv.config.Auth.InsecureDevMode = false
	srv.xkmsCA = newFakeTrustedCA(t)
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	c, factors := buildTestIAMComponentsWithFactors(t)
	ctx := context.Background()
	var banner adminEnrollmentBanner
	defer captureFirstBootBanner(t, &banner)()

	bound := func() string {
		user, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID)
		require.NoError(t, err)
		return user.SPKIThumbprint()
	}

	// A directory where the key goes makes the real write fail, after the
	// certificate was bound and its factor enrolled.
	keyPath := filepath.Join(srv.config.Storage.DataDir, adminBundleDirName, adminKeyFileName)
	require.NoError(t, os.MkdirAll(keyPath, 0o700))
	require.ErrorAs(t, srv.firstBootBootstrap(ctx, c), new(*FirstBootBootstrapError))
	require.Empty(t, activeAdminAssignments(t, c))
	undelivered := bound()
	require.NotEmpty(t, undelivered)
	enrolled, err := factors.ListStrict(ctx, srv.bootstrapAdminUserID)
	require.NoError(t, err)
	require.Len(t, enrolled, 1)
	require.True(t, enrolled[0].IsActive())
	record, err := readFirstBootDelivery(ctx, c.firstBootClaims)
	require.NoError(t, err)
	require.Nil(t, record)

	ca := srv.xkmsCA
	srv.xkmsCA = nil
	err = srv.firstBootBootstrap(ctx, c)
	require.ErrorAs(t, err, new(*FirstBootBootstrapError))
	require.ErrorAs(t, err, new(*adminCredentialNotDeliveredError))
	require.Empty(t, activeAdminAssignments(t, c), "nobody holds the key of the bound certificate")

	require.NoError(t, os.Remove(keyPath))
	srv.xkmsCA = ca
	require.NoError(t, srv.firstBootBootstrap(ctx, c), "a boot with the CA reissues and delivers")
	require.FileExists(t, keyPath)
	require.NotEqual(t, undelivered, bound())
	delivered, err := firstBootCredentialDelivered(ctx, c.firstBootClaims, srv.bootstrapAdminUserID, bound())
	require.NoError(t, err)
	require.True(t, delivered)
	granted := activeAdminAssignments(t, c)
	require.Len(t, granted, 1)

	require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), granted[0].ID))
	srv.xkmsCA = nil
	require.NoError(t, srv.firstBootBootstrap(ctx, c), "the delivered credential needs no CA")
	assert.Len(t, activeAdminAssignments(t, c), 1)
}

// TestFirstBoot_CALessRetryWithBoundCertWithoutFactorRefuses covers a boot
// that stopped between binding the certificate and enrolling its factor.
func TestFirstBoot_CALessRetryWithBoundCertWithoutFactorRefuses(t *testing.T) {
	srv, c := caLessServerWithoutGrant(t)
	bindNewAdminCert(t, srv, c)

	err := srv.firstBootBootstrap(context.Background(), c)
	require.ErrorAs(t, err, new(*FirstBootBootstrapError))
	require.ErrorAs(t, err, new(*adminCredentialNotDeliveredError))
	assert.Empty(t, activeAdminAssignments(t, c))
}

// TestFirstBoot_CALessRetryWithOperatorCertCompletes pins that a bound
// certificate the operator supplied needs no delivery record.
func TestFirstBoot_CALessRetryWithOperatorCertCompletes(t *testing.T) {
	srv, c := caLessServerWithoutGrant(t)
	ctx := context.Background()
	cert := bindNewAdminCert(t, srv, c)
	require.NoError(t, enrollAdminCertLoginFactor(ctx, c, qrdbsdk.SystemTenantID, srv.bootstrapAdminUserID, cert, adminCertBindingSourceBootstrap))

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	assert.Len(t, activeAdminAssignments(t, c), 1)
}

// TestFirstBoot_CALessRetryWithUnreadableDeliveryRecordRefuses pins that a
// delivery record that cannot be read is not taken for a delivery.
func TestFirstBoot_CALessRetryWithUnreadableDeliveryRecordRefuses(t *testing.T) {
	srv, c, _, _ := bootOnceAndDropTheGrant(t)
	srv.xkmsCA = nil
	c.firstBootClaims = &faultyDeliveryStore{firstBootClaimStore: c.firstBootClaims, getErr: errDeliveryStore}

	err := srv.firstBootBootstrap(context.Background(), c)
	require.ErrorAs(t, err, new(*FirstBootBootstrapError))
	require.ErrorIs(t, err, errDeliveryStore)
	assert.Empty(t, activeAdminAssignments(t, c))
}

// TestFirstBoot_StopsWhenTheDeliveryCannotBeRecorded pins that a boot with the
// CA neither reports nor grants what it could not record.
func TestFirstBoot_StopsWhenTheDeliveryCannotBeRecorded(t *testing.T) {
	srv := firstBootNode(t, newFakeTrustedCA(t))
	c, _ := buildTestIAMComponentsWithFactors(t)
	c.firstBootClaims = &faultyDeliveryStore{firstBootClaimStore: c.firstBootClaims, writeErr: errDeliveryStore}
	banners := recordFirstBootBanners(t)

	err := srv.firstBootBootstrap(context.Background(), c)
	var bootErr *FirstBootBootstrapError
	require.ErrorAs(t, err, &bootErr)
	require.Equal(t, "record admin credential delivery", bootErr.Op)
	require.ErrorIs(t, err, errDeliveryStore)
	assert.Empty(t, activeAdminAssignments(t, c))
	assert.Empty(t, banners.all())
}

// TestFirstBootBootstrap_ReEntryResolvesTheAdminByUsernameNotEmail pins that a
// re-entered first boot resolves the bootstrap administrator by the username
// go-qrdb's first boot verified, not by the configured email: the email is
// mutable, and once it belongs to another account an email lookup would hand
// that account the reissued credential and the super-admin grant.
func TestFirstBootBootstrap_ReEntryResolvesTheAdminByUsernameNotEmail(t *testing.T) {
	srv, c, _, _ := bootOnceAndDropTheGrant(t)
	ctx := context.Background()
	adminID := srv.bootstrapAdminUserID

	admin, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, adminID)
	require.NoError(t, err)
	oldEmail := admin.Email
	moved := "admin-moved@example.test"
	_, err = c.identityStore.UpdateUser(ctx, qrdbsdk.SystemTenantID, adminID, iam.UpdateUserOptions{Email: &moved})
	require.NoError(t, err)
	other := seedActiveUser(t, c, "ops", oldEmail)

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	assert.Equal(t, adminID, srv.bootstrapAdminUserID, "the re-entered boot must resolve the admin it verified")
	active, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	require.Len(t, active, 1)
	assert.Equal(t, adminID, active[0].UserID, "the grant must go to the bootstrap admin, not the address's new owner")
	otherNow, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, other.ID)
	require.NoError(t, err)
	assert.Empty(t, otherNow.SPKIThumbprint(), "no credential may be bound to the address's new owner")
}

// TestFirstBootBootstrap_CALessReEntryStillCompletes is the counterpart that
// keeps the delivery check from over-firing.
//
// A deployment with no CA never had a certificate to deliver; the banner tells
// the operator how to finish enrollment, and that IS its completed state.
// Refusing there would brick every CA-less deployment on its second pass.
func TestFirstBootBootstrap_CALessReEntryStillCompletes(t *testing.T) {
	srv := withTempServer(t)
	require.Nil(t, srv.xkmsCA, "this test is about the CA-less path")
	c := buildTestIAMComponents(t)
	ctx := context.Background()

	var banner adminEnrollmentBanner
	restore := captureFirstBootBanner(t, &banner)
	defer restore()

	require.NoError(t, srv.firstBootBootstrap(ctx, c))
	assert.Empty(t, banner.CertPath, "no CA means no certificate is written")

	assignments, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	require.Len(t, assignments, 1)
	require.NoError(t, c.adminManager.DeleteAssignment(tenantctx.WithSystem(ctx), assignments[0].ID))

	require.NoError(t, srv.firstBootBootstrap(ctx, c),
		"a CA-less re-entry must complete; there was never a bundle to deliver")

	after, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	assert.Len(t, after, 1, "the re-entry must restore the administrator")
}

// TestGrantFirstBootSuperAdmin_SystemScopedOnly pins the SHAPE of the grant the
// rest of this change reads back.
//
// hasSystemAdministrator only accepts a super-admin grant with NO tenant
// scoping, so a first-boot that wrote any other shape would be invisible to the
// next boot's completion check and bootstrap would run forever.
func TestGrantFirstBootSuperAdmin_SystemScopedOnly(t *testing.T) {
	srv := withTempServer(t)
	c := buildTestIAMComponents(t)
	ctx := context.Background()

	adminID := seedActiveUser(t, c, "admin", bootstrapAdminEmail).ID

	require.NoError(t, srv.grantFirstBootSuperAdmin(ctx, c, adminID))

	assignments, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{ActiveOnly: true})
	require.NoError(t, err)
	require.Len(t, assignments, 1)
	assert.Equal(t, iam.AdminRoleSuperAdmin, assignments[0].AdminRole)
	assert.Empty(t, assignments[0].TenantIDs, "the first-boot grant is system-scoped (#357)")
	assert.Equal(t, "system:first-boot", assignments[0].GrantedBy)

	// The shape must satisfy the very check the next boot applies to it.
	administered, err := hasSystemAdministrator(ctx, c, assignments)
	require.NoError(t, err)
	assert.True(t, administered,
		"first-boot wrote a grant its own completion check does not recognise, so "+
			"every subsequent boot would re-run bootstrap")
}

// TestGrantFirstBootSuperAdmin_RejectsAnEmptyUser is the invalid-input half. The
// failure must arrive wrapped so the boot refuses with the first-boot class
// rather than an unclassified storage error.
func TestGrantFirstBootSuperAdmin_RejectsAnEmptyUser(t *testing.T) {
	srv := withTempServer(t)
	c := buildTestIAMComponents(t)

	err := srv.grantFirstBootSuperAdmin(context.Background(), c, 0)
	require.Error(t, err, "a grant naming no user must not be written")
	assert.ErrorIs(t, err, ErrFirstBootBootstrap)
	var fb *FirstBootBootstrapError
	require.True(t, errors.As(err, &fb))
	assert.Equal(t, "create admin assignment", fb.Op)
	assert.True(t, strings.Contains(err.Error(), "user_id"),
		"the message must name the field that was missing: %v", err)
}

// =============================================================================
// The second boot of a real node
// =============================================================================

// TestInitializeIAMComponents_SecondBootDoesNotReBootstrap runs the whole IAM
// initialization TWICE against the embedded qrdb node — the store production
// actually uses — and requires the second pass to skip bootstrap.
//
// This is the counterweight to every refusal above, and it needs the real store
// rather than the in-memory one: the grant first-boot writes names the user by
// qrdb's Snowflake id, and hasSystemAdministrator resolves that id back to the
// user record. If that round trip did not hold, an administered node would
// re-enter first-boot on every restart — and with a CA configured it would then
// refuse to start at all, bricking a healthy deployment on a change that was
// supposed to protect it.
func TestInitializeIAMComponents_SecondBootDoesNotReBootstrap(t *testing.T) {
	srv := newFreshInstallNode(t)
	banners := countFirstBootBanners(t)

	first, err := srv.initializeIAMComponents()
	require.NoError(t, err, "the first boot must bootstrap an administrator")
	require.NotNil(t, first)
	require.Equal(t, 1, *banners, "first boot must announce the enrollment")

	ctx := context.Background()
	assignments, err := first.GetAdminManager().ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{
		ActiveOnly: true,
		AdminRole:  iam.AdminRoleSuperAdmin,
	})
	require.NoError(t, err)
	require.Len(t, assignments, 1, "first boot must leave exactly one system grant")

	// The grant must be recognisable as an administrator through the REAL store,
	// which is the round trip this test exists for.
	administered, err := hasSystemAdministrator(ctx, first.(*iamComponents), assignments)
	require.NoError(t, err)
	require.True(t, administered,
		"the grant first-boot wrote is not readable back as an administrator, so "+
			"every restart would re-run first-boot")

	second, err := srv.initializeIAMComponents()
	require.NoError(t, err, "the second boot of an administered node must not be refused")
	require.NotNil(t, second)
	assert.Equal(t, 1, *banners,
		"the second boot re-ran first-boot; on a CA-backed deployment that path "+
			"ends in a refused boot for a node that has a perfectly good administrator")

	assignments, err = second.GetAdminManager().ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{
		ActiveOnly: true,
		AdminRole:  iam.AdminRoleSuperAdmin,
	})
	require.NoError(t, err)
	assert.Len(t, assignments, 1, "no second grant may be created on the second boot")
}

// TestReportUnusableAdministrators_NamesTheOrphanedGrant is the report an
// operator gets when a running node re-enters first-boot: it must name the
// grant and the user it points at, or the refusal that follows is a dead end.
func TestReportUnusableAdministrators_NamesTheOrphanedGrant(t *testing.T) {
	c := buildTestIAMComponents(t)
	log := &warnCapture{}

	reportUnusableAdministrators(context.Background(), c, []*iam.AdminAssignment{
		{ID: "adm_orphan", UserID: 424244, AdminRole: iam.AdminRoleSuperAdmin},
	}, log)

	got := log.String()
	assert.Contains(t, got, "adm_orphan")
	assert.Contains(t, got, "424244")
	assert.Contains(t, got, "re-entering first-boot")
}

// TestReportUnusableAdministrators_IgnoresTenantScopedGrants keeps the report
// to the grants the decision was made on: a tenant admin never administers the
// system, so naming one would send the operator after the wrong account.
func TestReportUnusableAdministrators_IgnoresTenantScopedGrants(t *testing.T) {
	c := buildTestIAMComponents(t)
	log := &warnCapture{}

	reportUnusableAdministrators(context.Background(), c, []*iam.AdminAssignment{
		{ID: "adm_tenant", UserID: 424245, AdminRole: iam.AdminRoleSuperAdmin, TenantIDs: []string{"acme"}},
	}, log)

	assert.NotContains(t, log.String(), "adm_tenant")
}
