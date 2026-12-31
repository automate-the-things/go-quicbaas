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
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/credentials"

	"github.com/jeremyhahn/go-quicbaas/test/integration/dataplane"
)

// PrincipalAuthError reports which step of provisioning or logging in a
// suite principal failed.
type PrincipalAuthError struct {
	// Principal names the principal, e.g. "data-plane" or "tenant".
	Principal string

	// Step names the failed step, e.g. "create role".
	Step string

	// TenantID is the principal's tenant, empty before it is created.
	TenantID string

	// Cause is the underlying failure.
	Cause error
}

func (e *PrincipalAuthError) Error() string {
	if e.TenantID == "" {
		return e.Principal + " auth: " + e.Step + ": " + e.Cause.Error()
	}
	return e.Principal + " auth: " + e.Step + " in tenant " + e.TenantID + ": " + e.Cause.Error()
}

func (e *PrincipalAuthError) Unwrap() error { return e.Cause }

// enrolledPrincipal is a suite principal enrolled in one cluster: its tenant,
// the client cert it logs in with and its bearer at each node.
type enrolledPrincipal struct {
	tenantID string
	// userID is the principal's user when its release deletes the user
	// rather than its tenant, and empty otherwise.
	userID  string
	certPEM []byte
	keyPEM  []byte
	// tokens holds the principal's bearer per REST endpoint it logged in at.
	// All nodes sign and verify with one replicated key
	// (pkg/server/iam_init.go), so a bearer is good at every node of its
	// cluster, not only at the node that issued it (TestClusterCrossNodeToken
	// in test/integration/cluster covers it).
	tokens map[string]pivCachedToken
	// loginURL, when set, is where the principal logs in instead of at the
	// registry key it is stored under.
	loginURL string
}

// principalEnroller provisions a principal in the cluster at baseURL. A
// failure is a *PrincipalAuthError; a principal returned with it is what the
// failed enrollment left in the cluster, for release to remove.
type principalEnroller func(ctx context.Context, baseURL string) (*enrolledPrincipal, error)

// certLogin logs in with a client cert by mTLS and returns the bearer and its
// expires_in seconds.
type certLogin func(ctx context.Context, baseURL string, certPEM, keyPEM []byte) (bearer string, expiresIn int, err error)

// tenantDeleter deletes one tenant of the cluster at baseURL.
type tenantDeleter func(ctx context.Context, baseURL, tenantID string) error

// principalRegistry memoises one principal per cluster base URL, so a suite
// process provisions its tenant once and only logs in again when the bearer
// expires. The mutex is held across enrollment so concurrent tests cannot
// enroll twice.
type principalRegistry struct {
	sync.Mutex
	name       string
	enroll     principalEnroller
	login      certLogin
	principals map[string]*enrolledPrincipal
	// leftovers are what failed enrollments left in each cluster, kept until
	// a release removes them.
	leftovers map[string][]*enrolledPrincipal
}

func newPrincipalRegistry(name string, enroll principalEnroller, login certLogin) *principalRegistry {
	return &principalRegistry{
		name:       name,
		enroll:     enroll,
		login:      login,
		principals: make(map[string]*enrolledPrincipal),
		leftovers:  make(map[string][]*enrolledPrincipal),
	}
}

// loginWithPIVCA is the certLogin of the compose stack: the PIV login route,
// trusting the integration CA.
func loginWithPIVCA(ctx context.Context, baseURL string, certPEM, keyPEM []byte) (string, int, error) {
	var bearer string
	var expiresIn int
	err := retryUntilNodeTrusts(ctx, baseURL, func() error {
		var opErr error
		bearer, expiresIn, opErr = postLoginWithCert(ctx, baseURL, certPEM, keyPEM, pivCAFile())
		return opErr
	})
	return bearer, expiresIn, err
}

// bearer returns the principal's bearer for the cluster at baseURL, enrolling
// the principal on first use and logging in again once the bearer nears
// expiry.
func (r *principalRegistry) bearer(ctx context.Context, baseURL string) (string, error) {
	return r.bearerAt(ctx, baseURL, baseURL)
}

// bearerAt returns the principal's bearer issued by the node at loginURL,
// enrolling the principal in the cluster at clusterURL on first use and
// logging in at loginURL again once that node's bearer nears expiry. A failed
// enrollment is not remembered, so the next call retries it. The login happens
// at loginURL itself: every cluster member trusts every member's issuing CA as
// a client CA, and a node still loading that trust is covered by the bounded
// wait in loginWithPIVCA (retryUntilNodeTrusts).
func (r *principalRegistry) bearerAt(ctx context.Context, clusterURL, loginURL string) (string, error) {
	clusterURL = strings.TrimRight(clusterURL, "/")
	loginURL = strings.TrimRight(loginURL, "/")

	r.Lock()
	defer r.Unlock()

	principal, ok := r.principals[clusterURL]
	if !ok {
		enrolled, err := r.enroll(ctx, clusterURL)
		if err != nil {
			if enrolled != nil {
				r.leftovers[clusterURL] = append(r.leftovers[clusterURL], enrolled)
			}
			return "", err
		}
		principal = enrolled
		r.principals[clusterURL] = principal
	}
	if principal.loginURL != "" {
		loginURL = principal.loginURL
	}
	if principal.tokens == nil {
		principal.tokens = make(map[string]pivCachedToken)
	}
	if token, ok := principal.tokens[loginURL]; ok && pivCachedTokenUsable(token, time.Now()) {
		return token.Bearer, nil
	}

	bearer, expiresIn, err := r.login(ctx, loginURL, principal.certPEM, principal.keyPEM)
	if err != nil {
		return "", &PrincipalAuthError{Principal: r.name, Step: "PIV login", TenantID: principal.tenantID, Cause: err}
	}
	principal.tokens[loginURL] = pivCachedToken{Bearer: bearer, ExpiresAt: bearerExpiry(expiresIn)}
	return bearer, nil
}

// loginURLFor returns the REST endpoint on the host target names, so a call
// carries a bearer the called node signed. A target on no listed node (a
// Unix socket, an unknown host, none) gets clusterURL.
func loginURLFor(clusterURL, target string) string {
	authority := targetAuthority(target)
	if authority == "" {
		return clusterURL
	}
	rest := GetRESTEndpoints()
	// A REST target names its node by authority: nodes that share a host
	// differ only by port.
	for _, endpoint := range rest {
		if targetAuthority(endpoint) == authority {
			return endpoint
		}
	}
	// Another transport's endpoint names its node by its place in that
	// transport's configured node list, which matches the REST list.
	for _, endpoints := range [][]string{GetClusterEndpoints(), GetQUICEndpoints(), GetMCPEndpoints()} {
		for i, endpoint := range endpoints {
			if i < len(rest) && targetAuthority(endpoint) == authority {
				return rest[i]
			}
		}
	}
	// A target no list names is matched by host only when one node alone
	// has that host; a shared host cannot say which node it is.
	host := targetHostname(target)
	match := ""
	for _, endpoint := range rest {
		if targetHostname(endpoint) != host {
			continue
		}
		if match != "" {
			return clusterURL
		}
		match = endpoint
	}
	if match != "" {
		return match
	}
	return clusterURL
}

// targetAuthority returns target's host:port, with the host lower-cased and
// the scheme's default port filled in for a URL that names none, or "".
func targetAuthority(target string) string {
	if u, err := url.Parse(target); err == nil && u.Host != "" {
		port := u.Port()
		if port == "" {
			switch u.Scheme {
			case "https":
				port = "443"
			case "http":
				port = "80"
			}
		}
		if port == "" {
			return strings.ToLower(u.Hostname())
		}
		return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
	}
	if host, port, err := net.SplitHostPort(target); err == nil && host != "" {
		return net.JoinHostPort(strings.ToLower(host), port)
	}
	return ""
}

// targetHostname returns the hostname of target: a URL such as gRPC's
// "https://test-node2:50051/pkg.Service", or a bare "host:port".
func targetHostname(target string) string {
	if u, err := url.Parse(target); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	if host, _, err := net.SplitHostPort(target); err == nil {
		return host
	}
	return target
}

// tenantID returns the tenant of the principal enrolled for baseURL, or ""
// before it is enrolled.
func (r *principalRegistry) tenantID(baseURL string) string {
	r.Lock()
	defer r.Unlock()
	principal, ok := r.principals[strings.TrimRight(baseURL, "/")]
	if !ok {
		return ""
	}
	return principal.tenantID
}

// export returns the tenant and the PIV certificate and key of the principal
// enrolled for baseURL, so a later process can adopt it. It returns a
// *PrincipalAuthError when no principal is enrolled for baseURL.
func (r *principalRegistry) export(baseURL string) (tenantID string, certPEM, keyPEM []byte, err error) {
	r.Lock()
	defer r.Unlock()
	principal, ok := r.principals[strings.TrimRight(baseURL, "/")]
	if !ok {
		return "", nil, nil, &PrincipalAuthError{Principal: r.name, Step: "export",
			Cause: fmt.Errorf("no principal is enrolled for %s", baseURL)}
	}
	return principal.tenantID, principal.certPEM, principal.keyPEM, nil
}

// adopt stores one principal, enrolled earlier with tenantID, certPEM and
// keyPEM, under every one of baseURLs, so bearer logs it in at loginURL and
// never enrolls a new one for those URLs.
func (r *principalRegistry) adopt(baseURLs []string, loginURL, tenantID string, certPEM, keyPEM []byte) {
	r.Lock()
	defer r.Unlock()
	principal := &enrolledPrincipal{tenantID: tenantID, certPEM: certPEM, keyPEM: keyPEM, loginURL: loginURL}
	for _, baseURL := range baseURLs {
		r.principals[strings.TrimRight(baseURL, "/")] = principal
	}
}

// release deletes the tenant of every enrolled principal and forgets each
// one it deleted, so a second release deletes nothing. A principal whose
// delete fails is kept and its failure returned as a *PrincipalAuthError.
func (r *principalRegistry) release(ctx context.Context, deleteTenant tenantDeleter) error {
	return r.releaseEach(ctx, "delete tenant", func(ctx context.Context, baseURL string, principal *enrolledPrincipal) error {
		return deleteTenant(ctx, baseURL, principal.tenantID)
	})
}

// releaseEach runs remove for every enrolled principal and every leftover of
// a failed enrollment, and forgets each one it removed, so a second release
// removes nothing. One whose remove fails is kept and its failure returned as
// a *PrincipalAuthError naming step.
func (r *principalRegistry) releaseEach(ctx context.Context, step string, remove func(ctx context.Context, baseURL string, principal *enrolledPrincipal) error) error {
	r.Lock()
	defer r.Unlock()

	var errs []error
	for baseURL, principal := range r.principals {
		if err := remove(ctx, baseURL, principal); err != nil {
			errs = append(errs, &PrincipalAuthError{Principal: r.name, Step: step, TenantID: principal.tenantID, Cause: err})
			continue
		}
		delete(r.principals, baseURL)
	}
	for baseURL, leftovers := range r.leftovers {
		var kept []*enrolledPrincipal
		for _, leftover := range leftovers {
			if err := remove(ctx, baseURL, leftover); err != nil {
				errs = append(errs, &PrincipalAuthError{Principal: r.name, Step: step, TenantID: leftover.tenantID, Cause: err})
				kept = append(kept, leftover)
			}
		}
		if len(kept) == 0 {
			delete(r.leftovers, baseURL)
			continue
		}
		r.leftovers[baseURL] = kept
	}
	return errors.Join(errs...)
}

// mustBearer returns the principal's bearer for baseURL or fails the test.
func (r *principalRegistry) mustBearer(t *testing.T, baseURL string) string {
	t.Helper()
	bearer, err := r.bearer(context.Background(), baseURL)
	if err != nil {
		t.Fatalf("%s bearer for %q: %v", r.name, baseURL, err)
	}
	return bearer
}

// newTokenSource enrolls the principal of the first REST endpoint's cluster
// up front, so a provisioning failure surfaces with its cause rather than
// later as a refused call, and then returns, per call, the bearer of the node
// the call goes to.
func (r *principalRegistry) newTokenSource(ctx context.Context) (dataplane.TokenSource, error) {
	return r.newTokenSourceAt(ctx, GetRESTEndpoints()[0])
}

// newTokenSourceAt is newTokenSource for the principal of the cluster at
// baseURL.
func (r *principalRegistry) newTokenSourceAt(ctx context.Context, baseURL string) (dataplane.TokenSource, error) {
	if _, err := r.bearer(ctx, baseURL); err != nil {
		return nil, err
	}
	return func(ctx context.Context) (string, error) {
		return r.bearerAt(ctx, baseURL, loginURLFor(baseURL, dataplane.Target(ctx)))
	}, nil
}

// tokenSource is newTokenSource for a test, failing it on error.
func (r *principalRegistry) tokenSource(t *testing.T) dataplane.TokenSource {
	t.Helper()
	source, err := r.newTokenSource(context.Background())
	if err != nil {
		t.Fatalf("%s token source: %v", r.name, err)
	}
	return source
}

// grpcCredentials returns per-RPC credentials that send the principal's
// bearer on every gRPC call, over TCP or the Unix socket alike.
func (r *principalRegistry) grpcCredentials(t *testing.T) credentials.PerRPCCredentials {
	t.Helper()
	creds, err := r.newGRPCCredentials(context.Background())
	if err != nil {
		t.Fatalf("%s gRPC credentials: %v", r.name, err)
	}
	return creds
}

// newGRPCCredentials is grpcCredentials returning its error, for callers
// off the test goroutine, where t.Fatalf would exit through runtime.Goexit
// and skip the caller's cleanup.
func (r *principalRegistry) newGRPCCredentials(ctx context.Context) (credentials.PerRPCCredentials, error) {
	source, err := r.newTokenSource(ctx)
	if err != nil {
		return nil, err
	}
	creds, err := dataplane.NewBearerCredentials(source)
	if err != nil {
		return nil, err
	}
	return creds, nil
}

// newGRPCCredentialsAt is newGRPCCredentials with every bearer logged in at
// loginURL, for a client that dials a node by an address no listed REST
// endpoint names, such as a container's published port: the bearer is the
// one that node issued.
func (r *principalRegistry) newGRPCCredentialsAt(ctx context.Context, loginURL string) (credentials.PerRPCCredentials, error) {
	baseURL := GetRESTEndpoints()[0]
	if _, err := r.bearer(ctx, baseURL); err != nil {
		return nil, err
	}
	return dataplane.NewBearerCredentials(func(ctx context.Context) (string, error) {
		return r.bearerAt(ctx, baseURL, loginURL)
	})
}

// newHTTPClient returns NewHTTPClient's client with every request carrying
// the principal's bearer.
func (r *principalRegistry) newHTTPClient(ctx context.Context, timeout time.Duration) (*http.Client, error) {
	return r.newHTTPClientAt(ctx, GetRESTEndpoints()[0], timeout)
}

// newHTTPClientAt is newHTTPClient for the principal of the cluster at
// baseURL.
func (r *principalRegistry) newHTTPClientAt(ctx context.Context, baseURL string, timeout time.Duration) (*http.Client, error) {
	source, err := r.newTokenSourceAt(ctx, baseURL)
	if err != nil {
		return nil, err
	}
	client := NewHTTPClient(timeout)
	transport, err := dataplane.NewBearerTransport(source, client.Transport)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: r.name, Step: "HTTP client", Cause: err}
	}
	client.Transport = transport
	return client, nil
}

// httpClient is newHTTPClient for a test, failing it on error.
func (r *principalRegistry) httpClient(t *testing.T, timeout time.Duration) *http.Client {
	t.Helper()
	client, err := r.newHTTPClient(context.Background(), timeout)
	if err != nil {
		t.Fatalf("%s HTTP client: %v", r.name, err)
	}
	return client
}

// bearerExpiry refreshes a minute before the server's expiry, or after 15
// minutes when the login response states none.
func bearerExpiry(expiresIn int) time.Time {
	if expiresIn > 60 {
		return time.Now().Add(time.Duration(expiresIn-60) * time.Second)
	}
	return time.Now().Add(15 * time.Minute)
}

// PrincipalNameError reports a principal name that cannot name a tenant: it
// is empty, or holds a character other than a lowercase letter, a digit or a
// hyphen.
type PrincipalNameError struct {
	// Name is the refused name.
	Name string
}

func (e *PrincipalNameError) Error() string {
	return "principal name " + strconv.Quote(e.Name) + " must be non-empty lowercase letters, digits and hyphens"
}

// validPrincipalName reports whether name can be part of a tenant ID.
func validPrincipalName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// namedPrincipalRegistries holds one principalRegistry per caller-chosen
// name, so a test can act as several principals, each in its own tenant.
type namedPrincipalRegistries struct {
	sync.Mutex
	newRegistry func(name string) *principalRegistry
	registries  map[string]*principalRegistry
}

func newNamedPrincipalRegistries(newRegistry func(name string) *principalRegistry) *namedPrincipalRegistries {
	return &namedPrincipalRegistries{
		newRegistry: newRegistry,
		registries:  make(map[string]*principalRegistry),
	}
}

// registry returns the registry of the principal called name, creating it on
// first use.
func (n *namedPrincipalRegistries) registry(name string) (*principalRegistry, error) {
	if !validPrincipalName(name) {
		return nil, &PrincipalNameError{Name: name}
	}

	n.Lock()
	defer n.Unlock()

	registry, ok := n.registries[name]
	if !ok {
		registry = n.newRegistry(name)
		n.registries[name] = registry
	}
	return registry, nil
}

// mustRegistry is registry for a test, failing it on a refused name.
func (n *namedPrincipalRegistries) mustRegistry(t *testing.T, name string) *principalRegistry {
	t.Helper()
	registry, err := n.registry(name)
	if err != nil {
		t.Fatalf("named principal: %v", err)
	}
	return registry
}

// release deletes the tenant of every named principal, as
// principalRegistry.release does for one.
func (n *namedPrincipalRegistries) release(ctx context.Context, deleteTenant tenantDeleter) error {
	n.Lock()
	defer n.Unlock()

	var errs []error
	for _, registry := range n.registries {
		errs = append(errs, registry.release(ctx, deleteTenant))
	}
	return errors.Join(errs...)
}
