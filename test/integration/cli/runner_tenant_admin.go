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

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	quicli "github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// tenantAdminLoginTimeout bounds provisioning the tenant and logging its
// admin in.
const tenantAdminLoginTimeout = 30 * time.Second

// systemAdminCommands names the CLI command groups that are the system
// admin's control plane. They keep running under the system admin after
// ActAsTenantAdmin, so a test can still provision and delete its tenant.
var systemAdminCommands = map[string]bool{
	"iam tenant": true,
}

// isSystemAdminCommand reports whether args invoke a system-admin
// control-plane command group. A system-admin verb (systemAdminVerbs) runs as
// the system admin even though its group stays with the tenant admin.
func isSystemAdminCommand(args []string) bool {
	if len(args) < 2 {
		return false
	}
	if isSystemAdminVerb(args) {
		return true
	}
	if isTenantDataCommand(args) {
		return false
	}
	return systemAdminCommands[args[0]+" "+args[1]]
}

// TenantAdminModeError reports a step of ActAsTenantAdmin that failed.
type TenantAdminModeError struct {
	Step     string
	TenantID string
	Cause    error
}

func (e *TenantAdminModeError) Error() string {
	return "tenant-admin mode for " + e.TenantID + ": " + e.Step + ": " + e.Cause.Error()
}

func (e *TenantAdminModeError) Unwrap() error { return e.Cause }

// MissingRESTEndpointError reports that no REST endpoint is configured to
// provision the tenant through.
type MissingRESTEndpointError struct{}

func (e *MissingRESTEndpointError) Error() string { return "no REST endpoints configured" }

// tenantAdminSession is the tenant admin's credentials as the CLI reads them:
// its client certificate and key as files, and its bearer as the session
// token under a HOME of its own.
type tenantAdminSession struct {
	tenantID  string
	certPath  string
	keyPath   string
	home      string
	tokenPath string

	// admin is the provisioned tenant's admin; nil until the first command
	// that reaches the server.
	admin *helpers.TenantAdminSession

	// shared is the tenant SharedTenantKey minted this session's ID for, nil
	// for a tenant of this subtest alone.
	shared *sharedTenant

	// ownLogin makes this session log in for a bearer of its own instead of
	// using the shared tenant's one admin session
	// (ActAsTenantAdminWithOwnLogin).
	ownLogin bool

	// bearer is the bearer last written to tokenPath.
	bearer string

	// restEndpoint is the REST URL of the node the tenant is provisioned on;
	// empty for the first configured REST endpoint.
	restEndpoint string
}

func newTenantAdminSession(dir, tenantID string) *tenantAdminSession {
	home := filepath.Join(dir, "home")
	return &tenantAdminSession{
		tenantID:  tenantID,
		certPath:  filepath.Join(dir, "tenant-admin.crt"),
		keyPath:   filepath.Join(dir, "tenant-admin.key"),
		home:      home,
		tokenPath: filepath.Join(home, ".quicbaas", "token"),
	}
}

// args are the global flags that make the CLI act in the admin's own tenant
// (the global --tenant otherwise defaults to the system tenant) and present
// the admin certificate.
func (s *tenantAdminSession) args() []string {
	return []string{"--tenant", s.tenantID, "--tls-cert", s.certPath, "--tls-key", s.keyPath}
}

// env points HOME at the session's own directory, so the CLI reads the
// admin's session token rather than the system admin's. The rest of the
// environment is inherited.
func (s *tenantAdminSession) env() []string {
	return append(os.Environ(), "HOME="+s.home)
}

// ActAsTenantAdmin makes the runner act as the admin of tenantID, as a
// production caller does: the system admin only provisions the tenant
// (helpers.TenantAdmin, control plane), and every tenant-scoped command
// then runs under the tenant admin's certificate and bearer on whichever
// transport this runner drives. System-admin control-plane commands
// (systemAdminCommands) still run under the system admin.
//
// The tenant is provisioned just before the first command that this
// transport does not skip, so the test does not create it first, and a
// transport that skips every command leaves no tenant behind. A tenant
// SharedTenantKey minted is deleted when the package's tests end
// (DeleteFixtureTenants); any other is deleted when the test ends.
//
// The runners of one shared tenant use one admin session, and so one bearer:
// a login is a replicated write (#3465). A test that logs out, revokes
// sessions or changes MFA calls ActAsTenantAdminWithOwnLogin instead.
func (r *TestRunner) ActAsTenantAdmin(tenantID string) {
	r.t.Helper()
	r.tenantAdmin = newTenantAdminSession(r.t.TempDir(), tenantID)
	r.tenantAdmin.shared = lookupSharedTenant(tenantID)
}

// ActAsTenantAdminWithOwnLogin is ActAsTenantAdmin with an admin session of
// this runner's own, so a session it ends leaves the tenant's other runners
// logged in.
func (r *TestRunner) ActAsTenantAdminWithOwnLogin(tenantID string) {
	r.t.Helper()
	r.ActAsTenantAdmin(tenantID)
	r.tenantAdmin.ownLogin = true
}

// TenantAdminID returns the tenant the runner's tenant admin acts in, or ""
// when the runner acts as the system admin.
func (r *TestRunner) TenantAdminID() string {
	if r.tenantAdmin == nil {
		return ""
	}
	return r.tenantAdmin.tenantID
}

// NoTenantAdminSessionError reports that the runner has no provisioned
// tenant-admin session yet: it does not act as a tenant admin, or it has run
// no tenant command, which is what provisions the tenant.
type NoTenantAdminSessionError struct{}

func (e *NoTenantAdminSessionError) Error() string {
	return "no tenant-admin session: the runner has not provisioned its tenant"
}

// TenantAdminBearer returns a bearer of the runner's tenant admin from the
// session the runner provisioned its tenant with, so a test can call a
// tenant-scoped REST route as the same admin without provisioning the tenant
// a second time. Call it after the runner's first tenant command.
func (r *TestRunner) TenantAdminBearer(ctx context.Context) (string, error) {
	if r.tenantAdmin == nil || r.tenantAdmin.admin == nil {
		return "", &TenantAdminModeError{Step: "tenant admin bearer", TenantID: r.TenantAdminID(), Cause: &NoTenantAdminSessionError{}}
	}
	return r.tenantAdmin.admin.Bearer(ctx)
}

// RunForTransportsAsTenantAdmin is RunForTransports with each transport
// subtest acting as the admin of the package's tenant for tenantPrefix
// (PackageTenantKey). The messaging, scheduler, orchestrator and fleet
// verbs are tenant-only: go-qrdb's ScopeTenantOnly refuses them to the system
// tenant on purpose, so a test of them must act as a tenant admin. The tenant
// is provisioned on the first command (see ActAsTenantAdmin).
//
// Every test that passes the same prefix, which a test file's tests do, acts
// in the same tenant and shares its admin session. So these tests name their
// objects uniquely, never log out, revoke sessions or change MFA, and assert
// nothing about the tenant's whole contents. A test that finds its object on
// the first page of a listing passes a prefix of its own.
func RunForTransportsAsTenantAdmin(t *testing.T, name, tenantPrefix string, excludeTransports []Transport, fn func(t *testing.T, runner *TestRunner)) {
	RunForTransports(t, name, excludeTransports, func(t *testing.T, runner *TestRunner) {
		runner.ActAsTenantAdmin(PackageTenantKey(tenantPrefix))
		fn(t, runner)
	})
}

// RunForAllTransportsAsTenantAdmin is RunForTransportsAsTenantAdmin on every
// enabled transport.
func RunForAllTransportsAsTenantAdmin(t *testing.T, name, tenantPrefix string, fn func(t *testing.T, runner *TestRunner)) {
	RunForTransportsAsTenantAdmin(t, name, tenantPrefix, nil, fn)
}

// sharedTenantSetupTimeout bounds a shared tenant's provisioning and its
// deletion at package end.
const sharedTenantSetupTimeout = 30 * time.Second

// sharedTenants records the parent test of every running RunForTransports
// call, the tenants SharedTenantKey minted under it, so the transport
// subtests of one test act on one provisioned tenant, and the tenants
// PackageTenantKey minted for the whole package.
var sharedTenants = struct {
	sync.Mutex
	// parents maps a parent test's name to the parent.
	parents map[string]*testing.T
	// keys maps parent name, subtest name without its transport, and
	// prefix to the minted tenant ID.
	keys map[string]string
	// packageKeys maps a PackageTenantKey prefix to the minted tenant ID.
	packageKeys map[string]string
	// tenants maps a minted tenant ID to its shared tenant.
	tenants map[string]*sharedTenant
}{
	parents:     make(map[string]*testing.T),
	keys:        make(map[string]string),
	packageKeys: make(map[string]string),
	tenants:     make(map[string]*sharedTenant),
}

// sharedTenant is a tenant shared by the transport subtests of one test
// (SharedTenantKey) or by the package's tests (PackageTenantKey): it is
// provisioned on first use and deleted when the package's tests end.
type sharedTenant struct {
	tenantID string

	mu sync.Mutex
	// admin is the provisioned tenant's one admin session, which starts with
	// the bearer provisioning logged in for; nil until the first use.
	admin *helpers.TenantAdminSession
}

// registerTransportParent records t as a RunForTransports parent until t
// ends. A second RunForTransports call in the same test keeps the first
// record.
func registerTransportParent(t *testing.T) {
	name := t.Name()
	sharedTenants.Lock()
	_, known := sharedTenants.parents[name]
	if !known {
		sharedTenants.parents[name] = t
	}
	sharedTenants.Unlock()
	if known {
		return
	}
	// Registered before any shared tenant's delete, so it runs after them.
	t.Cleanup(func() {
		sharedTenants.Lock()
		defer sharedTenants.Unlock()
		delete(sharedTenants.parents, name)
		for key, tenantID := range sharedTenants.keys {
			if strings.HasPrefix(key, name+"|") {
				delete(sharedTenants.keys, key)
				delete(sharedTenants.tenants, tenantID)
			}
		}
	})
}

// SharedTenantKey returns the tenant ID for a tenant admin shared by every
// transport subtest RunForTransports runs for one parent test, subtest name
// and prefix: the first subtest mints it with UniqueKey(prefix), the later
// ones get the same ID. The tenant is provisioned once, on first use, and
// deleted when the package's tests end (DeleteFixtureTenants). Outside a RunForTransports subtest it
// returns UniqueKey(prefix), a tenant of the calling test alone.
func SharedTenantKey(t *testing.T, prefix string) string {
	t.Helper()
	name := t.Name()

	sharedTenants.Lock()
	defer sharedTenants.Unlock()

	var parent *testing.T
	for parentName, p := range sharedTenants.parents {
		if strings.HasPrefix(name, parentName+"/") && (parent == nil || len(parentName) > len(parent.Name())) {
			parent = p
		}
	}
	if parent == nil {
		return UniqueKey(prefix)
	}

	// The subtest is named parent/<transport>/<name>; drop the transport.
	rest := strings.TrimPrefix(name, parent.Name()+"/")
	if i := strings.Index(rest, "/"); i >= 0 {
		rest = rest[i+1:]
	}
	key := parent.Name() + "|" + rest + "|" + prefix
	if tenantID, ok := sharedTenants.keys[key]; ok {
		return tenantID
	}
	tenantID := UniqueKey(prefix)
	sharedTenants.keys[key] = tenantID
	sharedTenants.tenants[tenantID] = &sharedTenant{tenantID: tenantID}
	return tenantID
}

// PackageTenantKey returns the tenant ID for a tenant admin shared by every
// test of the package that passes prefix: the first call mints it with
// UniqueKey(prefix), the later ones get the same ID. The tenant is
// provisioned once, on first use, and deleted when the package's tests end
// (DeleteFixtureTenants).
func PackageTenantKey(prefix string) string {
	sharedTenants.Lock()
	defer sharedTenants.Unlock()
	if tenantID, ok := sharedTenants.packageKeys[prefix]; ok {
		return tenantID
	}
	tenantID := UniqueKey(prefix)
	sharedTenants.packageKeys[prefix] = tenantID
	sharedTenants.tenants[tenantID] = &sharedTenant{tenantID: tenantID}
	return tenantID
}

// FixedPackageTenant shares tenantID as PackageTenantKey does its minted ID:
// provisioned once, on first use, and deleted when the package's tests end.
// It is for a tenant the nodes are prepared for by name.
func FixedPackageTenant(tenantID string) string {
	sharedTenants.Lock()
	defer sharedTenants.Unlock()
	if _, ok := sharedTenants.tenants[tenantID]; !ok {
		sharedTenants.tenants[tenantID] = &sharedTenant{tenantID: tenantID}
	}
	return tenantID
}

// lookupSharedTenant returns the shared tenant SharedTenantKey or
// PackageTenantKey minted tenantID for, or nil.
func lookupSharedTenant(tenantID string) *sharedTenant {
	sharedTenants.Lock()
	defer sharedTenants.Unlock()
	return sharedTenants.tenants[tenantID]
}

// provision provisions the shared tenant on its first call and returns its
// admin session. It logs each step through logf, the calling test's: the test
// that minted the tenant may have ended. The tenant is recorded for
// DeleteFixtureTenants, which TestMain runs once the package's tests end.
func (s *sharedTenant) provision(baseURL string, logf func(format string, args ...any)) (*helpers.TenantAdminSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.admin != nil {
		return s.admin, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), sharedTenantSetupTimeout)
	defer cancel()

	tenant, err := helpers.ProvisionTenantLogged(ctx, baseURL, s.tenantID, logf)
	if err != nil {
		return nil, &TenantAdminModeError{Step: "provision shared tenant", TenantID: s.tenantID, Cause: err}
	}

	recordFixtureTenant(baseURL, s.tenantID)
	s.admin = helpers.NewProvisionedTenantAdminSession(baseURL, tenant)
	return s.admin, nil
}

// fixtureTenantDeleteWorkers bounds how many fixture tenants
// DeleteFixtureTenants deletes at a time.
const fixtureTenantDeleteWorkers = 8

// fixtureTenant is a shared tenant provisioned through baseURL that
// DeleteFixtureTenants deletes.
type fixtureTenant struct {
	baseURL  string
	tenantID string
}

// fixtureTenants records every shared tenant provisioned in this package.
var fixtureTenants struct {
	sync.Mutex
	list []fixtureTenant
}

// recordFixtureTenant records a provisioned shared tenant for
// DeleteFixtureTenants.
func recordFixtureTenant(baseURL, tenantID string) {
	fixtureTenants.Lock()
	defer fixtureTenants.Unlock()
	fixtureTenants.list = append(fixtureTenants.list, fixtureTenant{baseURL: baseURL, tenantID: tenantID})
}

// DeleteFixtureTenants deletes every shared tenant this process recorded,
// at most fixtureTenantDeleteWorkers at a time, after one system admin login
// per REST endpoint. It returns the failures joined. The shared tenants are
// recorded per process, so the TestMain of every package that runs tests
// through this package's tenant admin runners calls it once its tests end.
func DeleteFixtureTenants() error {
	fixtureTenants.Lock()
	tenants := fixtureTenants.list
	fixtureTenants.list = nil
	fixtureTenants.Unlock()
	if len(tenants) == 0 {
		return nil
	}

	start := time.Now()
	bearers := make(map[string]string)
	var errs []error
	for _, ft := range tenants {
		if _, ok := bearers[ft.baseURL]; ok {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), sharedTenantSetupTimeout)
		bearer, err := helpers.AuthSystemAdminContext(ctx, ft.baseURL)
		cancel()
		if err != nil {
			return fmt.Errorf("fixture tenants: system admin login at %s: %w", ft.baseURL, err)
		}
		bearers[ft.baseURL] = bearer
	}

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		deleted int
		slots   = make(chan struct{}, fixtureTenantDeleteWorkers)
	)
	for _, ft := range tenants {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(context.Background(), sharedTenantSetupTimeout)
			defer cancel()
			err := helpers.DeleteTenant(ctx, ft.baseURL, ft.tenantID, bearers[ft.baseURL])
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("delete shared fixture tenant %q: %w", ft.tenantID, err))
				return
			}
			deleted++
		}()
	}
	wg.Wait()
	fmt.Fprintf(os.Stderr, "fixture tenants: deleted %d in %s\n", deleted, time.Since(start))
	return errors.Join(errs...)
}

// startTenantAdminSession provisions tenantID now, deleting it when t ends,
// and returns its admin's session for runCommandAs. It calls t.Fatal on any
// failure.
func startTenantAdminSession(t *testing.T, tenantID string) *tenantAdminSession {
	t.Helper()
	session := newTenantAdminSession(t.TempDir(), tenantID)
	if err := session.prepare(t); err != nil {
		t.Fatal(err)
	}
	return session
}

// prepare provisions the tenant on first use, deleting it when t ends, and
// makes sure the session token the CLI reads is a bearer that has not neared
// expiry, so a test that runs longer than one access-token lifetime stays
// authenticated.
func (s *tenantAdminSession) prepare(t *testing.T) error {
	if s.admin == nil {
		restEndpoint := s.restEndpoint
		if restEndpoint == "" {
			restEndpoints := helpers.GetRESTEndpoints()
			if len(restEndpoints) == 0 {
				return &TenantAdminModeError{Step: "find REST endpoint", TenantID: s.tenantID, Cause: &MissingRESTEndpointError{}}
			}
			restEndpoint = restEndpoints[0]
		}
		var admin *helpers.TenantAdminSession
		if s.shared != nil {
			var err error
			admin, err = s.shared.provision(restEndpoint, t.Logf)
			if err != nil {
				return err
			}
			if s.ownLogin {
				admin = helpers.NewTenantAdminSession(restEndpoint, admin.Tenant())
			}
		} else {
			admin = helpers.TenantAdmin(t, restEndpoint, s.tenantID)
		}
		tenant := admin.Tenant()
		if err := os.WriteFile(s.certPath, tenant.AdminCertPEM, 0o600); err != nil {
			return &TenantAdminModeError{Step: "write admin certificate", TenantID: s.tenantID, Cause: err}
		}
		if err := os.WriteFile(s.keyPath, tenant.AdminKeyPEM, 0o600); err != nil {
			return &TenantAdminModeError{Step: "write admin key", TenantID: s.tenantID, Cause: err}
		}
		s.admin = admin
	}

	ctx, cancel := context.WithTimeout(context.Background(), tenantAdminLoginTimeout)
	defer cancel()

	start := time.Now()
	bearer, expiresAt, err := s.admin.BearerSession(ctx)
	if err != nil {
		return &TenantAdminModeError{Step: "tenant admin login", TenantID: s.tenantID, Cause: err}
	}
	if s.bearer == "" {
		t.Logf("tenant %s: session's first admin login took %s", s.tenantID, time.Since(start))
	}
	if bearer == s.bearer {
		return nil
	}
	if err := quicli.SaveToken(s.tokenPath, &quicli.TokenData{AccessToken: bearer, ExpiresAt: expiresAt, TokenType: "Bearer"}); err != nil {
		return &TenantAdminModeError{Step: "write admin session", TenantID: s.tenantID, Cause: err}
	}
	s.bearer = bearer
	return nil
}
