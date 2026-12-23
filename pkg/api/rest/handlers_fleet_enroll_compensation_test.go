//go:build rest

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

package rest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// enrolmentWrite names one of the three records an enrolment writes.
type enrolmentWrite int

const (
	writeApplication enrolmentWrite = iota
	writePrincipal
	writeMTLSApplication
)

func (w enrolmentWrite) String() string {
	switch w {
	case writeApplication:
		return "application"
	case writePrincipal:
		return "principal"
	default:
		return "mTLS application"
	}
}

// enrolmentFault is what faultingEnrolStorage does after the armed write.
type enrolmentFault int

const (
	// cancelAfterWrite cancels the request's context once the write landed.
	cancelAfterWrite enrolmentFault = iota
	// failAfterWrite reports an error for a write that landed.
	failAfterWrite
)

var (
	errWriteLandedButFailed = errors.New("the store wrote the record and then reported an error")
	errReadNotAnswered      = errors.New("the store did not answer the read")
)

// faultingEnrolStorage is the in-memory IAM store with faults injected around
// single methods. Every other method, and every optional interface, is the
// embedded store's own.
type faultingEnrolStorage struct {
	*iam.MemoryStorage

	mu     sync.Mutex
	armed  bool
	target enrolmentWrite
	fault  enrolmentFault
	cancel context.CancelFunc

	// failAppReads and failUserReads fail that many later reads.
	failAppReads  int
	failUserReads int
}

func (s *faultingEnrolStorage) arm(target enrolmentWrite, fault enrolmentFault, cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armed, s.target, s.fault, s.cancel = true, target, fault, cancel
}

func (s *faultingEnrolStorage) failNextReads() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failAppReads, s.failUserReads = 1, 1
}

// afterWrite applies the armed fault once, after target's write landed.
func (s *faultingEnrolStorage) afterWrite(target enrolmentWrite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.armed || s.target != target {
		return nil
	}
	s.armed = false
	if s.fault == cancelAfterWrite {
		s.cancel()
		return nil
	}
	return errWriteLandedButFailed
}

func (s *faultingEnrolStorage) failRead(count *int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if *count == 0 {
		return nil
	}
	*count--
	return errReadNotAnswered
}

func applicationWrite(app *iam.Application) enrolmentWrite {
	if strings.HasSuffix(app.ClientID, "-mtls") {
		return writeMTLSApplication
	}
	return writeApplication
}

func (s *faultingEnrolStorage) CreateApp(ctx context.Context, app *iam.Application) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.MemoryStorage.CreateApp(ctx, app); err != nil {
		return err
	}
	return s.afterWrite(applicationWrite(app))
}

func (s *faultingEnrolStorage) UpdateApp(ctx context.Context, app *iam.Application) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.MemoryStorage.UpdateApp(ctx, app); err != nil {
		return err
	}
	return s.afterWrite(applicationWrite(app))
}

func (s *faultingEnrolStorage) GetApp(ctx context.Context, clientID string) (*iam.Application, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.failRead(&s.failAppReads); err != nil {
		return nil, err
	}
	return s.MemoryStorage.GetApp(ctx, clientID)
}

func (s *faultingEnrolStorage) GetAppByTenant(ctx context.Context, tenantID, clientID string) (*iam.Application, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.failRead(&s.failAppReads); err != nil {
		return nil, err
	}
	return s.MemoryStorage.GetAppByTenant(ctx, tenantID, clientID)
}

func (s *faultingEnrolStorage) CreateUser(ctx context.Context, user *iam.User) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.MemoryStorage.CreateUser(ctx, user); err != nil {
		return err
	}
	return s.afterWrite(writePrincipal)
}

func (s *faultingEnrolStorage) UpdateUser(ctx context.Context, user *iam.User) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.MemoryStorage.UpdateUser(ctx, user); err != nil {
		return err
	}
	return s.afterWrite(writePrincipal)
}

func (s *faultingEnrolStorage) GetUserByUsername(ctx context.Context, tenantID, username string) (*iam.User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.failRead(&s.failUserReads); err != nil {
		return nil, err
	}
	return s.MemoryStorage.GetUserByUsername(ctx, tenantID, username)
}

// newFaultingEnrolServer is newFleetEnrollTestServer with every IAM record,
// applications and principals alike, kept in one faultingEnrolStorage.
func newFaultingEnrolServer(t *testing.T) (*Server, *agentRegisterTestService, *faultingEnrolStorage, *hookRegistrar) {
	t.Helper()
	srv := newFleetEnrollTestServer(t, "https://ingest.example:19090")
	svc, ok := srv.service.(*agentRegisterTestService)
	require.True(t, ok)
	store := &faultingEnrolStorage{MemoryStorage: iam.NewMemoryStorage()}
	svc.appStorage = store
	svc.appManager = iam.NewAppManager(store, &agentRegisterTestTenantManager{})
	svc.identityStore = iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: store,
		RoleStorage: store,
	})
	svc.identityRecords = store.MemoryStorage
	registrar := &hookRegistrar{}
	srv.SetFleetRegistrar(registrar)
	return srv, svc, store, registrar
}

// enrolInContext is enrolWithCert under the request context ctx.
func enrolInContext(ctx context.Context, srv *Server, cn string, peer *x509.Certificate) *httptest.ResponseRecorder {
	body := `{"tenant_id":"acme","bind_addr":"10.0.0.5:9091","hostname":"` + cn + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fleet/enroll", strings.NewReader(body)).WithContext(ctx)
	req.Host = "central.example:18080"
	req.Header.Set("Content-Type", "application/json")
	req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{peer}}
	w := httptest.NewRecorder()
	srv.HandleFleetEnroll(w, req)
	return w
}

// enrolledNode is what a committed enrolment handed the node.
type enrolledNode struct {
	cn   string
	cert *x509.Certificate
	resp fleetEnrollResponse
}

// enrolCommitted enrols cn once, successfully.
func enrolCommitted(t *testing.T, srv *Server, registrar *hookRegistrar, cn string) *enrolledNode {
	t.Helper()
	registrar.hook = nil
	cert := agentOAuthSignedPeerCert(t, "acme", cn)
	w := enrolWithCert(srv, cn, cert)
	require.Equal(t, http.StatusCreated, w.Code, "body=%s", w.Body.String())
	node := &enrolledNode{cn: cn, cert: cert}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &node.resp))
	return node
}

// assertNoCredentials checks a refused first enrolment of cn left nothing.
func assertNoCredentials(t *testing.T, svc *agentRegisterTestService, store *faultingEnrolStorage, cn string) {
	t.Helper()
	ctx := context.Background()
	_, err := store.MemoryStorage.GetApp(ctx, iam.FleetNodeClientID("acme", cn))
	assert.True(t, dberrors.IsNotFound(err), "the OAuth2 application must be removed: %v", err)
	_, err = store.MemoryStorage.GetApp(ctx, iam.FleetNodeAppName("acme", cn)+"-mtls")
	assert.True(t, dberrors.IsNotFound(err), "the mTLS application must be removed: %v", err)
	_, err = store.MemoryStorage.GetUserByUsername(ctx, "acme", cn)
	assert.True(t, dberrors.IsNotFound(err), "the principal must be removed: %v", err)
}

// assertCredentialsRestored checks a refused re-enrolment left node's
// credentials working: its secret, its pin and its principal's key.
func assertCredentialsRestored(t *testing.T, svc *agentRegisterTestService, store *faultingEnrolStorage, node *enrolledNode) {
	t.Helper()
	ctx := context.Background()
	valid, err := store.MemoryStorage.ValidateClientSecret(ctx, node.resp.ClientID, node.resp.ClientSecret)
	require.NoError(t, err)
	assert.True(t, valid, "the secret the node enrolled with must validate again")

	mtls, err := store.MemoryStorage.GetApp(ctx, node.resp.MTLSClientID)
	require.NoError(t, err)
	assert.Equal(t, iam.CertThumbprintS256(node.cert), mtls.MTLSCertThumbprint,
		"the mTLS application must be pinned to the enrolled certificate again")

	user, err := store.MemoryStorage.GetUserByUsername(ctx, "acme", node.cn)
	require.NoError(t, err)
	require.Len(t, user.CertBindings, 1)
	assert.Equal(t, qrdbsdk.ComputeSPKIThumbprint(node.cert), user.CertBindings[0].Thumbprint,
		"the principal must be bound to the enrolled key again")
	assert.True(t, user.Lifecycle == "" || user.Lifecycle == iam.LifecycleActive, "lifecycle = %q, want active", user.Lifecycle)
}

// A refused enrolment is rolled back even when its request is cancelled right
// after a write, so nothing can be read in the request's context any more.
// For a write that landed but returned an error the same holds.
func TestHandleAgentRegister_RollbackSurvivesAnUnclearWrite(t *testing.T) {
	writes := []enrolmentWrite{writeApplication, writePrincipal, writeMTLSApplication}
	faults := map[string]enrolmentFault{"cancelled request": cancelAfterWrite, "write reports an error": failAfterWrite}
	for faultName, fault := range faults {
		for _, write := range writes {
			for _, reEnrol := range []bool{false, true} {
				name := faultName + "/" + write.String() + "/first enrolment"
				if reEnrol {
					name = faultName + "/" + write.String() + "/re-enrolment"
				}
				t.Run(name, func(t *testing.T) {
					srv, svc, store, registrar := newFaultingEnrolServer(t)
					const cn = "agent21"
					var node *enrolledNode
					if reEnrol {
						node = enrolCommitted(t, srv, registrar, cn)
					}
					registrar.hook = retryableRegistryFault

					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					store.arm(write, fault, cancel)
					w := enrolInContext(ctx, srv, cn, agentOAuthSignedPeerCert(t, "acme", cn))
					require.NotEqual(t, http.StatusCreated, w.Code, "body=%s", w.Body.String())

					if reEnrol {
						assertCredentialsRestored(t, svc, store, node)
					} else {
						assertNoCredentials(t, svc, store, cn)
					}
				})
			}
		}
	}
}

// A read the rollback needs fails once: the rollback tries again and the
// earlier credentials are back.
func TestHandleAgentRegister_RollbackRetriesAFailedRead(t *testing.T) {
	srv, svc, store, registrar := newFaultingEnrolServer(t)
	node := enrolCommitted(t, srv, registrar, "agent22")
	registrar.hook = func() error {
		store.failNextReads()
		return retryableRegistryFault()
	}
	w := enrolWithCert(srv, "agent22", agentOAuthSignedPeerCert(t, "acme", "agent22"))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	assertCredentialsRestored(t, svc, store, node)
}

// An administrator disables the principal while the enrolment waits on the
// registry: the refused enrolment leaves it disabled.
func TestHandleAgentRegister_RollbackKeepsAnAdministratorsDisable(t *testing.T) {
	srv, _, store, registrar := newFaultingEnrolServer(t)
	enrolCommitted(t, srv, registrar, "agent23")
	tctx := tenantctx.WithTenant(context.Background(), "acme")
	registrar.hook = func() error {
		user, err := store.MemoryStorage.GetUserByUsername(tctx, "acme", "agent23")
		require.NoError(t, err)
		user.Lifecycle = iam.LifecycleDisabled
		require.NoError(t, store.MemoryStorage.UpdateUser(tctx, user))
		return retryableRegistryFault()
	}
	w := enrolWithCert(srv, "agent23", agentOAuthSignedPeerCert(t, "acme", "agent23"))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())

	user, err := store.MemoryStorage.GetUserByUsername(tctx, "acme", "agent23")
	require.NoError(t, err)
	assert.Equal(t, iam.LifecycleDisabled, user.Lifecycle, "the administrator's disable must stay")
}

// claimHeldElsewhere takes the enrolment claim of cn through the storage, as
// an enrolment on another replica would. A second server in this process
// would wait on the in-process lock instead.
func claimHeldElsewhere(t *testing.T, store *faultingEnrolStorage, cn string) *iam.FleetEnrolmentClaim {
	t.Helper()
	claim, err := store.ClaimFleetEnrolment(context.Background(), "acme", iam.FleetNodeAppName("acme", cn), time.Minute)
	require.NoError(t, err)
	return claim
}

// assertNoClaim checks no enrolment of cn holds its claim any more.
func assertNoClaim(t *testing.T, store *faultingEnrolStorage, cn string) {
	t.Helper()
	claim, err := store.ClaimFleetEnrolment(context.Background(), "acme", iam.FleetNodeAppName("acme", cn), time.Minute)
	require.NoError(t, err, "a finished enrolment must leave no claim behind")
	require.NoError(t, claim.Release(context.Background()))
}

// While another replica's enrolment of the node holds its claim, an
// enrolment is refused as retryable and writes nothing. Once the claim is
// released it goes through, and a finished enrolment, committed or refused,
// leaves no claim.
func TestHandleAgentRegister_ClaimHeldByAnotherReplicaRefusesTheEnrolment(t *testing.T) {
	srv, _, store, registrar := newFaultingEnrolServer(t)
	const cn = "agent24"
	held := claimHeldElsewhere(t, store, cn)

	w := enrolWithCert(srv, cn, agentOAuthSignedPeerCert(t, "acme", cn))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	assert.Equal(t, "5", w.Header().Get("Retry-After"))
	assert.Contains(t, w.Body.String(), "another enrolment of this node is in progress")
	assertNoCredentials(t, nil, store, cn)

	require.NoError(t, held.Release(context.Background()))
	enrolCommitted(t, srv, registrar, cn)
	assertNoClaim(t, store, cn)

	registrar.hook = retryableRegistryFault
	w = enrolWithCert(srv, cn, agentOAuthSignedPeerCert(t, "acme", cn))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	assertNoClaim(t, store, cn)
}

// When the enrolment's claim was taken by another replica before the
// rollback, the rollback leaves the certificate principal alone (it may be
// the other enrolment's now) and still restores the applications, whose
// writes the store guards.
func TestHandleAgentRegister_LostClaimLeavesThePrincipalAndRestoresTheApplications(t *testing.T) {
	f := newAgentOAuthFixture(t)
	registrar := &hookRegistrar{}
	f.server.SetFleetRegistrar(registrar)
	tctx := tenantctx.WithTenant(context.Background(), agentOAuthTestTenant)

	enrolled := agentOAuthSignedPeerCert(t, agentOAuthTestTenant, "agent-gpu-03")
	first := f.registerWithCert(t, enrolled)
	require.NotEmpty(t, first.MTLSClientID)

	renewed := agentOAuthSignedPeerCert(t, agentOAuthTestTenant, "agent-gpu-03")
	registrar.hook = func() error {
		keys, err := f.kv.List(tctx, "__iam:fleet-enrolment:")
		require.NoError(t, err)
		require.Len(t, keys, 1, "the enrolment must hold exactly one claim")
		taken := []byte(`{"holder":"another replica","expires_at":"2099-01-01T00:00:00Z"}`)
		require.NoError(t, f.kv.Put(tctx, keys[0], taken))
		return retryableRegistryFault()
	}
	w := enrolInOAuthFixture(f, renewed)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())

	user, err := f.identity.GetUserByUsername(tctx, agentOAuthTestTenant, "agent-gpu-03")
	require.NoError(t, err)
	require.Len(t, user.CertBindings, 1)
	assert.Equal(t, qrdbsdk.ComputeSPKIThumbprint(renewed), user.CertBindings[0].Thumbprint,
		"the principal must not be touched once the claim is another enrolment's")

	ctx := loginContextWithTenant(context.Background(), agentOAuthTestTenant)
	mtls, err := f.storage.GetAppByTenant(ctx, agentOAuthTestTenant, first.MTLSClientID)
	require.NoError(t, err)
	assert.Equal(t, iam.CertThumbprintS256(enrolled), mtls.MTLSCertThumbprint, "the pin must be restored")
	valid, err := f.storage.ValidateClientSecret(ctx, first.ClientID, first.ClientSecret)
	require.NoError(t, err)
	assert.True(t, valid, "the secret the node enrolled with must be restored")
}

// appStorageOnly exposes nothing beyond iam.AppStorage: no claim, no
// conditional write.
type appStorageOnly struct {
	iam.AppStorage
}

// A store without guarded writes is refused before anything is written: its
// rollback could overwrite another replica's enrolment.
func TestHandleAgentRegister_UnguardedStorageIsRefusedBeforeAnyWrite(t *testing.T) {
	srv, svc, store, _ := newFaultingEnrolServer(t)
	svc.appStorage = appStorageOnly{AppStorage: store}

	w := enrolWithCert(srv, "agent25", agentOAuthSignedPeerCert(t, "acme", "agent25"))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	assert.Equal(t, "5", w.Header().Get("Retry-After"))
	assertNoCredentials(t, svc, store, "agent25")
}
