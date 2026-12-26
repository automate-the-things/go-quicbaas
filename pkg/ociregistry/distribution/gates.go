// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package distribution

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

// HeaderRegistrySession carries the attested session ID: the gates set it
// on the response that created the session, and a client sends it back
// on later requests instead of a fresh quote.
const HeaderRegistrySession = "X-Registry-Session"

// attestationChallengePath is the registry's own challenge route. No
// distribution route ends in /_attestation/challenge, so it cannot be
// taken for a repository path.
const attestationChallengePath = "/v2/_attestation/challenge"

// IdentityFunc returns the workload identity of a request's caller, and
// false when the request carries none.
type IdentityFunc func(*http.Request) (string, bool)

// VerifiedWorkloadIdentity returns the IdentityFunc for mTLS. The identity
// is the tenant's SPIFFE service ID (spiffe://<tenant>/svc/<name>) of the
// leaf of the first verified client chain. The tenant is resolved through the
// go-qrdb auth chain (qrdbsdk.TenantFromCert) against the pinned cluster trust
// domain, and the service ID (qrdbsdk.WorkloadFromCert) must be under that
// same tenant. The returned
// function returns false when the connection is not TLS, the client
// certificate was not verified, or the leaf carries no such ID: a SPIFFE ID
// from another trust domain, a user ID, a non-tenant path, or a leaf naming
// two tenants is not a workload identity. Unverified peer certificates are
// never trusted. An empty trust domain is an error.
func VerifiedWorkloadIdentity(trustDomain string) (IdentityFunc, error) {
	trustDomain = strings.TrimSpace(trustDomain)
	if trustDomain == "" {
		return nil, errors.New("registry: the workload identity needs a pinned SPIFFE trust domain")
	}
	return func(r *http.Request) (string, bool) {
		if r == nil || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
			return "", false
		}
		leaf := r.TLS.VerifiedChains[0][0]
		if leaf == nil {
			return "", false
		}
		tenant, err := qrdbsdk.TenantFromCert(leaf, trustDomain)
		if err != nil || tenant == "" {
			return "", false
		}
		id, err := qrdbsdk.WorkloadFromCert(leaf)
		if err != nil || id.Kind != qrdbsdk.SpiffeKindService || id.TrustDomain != tenant {
			return "", false
		}
		return id.String(), true
	}, nil
}

// IdentityRequiredError is returned when the gates or the challenge route
// are built without an IdentityFunc.
type IdentityRequiredError struct{}

// Error implements the error interface.
func (e *IdentityRequiredError) Error() string {
	return "registry: the OCI distribution gates require an identity function"
}

// AttestationHandlerRequiredError is returned when the gates, or the
// challenge route, are built without an auth handler. The handler is
// always required: its registry policy authorizes every request, with or
// without attestation.
type AttestationHandlerRequiredError struct{}

// Error implements the error interface.
func (e *AttestationHandlerRequiredError) Error() string {
	return "registry: attestation requires a registry auth handler"
}

// NewAttestedGates builds the /v2/ read and write gates. Every request
// needs a workload identity (otherwise 401 UNAUTHORIZED). With
// cfg.RequireAttestation it also needs either a live session bound to
// that identity (HeaderRegistrySession) or fresh attestation evidence
// over a server-issued nonce (ociregistry.HeaderAttestationEvidence),
// otherwise 403 DENIED. Evidence that authenticates sets
// HeaderRegistrySession on the response. Every request on a session is
// authorized by the registry policy for its own method and path; a session
// proves attestation, not access to every resource. Without
// cfg.RequireAttestation the registry policy still authorizes every
// request for the caller's identity (otherwise 403 DENIED), so auth is
// always required.
// AttestationConfigConflictError is returned when an attestation config
// names a restriction (RequiredPCRs, AllowedAIKs or AttestationPolicy) but
// leaves RequireAttestation false, so the restriction would never be applied.
type AttestationConfigConflictError struct {
	Restriction string
}

// Error implements the error interface.
func (e *AttestationConfigConflictError) Error() string {
	return "registry: attestation restriction " + e.Restriction + " is set but RequireAttestation is false"
}

func NewAttestedGates(identity IdentityFunc, auth *ociregistry.RegistryAuthHandler, cfg ociregistry.RegistryAttestationConfig) (OCIDistGates, error) {
	return newAttestedGates(identity, auth, cfg, slog.Default())
}

// newAttestedGates is NewAttestedGates with the logger the gate writes
// refusal details to; nil means slog.Default().
func newAttestedGates(identity IdentityFunc, auth *ociregistry.RegistryAuthHandler, cfg ociregistry.RegistryAttestationConfig, logger *slog.Logger) (OCIDistGates, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if identity == nil {
		return OCIDistGates{}, &IdentityRequiredError{}
	}
	if auth == nil {
		return OCIDistGates{}, &AttestationHandlerRequiredError{}
	}
	// Restrictions without RequireAttestation would never run: the gate
	// takes the identity-only branch. Refuse the config instead of silently
	// dropping them.
	if !cfg.RequireAttestation {
		switch {
		case len(cfg.RequiredPCRs) > 0:
			return OCIDistGates{}, &AttestationConfigConflictError{Restriction: "required_pcrs"}
		case len(cfg.AllowedAIKs) > 0:
			return OCIDistGates{}, &AttestationConfigConflictError{Restriction: "allowed_aiks"}
		case cfg.AttestationPolicy != "":
			return OCIDistGates{}, &AttestationConfigConflictError{Restriction: "attestation_policy"}
		}
	}
	// The gates authenticate through auth, so a PCR baseline or AIK
	// allowlist in cfg holds only if auth enforces it.
	if err := auth.CheckAttestationRestrictions(cfg); err != nil {
		return OCIDistGates{}, err
	}
	g := &attestedGate{identity: identity, auth: auth, require: cfg.RequireAttestation, logger: logger}
	return OCIDistGates{Read: g.gate(false), Write: g.gate(true)}, nil
}

// attestedGate is the chain both gates run.
type attestedGate struct {
	identity IdentityFunc
	auth     *ociregistry.RegistryAuthHandler
	require  bool
	// logger receives the detail of each refusal; clients get fixed text.
	logger *slog.Logger
}

// gate returns the read (write false) or write gate.
func (g *attestedGate) gate(write bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler { return g.wrap(next, write) }
}

// requestScope is the repository the matched route names and the action
// the request takes on it: a read gate pulls, a write gate deletes on
// DELETE and pushes otherwise.
func requestScope(r *http.Request, write bool) ociregistry.PolicyScope {
	action := ociregistry.PolicyActionPull
	if write {
		action = ociregistry.PolicyActionPush
		if r.Method == http.MethodDelete {
			action = ociregistry.PolicyActionDelete
		}
	}
	return ociregistry.PolicyScope{Repository: mux.Vars(r)["name"], Action: action}
}

// wrap runs the gate chain before next. The registry policy sees the
// repository and action of the request (requestScope).
func (g *attestedGate) wrap(next http.Handler, write bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(ociregistry.WithPolicyScope(r.Context(), requestScope(r, write)))
		id, ok := g.identity(r)
		if !ok || id == "" {
			writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "a verified workload identity is required")
			return
		}
		if !g.require {
			if err := g.auth.AuthorizeIdentity(r.Context(), id, r); err != nil {
				g.refused(r, "authorize identity", err)
				writeOCIError(w, http.StatusForbidden, "DENIED", "access denied")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if msg, ok := g.attest(w, r, id); !ok {
			writeOCIError(w, http.StatusForbidden, "DENIED", msg)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// refused logs why the gate refused r. It logs the method and path, never
// the evidence or session headers.
func (g *attestedGate) refused(r *http.Request, step string, err error) {
	g.logger.Warn("registry: gate refused request", "step", step, "method", r.Method, "path", r.URL.Path, "error", err)
}

// attest admits the request on a session bound to id or on fresh
// evidence for id. A request on a session is authorized by the registry
// policy for its own method and path, and a denial refuses it. On refusal
// it returns the reason; the reason never echoes the evidence.
func (g *attestedGate) attest(w http.ResponseWriter, r *http.Request, id string) (string, bool) {
	ctx := r.Context()
	reason := "attestation required"
	if sid := r.Header.Get(HeaderRegistrySession); sid != "" {
		session, err := g.auth.LookupSession(ctx, sid)
		switch {
		case err != nil:
			g.refused(r, "lookup session", err)
			reason = "session is not valid"
		case session.ClientID != id:
			reason = "session is bound to another identity"
		default:
			if err := g.auth.Authorize(ctx, session, r); err != nil {
				g.refused(r, "authorize session", err)
				return "access denied", false
			}
			return "", true
		}
	}
	if r.Header.Get(ociregistry.HeaderAttestationEvidence) == "" {
		return reason, false
	}
	session, err := g.auth.Authenticate(ctx, r)
	if err != nil {
		g.refused(r, "authenticate", err)
		return "attestation failed", false
	}
	if session.ClientID != id {
		_ = g.auth.InvalidateSession(ctx, session.SessionID)
		return "attestation evidence is for another identity", false
	}
	w.Header().Set(HeaderRegistrySession, session.SessionID)
	return "", true
}

// RegisterAttestationChallengeRoute mounts POST /v2/_attestation/challenge
// on parent behind the identity gate alone. It answers
// {"nonce": "<base64>"}, a single-use nonce issued to the caller's
// identity for the TPM quote's qualifying data. Register it before
// RegisterOCIDistRoutes.
func RegisterAttestationChallengeRoute(parent *mux.Router, identity IdentityFunc, auth *ociregistry.RegistryAuthHandler) error {
	if identity == nil {
		return &IdentityRequiredError{}
	}
	if auth == nil {
		return &AttestationHandlerRequiredError{}
	}
	parent.HandleFunc(attestationChallengePath, func(w http.ResponseWriter, r *http.Request) {
		id, ok := identity(r)
		if !ok || id == "" {
			writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "a verified workload identity is required")
			return
		}
		nonce, err := auth.IssueChallenge(id)
		if err != nil {
			if errors.As(err, &ociregistry.ChallengesSaturatedError{}) {
				writeOCIError(w, http.StatusTooManyRequests, "TOOMANYREQUESTS", "too many outstanding challenges")
				return
			}
			slog.Default().Error("registry: issue attestation challenge", "method", r.Method, "path", r.URL.Path, "error", err)
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "internal server error")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"nonce": base64.StdEncoding.EncodeToString(nonce)})
	}).Methods(http.MethodPost)
	return nil
}
