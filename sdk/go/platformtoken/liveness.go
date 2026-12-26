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

package platformtoken

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/bodysecret"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// AuthzMode selects how a tenant's tokens are authorized. The scope decision is
// always offline (fast, supports service tokens); the mode governs whether a
// short-TTL online liveness/revocation check is also enforced.
type AuthzMode string

const (
	// AuthzModeOffline trusts the signed token's scopes and expiry only. No
	// liveness call is made; revocation is bounded by token lifetime.
	AuthzModeOffline AuthzMode = "offline"
	// AuthzModeOnline enforces an online liveness check on every request with
	// no caching: revocation and subject-disablement take effect immediately.
	AuthzModeOnline AuthzMode = "online"
	// AuthzModeHybrid enforces an online liveness check whose positive results
	// are cached for a short TTL. It is the default mode.
	AuthzModeHybrid AuthzMode = "hybrid"
)

// ModeResolver resolves the authorization mode for a tenant. A nil resolver
// (or one returning the empty string) is treated as AuthzModeHybrid.
type ModeResolver func(tenantID string) AuthzMode

// LivenessChecker reports whether a validated token is still live: not revoked
// and belonging to an enabled subject. Implementations are injected; the
// validator never builds the in-process backend itself. The raw token is passed
// alongside the parsed claims so both an RFC 7662 introspection client (which
// needs the wire token) and an in-process checker (which needs claims.ID /
// claims.Subject) satisfy one interface.
type LivenessChecker interface {
	CheckLiveness(ctx context.Context, token string, claims *Claims) (active bool, err error)
}

// IntrospectionLivenessChecker is an RFC 7662 OAuth 2.0 token introspection
// client. It POSTs the raw token to a configured introspection endpoint and
// reports the response's active flag. It is the SDK-provided LivenessChecker for
// services that confirm liveness over HTTP rather than in-process.
type IntrospectionLivenessChecker struct {
	endpoint     string
	httpClient   *http.Client
	clientID     string
	clientSecret string
	bearer       string
}

// NewIntrospectionLivenessChecker constructs an introspection-backed liveness
// checker for the given RFC 7662 endpoint. A nil httpClient uses a
// client that accepts TLS 1.3 only.
func NewIntrospectionLivenessChecker(endpoint string, httpClient *http.Client) *IntrospectionLivenessChecker {
	if httpClient == nil {
		httpClient = sdktransport.NewTLS13Client(0)
	}
	return &IntrospectionLivenessChecker{endpoint: endpoint, httpClient: httpClient}
}

// WithBasicAuth sets RFC 7662 client_id/client_secret HTTP Basic credentials on
// the introspection request and returns the checker for chaining.
func (c *IntrospectionLivenessChecker) WithBasicAuth(clientID, clientSecret string) *IntrospectionLivenessChecker {
	c.clientID = clientID
	c.clientSecret = clientSecret
	return c
}

// WithBearer sets a Bearer authorization token on the introspection request and
// returns the checker for chaining.
func (c *IntrospectionLivenessChecker) WithBearer(token string) *IntrospectionLivenessChecker {
	c.bearer = token
	return c
}

// introspectionResponse is the subset of the RFC 7662 response the liveness
// decision needs.
type introspectionResponse struct {
	Active bool `json:"active"`
}

// guardedClient returns the client CheckLiveness sends with: a shallow copy
// of the configured client whose transport refuses to send the request over
// plain http and whose redirect policy refuses a hop to http or to another
// host; either refusal is the cause of the *LivenessCheckError. The
// request body carries the token being checked, so every hop must be https,
// with or without client credentials. The caller's client is
// never changed.
func (c *IntrospectionLivenessChecker) guardedClient() *http.Client {
	guarded := *c.httpClient
	base := guarded.Transport
	if base == nil {
		base = sdktransport.TLS13Transport()
	}
	guarded.Transport = sdktransport.PlaintextCredentialGuard(base, errPlaintextIntrospection)
	guarded.CheckRedirect = sdktransport.CredentialRedirectPolicy(c.httpClient.CheckRedirect)
	return &guarded
}

// CheckLiveness POSTs the raw token to the introspection endpoint and returns
// the active flag. Any transport, status, or decode failure is returned as a
// *LivenessCheckError so the caller can fail closed. The endpoint and every
// redirect hop must be https on the same host: a plain http endpoint and
// an insecure redirect are refused before the token is sent, and the refusal
// is the cause of the *LivenessCheckError (sdktransport.ErrInsecureRedirect
// for a redirect).
func (c *IntrospectionLivenessChecker) CheckLiveness(ctx context.Context, token string, _ *Claims) (bool, error) {
	form := url.Values{}
	form.Set("token", token)

	// The body carries the token, a secret: mark the request so the
	// credential policy applies even without an Authorization header.
	ctx = bodysecret.With(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return false, &LivenessCheckError{Cause: err}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	} else if c.clientID != "" || c.clientSecret != "" {
		req.SetBasicAuth(c.clientID, c.clientSecret)
	}

	resp, err := c.guardedClient().Do(req)
	if err != nil {
		return false, &LivenessCheckError{Cause: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return false, &LivenessCheckError{Cause: &introspectionStatusError{status: resp.StatusCode}}
	}

	var ir introspectionResponse
	if err := json.NewDecoder(resp.Body).Decode(&ir); err != nil {
		return false, &LivenessCheckError{Cause: err}
	}
	return ir.Active, nil
}

// introspectionStatusError reports a non-200 introspection HTTP status.
type introspectionStatusError struct {
	status int
}

func (e *introspectionStatusError) Error() string {
	return fmt.Sprintf("introspection endpoint returned HTTP %d", e.status)
}

// DefaultLivenessCacheMaxEntries bounds the positive-result cache when no
// explicit cap is supplied. It prevents an attacker (or merely high token
// cardinality) from growing the cache without limit, since entries would
// otherwise only be reclaimed when the same key is re-read after expiry.
const DefaultLivenessCacheMaxEntries = 10000

// CachedLivenessChecker decorates a base LivenessChecker with a short-TTL cache
// of POSITIVE results only. A negative (inactive) result is never cached, so a
// revocation or subject-disablement is reflected on the very next request. The
// cache is keyed by token jti (claims.ID), falling back to the subject when jti
// is empty. It is safe for concurrent use.
//
// The cache is bounded to maxEntries. When an insert would exceed the cap, the
// checker first evicts every expired entry; if the cache is still full it then
// evicts the entries expiring soonest until there is room. This opportunistic
// sweep keeps memory bounded without a background goroutine.
type CachedLivenessChecker struct {
	base       LivenessChecker
	ttl        time.Duration
	now        func() time.Time
	maxEntries int

	mu      sync.Mutex
	entries map[string]time.Time // key -> expiry instant of a cached positive
}

// CachedLivenessOption customizes a CachedLivenessChecker at construction.
type CachedLivenessOption func(*CachedLivenessChecker)

// WithLivenessCacheMaxEntries caps the number of cached positive results. A
// value <= 0 is ignored and the default cap applies.
func WithLivenessCacheMaxEntries(max int) CachedLivenessOption {
	return func(c *CachedLivenessChecker) {
		if max > 0 {
			c.maxEntries = max
		}
	}
}

// NewCachedLivenessChecker wraps base with a TTL cache of positive liveness
// results. A ttl of zero disables caching (every call delegates to base). A nil
// now uses time.Now. The cache is bounded to DefaultLivenessCacheMaxEntries
// unless overridden via WithLivenessCacheMaxEntries.
func NewCachedLivenessChecker(base LivenessChecker, ttl time.Duration, now func() time.Time, opts ...CachedLivenessOption) *CachedLivenessChecker {
	if now == nil {
		now = time.Now
	}
	c := &CachedLivenessChecker{
		base:       base,
		ttl:        ttl,
		now:        now,
		maxEntries: DefaultLivenessCacheMaxEntries,
		entries:    make(map[string]time.Time),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// cacheKey derives the cache key for a token: jti when present, else subject.
func cacheKey(claims *Claims) string {
	if claims.ID != "" {
		return "jti:" + claims.ID
	}
	return "sub:" + claims.Subject
}

// CheckLiveness returns a cached positive result when one is unexpired,
// otherwise delegates to the base checker and caches a fresh positive result.
func (c *CachedLivenessChecker) CheckLiveness(ctx context.Context, token string, claims *Claims) (bool, error) {
	if c.ttl <= 0 {
		return c.base.CheckLiveness(ctx, token, claims)
	}

	key := cacheKey(claims)
	now := c.now()

	c.mu.Lock()
	if expiry, ok := c.entries[key]; ok {
		if now.Before(expiry) {
			c.mu.Unlock()
			return true, nil
		}
		delete(c.entries, key)
	}
	c.mu.Unlock()

	active, err := c.base.CheckLiveness(ctx, token, claims)
	if err != nil {
		return false, err
	}
	if active {
		c.mu.Lock()
		c.evictForInsertLocked(key, now)
		c.entries[key] = now.Add(c.ttl)
		c.mu.Unlock()
	}
	return active, nil
}

// evictForInsertLocked makes room for a new key when the cache is at capacity.
// It first sweeps every expired entry; if the cache is still full it evicts the
// entries expiring soonest until one slot is free. Refreshing an existing key
// needs no eviction. The caller must hold c.mu.
func (c *CachedLivenessChecker) evictForInsertLocked(key string, now time.Time) {
	if _, exists := c.entries[key]; exists {
		return
	}
	if len(c.entries) < c.maxEntries {
		return
	}

	for k, expiry := range c.entries {
		if !now.Before(expiry) {
			delete(c.entries, k)
		}
	}

	// Evict the soonest-expiring entries until a slot opens up. The cap is
	// small relative to request volume, so the linear scan per eviction is
	// acceptable and avoids a heap or background sweeper.
	for len(c.entries) >= c.maxEntries {
		var oldestKey string
		var oldestExpiry time.Time
		first := true
		for k, expiry := range c.entries {
			if first || expiry.Before(oldestExpiry) {
				oldestKey = k
				oldestExpiry = expiry
				first = false
			}
		}
		if first {
			break
		}
		delete(c.entries, oldestKey)
	}
}
