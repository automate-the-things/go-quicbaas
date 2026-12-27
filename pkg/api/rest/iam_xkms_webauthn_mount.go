//go:build rest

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

package rest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The tenant-scoped WebAuthn ceremony surface,
// /api/v1/iam/{tenant_id}/webauthn/{registration,login}/*, exposing xkms's
// canonical handlers — /registration/begin|finish|status,
// /login/begin|finish — which use the X-Session-Id header for ceremony
// correlation and accept email/display-name bodies.
//
// It is registered in EXACTLY ONE place: the module route table
// (routes_iam.go iamManagedRouteSpecs), served through go-qrdb's unified
// server, dispatching through moduleWebAuthnHandler below. Enforcement for the
// ENROLLMENT verbs — registration/begin, registration/finish — is that table's
// frozen user_authfactors:add permission, so an upstream-identity or
// local-platform-token caller without that grant cannot bind a new
// authenticator to another user's account. The LOGIN ceremony (login/begin,
// login/finish) is RouteAuthPublic in the frozen table: WebAuthn IS the
// authentication mechanism — the caller holds no token until FinishLogin mints
// one. Browser sign-in rides the unified ceremony at
// /api/v1/auth/login/{begin,finish}.
//
// #529 deleted a SECOND registration of these same five paths — a root
// chi.Route mounted from RegisterRoutes onto the legacy in-process router —
// whose mount returned early and silently whenever the xkms-backed manager was
// not yet resolvable. Two handlers claiming one tenant-scoped security path,
// with which one answered decided by initialization order and reported
// nowhere, is not a state to make safe; the second registration is gone, so
// there is no ordering to reason about. Do not reintroduce a mount here: add
// the route to the module table or nowhere.

// resolveWebAuthnFactory pulls the xkms-backed factory out of the
// service layer when the WebAuthn manager is the multi-tenant
// XKMSWebAuthnManager. Returns nil otherwise (legacy code path or
// uninitialized). ctx is the initialization context used for the manager
// lookup; it should be a short-lived context tied to server startup, not
// context.Background().
func (h *IAMHandler) resolveWebAuthnFactory(ctx context.Context) *iam.WebAuthnServiceFactory {
	if h.server == nil || h.server.service == nil {
		return nil
	}
	getter, ok := h.server.service.(interface {
		GetWebAuthnManager(ctx context.Context) (WebAuthnManager, error)
	})
	if !ok {
		return nil
	}
	mgr, err := getter.GetWebAuthnManager(ctx)
	if err != nil || mgr == nil {
		return nil
	}
	xkmsMgr, ok := mgr.(*iam.XKMSWebAuthnManager)
	if !ok {
		return nil
	}
	return xkmsMgr.Factory()
}

// buildXKMSWebAuthnDispatcher returns an http.HandlerFunc that resolves
// the tenant id from the chi URL parameter, looks up the per-tenant
// xkms WebAuthn service, and dispatches the request to the matching
// xkms HTTP handler. The dispatcher is shared across all five
// ceremony routes; xkms's HandlerFunc internally routes by URL path.
//
// The url-strip approach: chi routes the request with the prefix
// "/api/v1/iam/{tenant_id}/webauthn" already stripped from the path
// pattern but kept in r.URL.Path. We therefore rewrite r.URL.Path to
// the suffix the xkms handler expects (e.g. "/registration/begin")
// before invoking xkms.Handler.HandlerFunc.
func buildXKMSWebAuthnDispatcher(factory *iam.WebAuthnServiceFactory) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID := chi.URLParam(r, "tenant_id")
		if tenantID == "" {
			http.Error(w, "tenant_id is required", http.StatusBadRequest)
			return
		}
		svc, err := factory.ServiceFor(r.Context(), tenantID)
		if err != nil {
			http.Error(w, "tenant webauthn service unavailable", http.StatusServiceUnavailable)
			return
		}
		handler := xkmssdk.NewWebAuthnHTTPHandler(svc)

		// Compute the suffix the xkms HandlerFunc expects: strip the
		// "/api/v1/iam/{tenantID}/webauthn" prefix from r.URL.Path.
		prefix := "/api/v1/iam/" + tenantID + "/webauthn"
		stripped := r.URL.Path[len(prefix):]
		if stripped == "" {
			http.NotFound(w, r)
			return
		}

		// Verify the attestation trust path before handing the ceremony to
		// xkms, and carry the result on the context for the assurance gate.
		//
		// This is the LIVE registration route, and it is the reason the
		// verification cannot live in XKMSWebAuthnManager: the request goes
		// straight into xkms's own handler and never passes through the
		// manager. The attestation object exists only here, in the request
		// body — by the time the credential store sees the credential, the
		// statement is gone.
		ctx, body, err := verifyDispatchedAttestation(factory, r, stripped)
		if err != nil {
			// Same rule as the PIV login endpoint: the detail describes the
			// server and this route is public, so it goes to the log and the
			// caller gets a stable sentence. This surface had no server-side
			// sink at all, which is the other half of the problem — the text
			// was only ever visible to the one party who should not see it.
			slog.Default().Warn("webauthn registration: request rejected before dispatch",
				"path", stripped,
				"tenant_id", tenantID,
				"error", err)
			http.Error(w, ErrMsgWebAuthnRegistrationRejected, http.StatusBadRequest)
			return
		}

		// Clone the request with the rewritten path so the xkms
		// HandlerFunc routes correctly without mutating shared state.
		newURL := *r.URL
		newURL.Path = stripped
		r2 := r.Clone(ctx)
		r2.URL = &newURL
		if body != nil {
			// The body was consumed to read the attestation, so replay it.
			r2.Body = io.NopCloser(bytes.NewReader(body))
			r2.ContentLength = int64(len(body))
		}

		handler.HandlerFunc()(w, r2)
	}
}

// verifyDispatchedAttestation reads a registration/finish body, verifies the
// attestation trust path, and returns a context carrying the result along with
// the body bytes to replay.
//
// It returns an error ONLY when the request body could not be read at all —
// which is a malformed request, not a policy decision. A chain that does not
// verify is not an error here: whether this registrant must prove hardware is
// the assurance gate's call, and the context simply carries no verified chain.
// Every other route passes through untouched with its body intact.
func verifyDispatchedAttestation(
	factory *iam.WebAuthnServiceFactory,
	r *http.Request,
	strippedPath string,
) (context.Context, []byte, error) {
	// EVERY return carries either a proof this request just produced or none at
	// all. An incoming context is never passed through untouched on a
	// registration path: a caller able to arrange for a chain to be present
	// could otherwise skip verification with an unparseable attestation and
	// keep it.
	ctx := iam.ClearAttestationChain(r.Context())
	if r.Method != http.MethodPost || strippedPath != "/registration/finish" || r.Body == nil {
		return ctx, nil, nil
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return ctx, nil, &iam.WebAuthnAttestationChainError{
			Reason: "the registration body could not be read",
			Cause:  err,
		}
	}

	parsed, parseErr := protocol.ParseCredentialCreationResponseBytes(body)
	if parseErr != nil {
		// Let xkms produce the canonical parse error from the replayed body,
		// so a malformed credential is reported the same way on every route.
		return ctx, body, nil
	}

	verified, verifyErr := factory.VerifyAttestationChain(ctx, parsed)
	if verifyErr != nil {
		// Not a refusal: the gate decides. Recorded so an operator debugging a
		// rejected security key can see why the chain did not verify.
		// VerifyAttestationChain clears the proof itself on failure.
		slog.Default().Debug("webauthn registration: attestation trust path not verified",
			"path", strippedPath,
			"error", verifyErr)
	}
	return verified, body, nil
}

// tenantWebAuthnRoutes names the five paths moduleWebAuthnHandler serves. It
// exists so the unavailability warning can say WHICH surface is down instead
// of leaving an operator to infer it from a 503 body.
var tenantWebAuthnRoutes = []string{
	"POST /api/v1/iam/{tenant_id}/webauthn/registration/begin",
	"POST /api/v1/iam/{tenant_id}/webauthn/registration/finish",
	"GET /api/v1/iam/{tenant_id}/webauthn/registration/status",
	"POST /api/v1/iam/{tenant_id}/webauthn/login/begin",
	"POST /api/v1/iam/{tenant_id}/webauthn/login/finish",
}

// moduleWebAuthnHandler returns the http.HandlerFunc registered by the module
// route table for the five tenant-scoped WebAuthn paths. It resolves the
// xkms-native factory PER REQUEST and dispatches through
// buildXKMSWebAuthnDispatcher, which reads the tenant from the URL, so the
// handler serving a tenant-named path is always the one scoped to that tenant.
//
// Resolving per request rather than once at registration time is what lets the
// route exist before the xkms-backed manager does. The cost is that
// unavailability is a RUNTIME condition, and #529's rule applies to it: a
// security-relevant surface that is not answering says so. Every request gets a
// 503 (never a silent 404, and never a fallback to a handler with different
// tenant semantics), and the first request of each unavailability episode logs
// a WARN naming the affected routes and the consequence.
//
// The warning is emitted once per episode rather than per request: an
// unavailable manager on a login page is a request-rate event, and a line per
// request buries the one that matters. The episode flag is the SERVER's, not
// this closure's, because the module table binds this handler once per
// ceremony path — five closures would each warn about one outage. It resets the
// moment the factory resolves, so a later outage warns again.
func (s *Server) moduleWebAuthnHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := s.iamHTTP()
		if h == nil {
			warnTenantWebAuthnUnavailable(&s.tenantWebAuthnWarned, "iam is not configured on this server")
			http.Error(w, "iam is not configured", http.StatusServiceUnavailable)
			return
		}
		factory := h.resolveWebAuthnFactory(r.Context())
		if factory == nil {
			warnTenantWebAuthnUnavailable(&s.tenantWebAuthnWarned,
				"the xkms-backed multi-tenant WebAuthn manager did not resolve")
			http.Error(w, "webauthn is not configured on this tenant", http.StatusServiceUnavailable)
			return
		}
		s.tenantWebAuthnWarned.Store(false)
		dispatch := buildXKMSWebAuthnDispatcher(factory)
		if isTenantPasskeyLoginFinish(r) {
			dispatch = h.tenantPasskeyLoginExchange(factory, dispatch)
		}
		dispatch(w, r)
	}
}

// warnTenantWebAuthnUnavailable logs the first refusal of an unavailability
// episode, naming the routes that are down and what it costs the deployment.
// warned is the per-handler episode flag; CompareAndSwap keeps concurrent
// first requests to one line.
func warnTenantWebAuthnUnavailable(warned *atomic.Bool, reason string) {
	if !warned.CompareAndSwap(false, true) {
		return
	}
	slog.Default().Warn(
		"tenant WebAuthn ceremony unavailable: no user in any tenant can enroll or present a passkey on these routes",
		"reason", reason,
		"routes", tenantWebAuthnRoutes,
		"status", http.StatusServiceUnavailable)
}

// tenantWebAuthnLoginFinishSuffix is the ceremony path, under
// /api/v1/iam/{tenant_id}/webauthn, whose answer the login exchange replaces.
const tenantWebAuthnLoginFinishSuffix = "/webauthn/login/finish"

// isTenantPasskeyLoginFinish reports whether r is the tenant-scoped passkey
// login finish, POST /api/v1/iam/{tenant_id}/webauthn/login/finish.
func isTenantPasskeyLoginFinish(r *http.Request) bool {
	tenantID := chi.URLParam(r, "tenant_id")
	return r.Method == http.MethodPost && tenantID != "" &&
		r.URL.Path == "/api/v1/iam/"+tenantID+tenantWebAuthnLoginFinishSuffix
}

// tenantPasskeyLoginExchange answers a successful tenant-scoped passkey login
// with the access and refresh tokens the node's OIDC provider issues, bound
// to the tenant the URL names. The tenant's relying party has no token
// generator of its own, so its answer names the authenticated account
// (user_id, the WebAuthn user handle) and nothing a client could present;
// none of it reaches the client unless the account is a user of that tenant.
// Every other outcome is passed through, or fails closed with 401 and no
// token.
//
// The relying party reads credentials from go-xkms, where a credential whose
// qrdb fido2 factor was revoked stays readable (the deletion path revokes the
// factor first, and a failed credential deletion leaves it there). The
// exchange therefore checks the credential the assertion named against the
// account's active login factors in the tenant before it issues anything: a
// revoked factor is refused with 401, an unreadable factor store with 503.
func (h *IAMHandler) tenantPasskeyLoginExchange(factors tenantPasskeyLoginFactors, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		assertion, err := io.ReadAll(io.LimitReader(r.Body, tenantPasskeyAssertionLimit+1))
		if err != nil || len(assertion) > tenantPasskeyAssertionLimit {
			RespondIAMError(w, r, http.StatusBadRequest,
				NewIAMAPIError(ErrBadRequest, "invalid assertion response"))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(assertion))

		rec := newTenantPasskeyAnswer()
		next(rec, r)
		if rec.status != http.StatusOK {
			rec.copyTo(w)
			return
		}

		tenantID := chi.URLParam(r, "tenant_id")
		ctx := tenantctx.WithTenant(r.Context(), tenantID)
		user := h.tenantPasskeyUser(ctx, tenantID, rec.body.Bytes())
		if user == nil {
			slog.Default().Warn("webauthn login: the passkey's account is not a user of the URL's tenant",
				"tenant_id", tenantID)
			RespondIAMError(w, r, http.StatusUnauthorized,
				NewIAMAPIError(ErrUnauthorized, "authentication failed"))
			return
		}
		credentialID := tenantPasskeyAssertedCredential(assertion)
		if factors == nil {
			RespondIAMError(w, r, http.StatusServiceUnavailable,
				NewIAMAPIError(ErrInternalError, "login factor store not available"))
			return
		}
		if err := factors.CheckActiveLoginFactor(ctx, tenantID, user.ID, credentialID); err != nil {
			var inactive *iam.WebAuthnLoginFactorInactiveError
			if errors.As(err, &inactive) {
				slog.Default().Warn("webauthn login: the asserted credential is not an active login factor",
					"tenant_id", tenantID, "user_id", user.ID, "error", err)
				RespondIAMError(w, r, http.StatusUnauthorized,
					NewIAMAPIError(ErrUnauthorized, "authentication failed"))
				return
			}
			slog.Default().Error("webauthn login: the login factor store could not be read",
				"tenant_id", tenantID, "user_id", user.ID, "error", err)
			RespondIAMError(w, r, http.StatusServiceUnavailable,
				NewIAMAPIError(ErrInternalError, "login factor store not available"))
			return
		}

		provider := h.tenantPasskeyOIDCProvider(ctx)
		if provider == nil {
			RespondIAMError(w, r, http.StatusServiceUnavailable,
				NewIAMAPIError(ErrInternalError, "OIDC provider not available"))
			return
		}
		// The exchange sees no attestation evidence, so a passkey login
		// claims amr webauthn and never hwk, with no acr.
		tokens, err := provider.IssueHardwareTokens(ctx, iam.HardwareTokenOptions{
			User: user,
			AMR:  []string{"webauthn"},
		})
		var disabled *iam.SessionPrincipalDisabledError
		if errors.As(err, &disabled) {
			RespondIAMError(w, r, http.StatusUnauthorized,
				NewIAMAPIError(ErrUnauthorized, "authentication failed"))
			return
		}
		if err != nil || tokens == nil {
			RespondIAMError(w, r, http.StatusInternalServerError,
				NewIAMAPIError(ErrInternalError, "token issuance failed"))
			return
		}

		var payload map[string]any
		if err := json.Unmarshal(rec.body.Bytes(), &payload); err != nil || payload == nil {
			RespondIAMError(w, r, http.StatusBadGateway,
				NewIAMAPIError(ErrInternalError, "login response is not a JSON object"))
			return
		}
		// go-xkms's passkey clients read the session token from token.
		payload["token"] = tokens.AccessToken
		payload["access_token"] = tokens.AccessToken
		payload["id_token"] = tokens.IDToken
		payload["refresh_token"] = tokens.RefreshToken
		payload["token_type"] = tokens.TokenType
		payload["expires_in"] = tokens.ExpiresIn
		out, err := json.Marshal(payload)
		if err != nil {
			RespondIAMError(w, r, http.StatusInternalServerError,
				NewIAMAPIError(ErrInternalError, "token issuance failed"))
			return
		}
		for key, values := range rec.header {
			if http.CanonicalHeaderKey(key) == "Content-Length" {
				continue
			}
			w.Header()[key] = append([]string(nil), values...)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	}
}

// tenantPasskeyUser names the user of tenantID the ceremony authenticated,
// from the user_id of the relying party's answer, or nil when that account is
// not a user of tenantID.
func (h *IAMHandler) tenantPasskeyUser(ctx context.Context, tenantID string, answer []byte) *iam.User {
	var body struct {
		UserID string `json:"user_id"`
	}
	if err := json.Unmarshal(answer, &body); err != nil || body.UserID == "" {
		return nil
	}
	handle := decodeTenantPasskeyHandle(body.UserID)
	if len(handle) != 8 {
		return nil
	}
	if h == nil || h.server == nil || h.server.service == nil {
		return nil
	}
	getter, ok := h.server.service.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	if !ok {
		return nil
	}
	store, err := getter.GetIdentityStore(ctx)
	if err != nil || store == nil {
		return nil
	}
	user, err := store.GetUser(ctx, tenantID, binary.BigEndian.Uint64(handle))
	if err != nil || user == nil || user.TenantID != tenantID {
		return nil
	}
	return user
}

// tenantPasskeyOIDCProvider returns the node's OIDC provider, or nil.
func (h *IAMHandler) tenantPasskeyOIDCProvider(ctx context.Context) *iam.OIDCProvider {
	if h == nil || h.server == nil || h.server.service == nil {
		return nil
	}
	getter, ok := h.server.service.(interface {
		GetOIDCProvider(ctx context.Context) (*iam.OIDCProvider, error)
	})
	if !ok {
		return nil
	}
	provider, err := getter.GetOIDCProvider(ctx)
	if err != nil {
		return nil
	}
	return provider
}

// tenantPasskeyAssertionLimit bounds the assertion body the exchange buffers
// before the ceremony reads it.
const tenantPasskeyAssertionLimit = 64 << 10

// tenantPasskeyLoginFactors checks that the credential a passkey login
// asserted is still an active login factor of the account in the tenant.
// *iam.WebAuthnServiceFactory implements it.
type tenantPasskeyLoginFactors interface {
	CheckActiveLoginFactor(ctx context.Context, tenantID string, userID uint64, credentialID []byte) error
}

// tenantPasskeyAssertedCredential returns the credential id (rawId) of the
// WebAuthn assertion body, or nil when it names none or its id disagrees
// with its rawId. The ceremony has already verified the assertion against
// that credential when the exchange reads it.
func tenantPasskeyAssertedCredential(assertion []byte) []byte {
	var body struct {
		ID    string `json:"id"`
		RawID string `json:"rawId"`
	}
	if err := json.Unmarshal(assertion, &body); err != nil || body.RawID == "" {
		return nil
	}
	raw := decodeTenantPasskeyHandle(body.RawID)
	if len(raw) == 0 {
		return nil
	}
	if body.ID != "" && !bytes.Equal(decodeTenantPasskeyHandle(body.ID), raw) {
		return nil
	}
	return raw
}

// decodeTenantPasskeyHandle decodes the user_id a go-xkms ceremony answers
// (base64, padded or not), or returns nil.
func decodeTenantPasskeyHandle(encoded string) []byte {
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.StdEncoding, base64.RawStdEncoding} {
		if decoded, err := enc.DecodeString(encoded); err == nil {
			return decoded
		}
	}
	return nil
}

// tenantPasskeyAnswer records the relying party's answer so the exchange can
// inspect it before anything reaches the client.
type tenantPasskeyAnswer struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func newTenantPasskeyAnswer() *tenantPasskeyAnswer {
	return &tenantPasskeyAnswer{header: make(http.Header), status: http.StatusOK}
}

func (a *tenantPasskeyAnswer) Header() http.Header { return a.header }

func (a *tenantPasskeyAnswer) WriteHeader(status int) {
	if a.wroteHeader {
		return
	}
	a.wroteHeader = true
	a.status = status
}

func (a *tenantPasskeyAnswer) Write(p []byte) (int, error) {
	if !a.wroteHeader {
		a.WriteHeader(http.StatusOK)
	}
	return a.body.Write(p)
}

// copyTo writes the recorded answer to w unchanged.
func (a *tenantPasskeyAnswer) copyTo(w http.ResponseWriter) {
	for key, values := range a.header {
		w.Header()[key] = append([]string(nil), values...)
	}
	w.WriteHeader(a.status)
	_, _ = w.Write(a.body.Bytes())
}
