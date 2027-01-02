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
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/fleetnodecert"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// fleetAppManagerAccessor is the narrow interface the register handler
// needs from the service layer for OAuth2 application creation.
type fleetAppManagerAccessor interface {
	// GetAppManager returns the IAM AppManager used to register the
	// fleet node's OAuth2 client application. Required for the
	// client_credentials grant flow.
	GetAppManager(ctx context.Context) (*iam.AppManager, error)
	// GetAppStorage returns the underlying AppStorage for direct access when
	// registering mTLS applications that require fields not exposed by AppManager.
	GetAppStorage(ctx context.Context) (iam.AppStorage, error)
}

// fleetIdentityStoreAccessor is the narrow interface the register handler
// needs from the service layer to enroll the identity the daemon's client
// certificate authenticates as. It is the same accessor every other IAM
// handler resolves the identity store through.
type fleetIdentityStoreAccessor interface {
	// GetIdentityStore returns the IAM identity store, whose user and role
	// persistence is routed to go-qrdb's canonical UserServicer / RoleClient
	// (pkg/server iam_init.go) — the same records go-qrdb's own authorization
	// resolves an mTLS principal's roles from.
	GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
}

// fleetEnrollRequest is the JSON body accepted by
// POST /api/v1/fleet/enroll. The daemon authenticates via its mTLS
// client certificate on the TLS handshake; this body only carries
// self-declared capabilities used for registry bookkeeping.
type fleetEnrollRequest struct {
	TenantID      string            `json:"tenant_id"`
	BindAddr      string            `json:"bind_addr,omitempty"`
	AdvertiseAddr string            `json:"advertise_addr,omitempty"`
	SandboxPolicy string            `json:"sandbox_policy,omitempty"`
	Hostname      string            `json:"hostname,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// fleetEnrollResponse mirrors the shape the daemon's enroller decodes
// with DisallowUnknownFields — field names are load-bearing.
//
// EventIngestAddr is the URL the fleet node must dial for the gRPC
// PushEvents bidi-stream. The REST listener intentionally advertises
// only http/1.1 in ALPN, so the daemon must dial the gRPC listener
// directly. When omitted (zero string) the fleet node skips event
// forwarding rather than dialing the wrong port.
//
// MTLSClientID is the client_id for the OAuth2 application registered
// with self_signed_tls_client_auth using the fleet node's mTLS peer certificate.
// When present, the fleet node should prefer /oauth2/token-mtls over
// /oauth2/token so that no client_secret is required on disk.
// Old fleet nodes that do not recognise this field fall back to client_secret.
type fleetEnrollResponse struct {
	ClientID         string   `json:"client_id"`
	ClientSecret     string   `json:"client_secret"`
	AgentID          string   `json:"agent_id"`
	ServiceAccountID string   `json:"service_account_id"`
	Role             string   `json:"role,omitempty"`
	Scopes           []string `json:"scopes"`
	EventIngestAddr  string   `json:"event_ingest_addr,omitempty"`
	MTLSClientID     string   `json:"mtls_client_id,omitempty"`
}

// defaultRegisterRequestMaxBytes caps the request body size on the
// register endpoint. The body is small (≤ a few KB); this guards a
// potentially-public endpoint against hostile large uploads.
const defaultRegisterRequestMaxBytes int64 = 64 * 1024

// The time limits of one enrolment. Its work and its rollback each stay below
// fleetEnrolmentClaimTTL, so neither runs after its claim could have expired
// and been taken by another replica's enrolment of the node.
const (
	// fleetEnrolmentClaimTTL is how long an enrolment's claim on its node
	// holds before another replica may take it over.
	fleetEnrolmentClaimTTL = 60 * time.Second
	// fleetEnrolmentWorkTimeout bounds the enrolment's own writes and its
	// registry commit.
	fleetEnrolmentWorkTimeout = 40 * time.Second
	// fleetEnrolmentRestoreTimeout bounds the rollback of a refused
	// enrolment. It runs without the request's cancellation, so a client that
	// went away does not leave the refused certificate's credentials in place.
	fleetEnrolmentRestoreTimeout = 20 * time.Second
	// fleetEnrolmentReleaseTimeout bounds the release of the claim.
	fleetEnrolmentReleaseTimeout = 5 * time.Second
)

// registerFleetEnrollmentPublicRoutes wires the mTLS-only register
// route (POST /api/v1/fleet/enroll) onto the root router. The
// endpoint is public with respect to the server-side authorization
// middleware because it IS the authentication bootstrap — the TLS
// handshake authenticates the caller via the client certificate.
//
// The TLS listener MUST be configured with ClientAuth set to
// VerifyClientCertIfGiven or RequireAndVerifyClientCert for this
// endpoint to be safe. Server bootstrap enforces this pairing.
func (s *Server) registerFleetEnrollmentPublicRoutes(router interface {
	Post(pattern string, h http.HandlerFunc)
}) {
	router.Post("/api/v1/fleet/enroll", s.HandleFleetEnroll)
}

// HandleFleetEnroll handles POST /api/v1/fleet/enroll. The TLS
// handshake establishes the daemon's identity via a client certificate
// issued by the server's CA. This handler extracts the tenant claim
// from the certificate's Organization field, verifies the required OU
// and ClientAuth EKU are present, and mints OAuth2 client credentials
// the daemon uses for heartbeat and event-forwarding from that point on.
//
// The request body's tenant_id is cross-checked against the certificate
// Organization value to prevent a valid certificate from registering
// for a tenant the operator did not intend.
func (s *Server) HandleFleetEnroll(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Extract & verify the mTLS peer certificate. TLS client-auth is
	// configured at the listener; an empty PeerCertificates slice here
	// means the listener admitted the request without a cert, which
	// indicates a misconfiguration.
	peer, err := extractFleetNodePeerCertificate(r)
	if err != nil {
		respondFleetEnrollError(w, r, http.StatusUnauthorized, "invalid_client", err.Error())
		return
	}

	// Cap body size before Unmarshal so a misbehaving client cannot
	// wedge the server by streaming a large payload on a public endpoint.
	limited := http.MaxBytesReader(w, r.Body, defaultRegisterRequestMaxBytes)
	body, err := io.ReadAll(limited)
	if err != nil {
		respondFleetEnrollError(w, r, http.StatusBadRequest, "invalid_request", "request body too large or unreadable")
		return
	}
	defer r.Body.Close()

	var req fleetEnrollRequest
	if err := json.Unmarshal(body, &req); err != nil {
		respondFleetEnrollError(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.TenantID) == "" {
		respondFleetEnrollError(w, r, http.StatusBadRequest, "invalid_request", "tenant_id is required")
		return
	}

	// The cert's subject OU carries the tenant (#1388). Cross-check
	// against the request body so a valid cert cannot be used to
	// register a daemon for an unintended tenant.
	certTenant := extractCertTenant(peer)
	if certTenant == "" {
		respondFleetEnrollError(w, r, http.StatusUnauthorized, "invalid_client", "peer certificate missing tenant claim (OU)")
		return
	}
	if certTenant != req.TenantID {
		respondFleetEnrollError(w, r, http.StatusForbidden, "tenant_mismatch",
			fmt.Sprintf("certificate tenant %q does not match request tenant %q", certTenant, req.TenantID))
		return
	}

	// The tenant go-qrdb will AUTHENTICATE this certificate into must be the
	// tenant being registered, or the identity enrolled below is written where
	// the authenticator never looks. qrdb derives it from the certificate's
	// tenant-scoped SPIFFE SAN (pkg/auth MTLSAuthenticator.TenantFromCert), so
	// that SAN — not the Organization claim cross-checked above — is the
	// authority when both are present.
	// A certificate with no tenant SPIFFE SAN is refused like any other
	// mismatch: it authenticates into no tenant, and the issuer never mints
	// one, so enrolling it would hand credentials to an identity nothing can
	// authorize.
	if err := assertCertAuthenticatesInto(peer, req.TenantID, s.config.SPIFFETrustDomain); err != nil {
		respondFleetEnrollError(w, r, http.StatusForbidden, "tenant_mismatch", err.Error())
		return
	}

	// Only a certificate this control plane's CA signed as a fleet node, and
	// recorded in the tenant's fleet node registry when it signed it, enrols.
	// The CA keeps no role mark on the certificate itself.
	if err := checkFleetNodeCertRecorded(ctx, s.fleetRegistrar, req.TenantID, peer); err != nil {
		if errors.Is(err, errInvalidPeerOU) {
			respondFleetEnrollError(w, r, http.StatusUnauthorized, "invalid_client", err.Error())
			return
		}
		s.logger.Warnf("agent register: fleet node certificate lookup failed for tenant=%s: %v", req.TenantID, err)
		respondFleetEnrollError(w, r, http.StatusServiceUnavailable, "server_error", "the fleet node certificate could not be checked")
		return
	}

	// The address is checked before anything is issued: a node the control
	// plane cannot dial would be placed work it can never be sent, and every
	// call routed to it would fail far from here (go-quicbaas#795).
	dialHost, reachability, err := s.fleetNodeDialAddress(ctx, &req, peer)
	if err != nil {
		code := "agent_address_unreachable"
		if errors.Is(err, orchestration.ErrAgentAddressLoopbackInCluster) {
			code = "agent_address_loopback_in_cluster"
		}
		respondFleetEnrollError(w, r, http.StatusUnprocessableEntity, code, err.Error())
		return
	}

	// The registration is described before anything is written, and the
	// names on the certificate are reserved first: an enrolment refused for a
	// name the control plane or another node holds writes no application,
	// grant, client or certificate identity.
	commonName := peer.Subject.CommonName
	appName := iam.FleetNodeAppName(req.TenantID, commonName)
	registrar, hasRegistrar := s.fleetRegistrar.(iam.FleetRegistrar)
	hasRegistrar = hasRegistrar && registrar != nil
	var regReq *iam.FleetRegistrarRequest
	var release func(context.Context) error
	enrolled := false
	if hasRegistrar {
		regReq = &iam.FleetRegistrarRequest{
			NodeID:   appName,
			TenantID: req.TenantID,
			Name:     appName,
			Host:     dialHost,
			// Set only when the node declared it; Host is then the same.
			AdvertisedAddress: strings.TrimSpace(req.AdvertiseAddr),
			Reachability:      string(reachability),
			Backends:          backendsFromRegisterMetadata(req.Metadata),
			NodeType:          "agent-runtime",
			Kind:              "daemon",
			Metadata:          mergeRegisterMetadata(&req, peer),
		}
		if reserver, ok := registrar.(fleetNameReserver); ok {
			reserved, err := reserver.ReserveFleetNodeNames(ctx, regReq)
			if err != nil {
				if status, code, refused := fleetRegistrarRefusal(err); refused {
					respondFleetEnrollError(w, r, status, code, err.Error())
					return
				}
				// A reservation that could not be checked refuses the
				// enrolment before anything is written: the names may be
				// another node's or the control plane's.
				s.logger.Warnf("agent register: name reservation failed for agent_id=%s: %v", appName, err)
				respondFleetEnrollError(w, r, http.StatusServiceUnavailable, "server_error", "the names on the certificate could not be reserved")
				return
			}
			release = reserved
		}
	}
	// An enrolment that fails after the reservation frees the names it
	// reserved, so they stay free for the next enrolment.
	defer func() {
		if enrolled || release == nil {
			return
		}
		if err := release(context.WithoutCancel(ctx)); err != nil {
			s.logger.Warnf("agent register: releasing the names reserved for agent_id=%s: %v", appName, err)
		}
	}()

	accessor, ok := s.service.(fleetAppManagerAccessor)
	if !ok {
		respondFleetEnrollError(w, r, http.StatusInternalServerError, "server_error", "agent registrar service not available")
		return
	}
	appManager, err := accessor.GetAppManager(ctx)
	if err != nil {
		respondFleetEnrollError(w, r, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	if appManager == nil {
		respondFleetEnrollError(w, r, http.StatusInternalServerError, "server_error", "IAM AppManager not initialized")
		return
	}

	// One enrolment of this identity at a time on this instance, from the
	// first credential read to the registry commit (and its compensation).
	unlock := lockFleetNodeEnrolment(req.TenantID, appName)
	defer unlock()

	// The enrolment's own work ends before its claim can expire, so no write
	// of this request runs beside another replica's enrolment of the node.
	ctx, cancelWork := context.WithTimeout(ctx, fleetEnrolmentWorkTimeout)
	defer cancelWork()
	claim, err := claimFleetEnrolment(ctx, accessor, req.TenantID, appName)
	if err != nil {
		s.logger.Warnf("agent register: claiming the enrolment of agent_id=%s: %v", appName, err)
		w.Header().Set("Retry-After", "5")
		message := "the enrolment could not be started; retry the enrolment"
		if errors.Is(err, iam.ErrFleetEnrolmentClaimed) {
			message = "another enrolment of this node is in progress; retry the enrolment"
		}
		respondFleetEnrollError(w, r, http.StatusServiceUnavailable, "temporarily_unavailable", message)
		return
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fleetEnrolmentReleaseTimeout)
		defer cancel()
		if err := claim.Release(releaseCtx); err != nil {
			s.logger.Warnf("agent register: releasing the enrolment claim of agent_id=%s: %v", appName, err)
		}
	}()

	// The writes below replace the credentials a re-enrolling node is
	// working with: its client secret, the key its certificate principal
	// is bound to and the mTLS application's pin. They are read first and
	// put back when this enrolment does not commit, so a refused
	// re-enrolment leaves the node holding credentials that still work.
	prior, err := snapshotFleetNodeCredentials(ctx, s.service, accessor, claim, req.TenantID, commonName, appName)
	if err != nil {
		s.logger.Warnf("agent register: reading the current credentials of agent_id=%s: %v", appName, err)
		w.Header().Set("Retry-After", "5")
		respondFleetEnrollError(w, r, http.StatusServiceUnavailable, "temporarily_unavailable",
			"the current credentials could not be read; retry the enrolment")
		return
	}
	defer func() {
		if enrolled {
			return
		}
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fleetEnrolmentRestoreTimeout)
		defer cancel()
		if err := prior.restore(restoreCtx); err != nil {
			s.logger.Warnf("agent register: restoring the credentials of agent_id=%s: %v", appName, err)
		}
	}()

	// Create the OAuth2 application the daemon will use for all future
	// authenticated calls (heartbeat, event forwarding). The app lives
	// in the claimed tenant; deletion of the tenant or app revokes the
	// daemon cleanly.
	//
	// RegisterAgentApp is keyed on the fleet node identity this request already
	// authenticated (tenant + certificate CN), so a daemon that retries
	// enrollment converges on the client it has instead of leaving an orphan
	// behind (go-quicbaas#644). Either way it leaves with a usable secret.
	//
	// Scopes is the GRANT, not a label: it is written onto the application
	// record and bounds every token the daemon is subsequently issued. The
	// register response advertised these entitlements long before anything
	// conferred them, so an enrolled fleet node authenticated fine and was then
	// refused 403 on every heartbeat (go-quicbaas#653).
	app, err := appManager.RegisterAgentAppRecorded(ctx, req.TenantID, commonName, iam.RegisterAppOptions{
		Name:           appName,
		GrantTypes:     []string{iam.GrantTypeClientCredentials},
		ResponseTypes:  []string{},
		ResourcePrefix: "agent-runtime",
		Scopes:         iam.FleetRuntimeGrant(),
	}, prior.recordApp)
	if err != nil {
		respondFleetEnrollError(w, r, http.StatusInternalServerError, "server_error", err.Error())
		return
	}

	// Confer the SAME grant on the identity the daemon's CERTIFICATE
	// authenticates as. The application grant above bounds the daemon's bearer
	// tokens, but go-qrdb authenticates any request carrying a client
	// certificate as the certificate's subject and resolves that principal's
	// authority from its user record — and the daemon presents its certificate
	// on every call because it needs one for /oauth2/token-mtls. Without this
	// the enrolled daemon authenticates as a principal holding no roles at all
	// and is refused 403 on every heartbeat (go-quicbaas#663).
	//
	// Fatal, not best-effort: a registration that hands back credentials the
	// control plane will refuse is not a registration, and the response below
	// advertises this exact grant.
	if err := enrollFleetNodeCertIdentity(ctx, s.service, req.TenantID, peer, prior.recordUser); err != nil {
		var invalid *iam.ValidationError
		if errors.As(err, &invalid) {
			respondFleetEnrollError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		respondFleetEnrollError(w, r, http.StatusInternalServerError, "server_error", err.Error())
		return
	}

	// Also register a self_signed_tls_client_auth application pinned to the
	// peer certificate. New fleet nodes use this to fetch tokens at /oauth2/token-mtls
	// without storing a client_secret on disk. Old fleet nodes ignore mtls_client_id.
	mtlsClientID := registerMTLSApp(ctx, s.logger, accessor, req.TenantID, appName, peer, prior.recordMTLSApp)

	// Publish into the fleet registry so the orchestrator dispatcher
	// can route work to the daemon immediately. Registration failures
	// are logged but do NOT roll back the OAuth2 app — the daemon
	// already has credentials it will use, and a failed register can
	// recover on the next heartbeat.
	if hasRegistrar {
		regMeta := regReq.Metadata
		// Stamp OAuth2 client IDs into the registration record so that
		// DisableFleetNode can revoke them at the IAM layer without a separate lookup.
		regMeta["oauth2_client_id"] = app.ClientID
		if mtlsClientID != "" {
			regMeta["mtls_client_id"] = mtlsClientID
		}
		// A daemon already in the registry is REFRESHED by this call rather
		// than refused (pkg/server fleetRegistrarAdapter), so the failures
		// that reach here are either a refusal about WHO is registering --
		// which the response must state, because the caller is being told it
		// may not have this record -- or an operational fault.
		//
		// An operational fault is RETRYABLE, never a success: the record is
		// what binds the node's certificate key (runtime dispatch pins it),
		// and a refresh that did not commit leaves the old key there. A 201
		// would let the node cache this enrolment under its new key and
		// heartbeat as healthy while no work can reach it; the 503 makes it
		// enrol again until the binding is committed.
		if regErr := registrar.RegisterFleetNode(ctx, regReq); regErr != nil {
			if status, code, refused := fleetRegistrarRefusal(regErr); refused {
				respondFleetEnrollError(w, r, status, code, regErr.Error())
				return
			}
			s.logger.Warnf("agent register: registrar failed for agent_id=%s: %v (the enrolment is refused as retryable)", appName, regErr)
			w.Header().Set("Retry-After", "5")
			respondFleetEnrollError(w, r, http.StatusServiceUnavailable, "temporarily_unavailable",
				"the fleet registration could not be committed; retry the enrolment")
			return
		}
	}

	s.logger.Infof("agent register: tenant=%s agent_id=%s client_id=%s cn=%s serial=%x",
		req.TenantID, appName, app.ClientID, commonName, peer.SerialNumber)

	// Resolve the gRPC ingest URL the daemon must dial for PushEvents.
	// The REST listener intentionally advertises only http/1.1 in ALPN,
	// so the daemon CANNOT use the REST host for the gRPC stream — that
	// is what produced the "no application protocol" handshake errors.
	// The configured value is plumbed in from server lifecycle; we
	// rewrite a wildcard host to the request's Host header (a known
	// dialable target from the fleet node's perspective).
	ingestAddr := dialableEventIngestAddr(s.eventIngestAddr(), r)

	enrolled = true
	RespondJSON(w, r, http.StatusCreated, &fleetEnrollResponse{
		ClientID:         app.ClientID,
		ClientSecret:     app.ClientSecret, // plaintext — only returned here
		AgentID:          appName,
		ServiceAccountID: appName,
		Role:             orchestration.FleetRuntimeRole,
		Scopes:           iam.FleetRuntimeGrant(),
		EventIngestAddr:  ingestAddr,
		MTLSClientID:     mtlsClientID,
	})
}

// fleetNodeDialAddress returns the address the control plane registers an
// enrolling node under and what it learned about reaching it.
//
// The node's advertised address wins when it declared one. Otherwise the
// address is derived from its bind address: a bind of 0.0.0.0:<port> or
// [::]:<port> can't be dialed as-is, so the host component is rewritten from
// the certificate or the self-reported hostname so the RemoteACPBackend
// dispatcher can reach it over the network.
//
// With a prober wired, an address the control plane cannot resolve and dial
// is refused with its *orchestration.AgentAddressUnreachableError; without
// one the address is registered as unverified.
func (s *Server) fleetNodeDialAddress(ctx context.Context, req *fleetEnrollRequest, peer *x509.Certificate) (string, fleetregistry.FleetNodeReachability, error) {
	address := strings.TrimSpace(req.AdvertiseAddr)
	if address == "" {
		address = dialableFleetNodeHost(req.BindAddr, req.Hostname, peer)
	}
	// A loopback address passes the probe on the node hosting the agent, but
	// no other node of a cluster can dial it.
	if s.fleetControlPlaneClustered() {
		if err := orchestration.RefuseLoopbackInCluster(address); err != nil {
			return "", "", err
		}
	}
	prober := s.fleetAddressProberOrNil()
	if prober == nil {
		return address, fleetregistry.FleetNodeReachabilityUnverified, nil
	}
	if err := prober.Probe(ctx, address); err != nil {
		return "", "", err
	}
	return address, fleetregistry.FleetNodeReachable, nil
}

// extractFleetNodePeerCertificate pulls the mTLS peer certificate from the
// request's TLS state and asserts it names a service principal (SPIFFE kind
// svc, which the fleet node issuer requests) and is a fleet node certificate
// (fleetnodecert.Check). Any missing/invalid value is surfaced as a typed
// error. Whether the CA recorded it as a fleet node is checked once the
// tenant is known (checkFleetNodeCertRecorded).
func extractFleetNodePeerCertificate(r *http.Request) (*x509.Certificate, error) {
	if r.TLS == nil {
		return nil, errMissingPeerCertificate
	}
	if len(r.TLS.PeerCertificates) == 0 {
		return nil, errMissingPeerCertificate
	}
	peer := r.TLS.PeerCertificates[0]
	if peer == nil {
		return nil, errMissingPeerCertificate
	}

	// A user certificate the same CA minted cannot enrol a node.
	if !namesServicePrincipal(peer) {
		return nil, errInvalidPeerOU
	}

	// The certificate a deploy issued the node: its own common name as a
	// name it verifies for, clientAuth and serverAuth.
	if err := fleetnodecert.Check(peer, peer.Subject.CommonName); err != nil {
		return nil, fmt.Errorf("agent register: %w", err)
	}
	return peer, nil
}

// extractCertTenant returns the tenant ID carried on the peer
// certificate's Organization field. Empty return means the claim is
// missing and registration must be rejected.
func extractCertTenant(cert *x509.Certificate) string {
	return iam.TenantFromSubjectOU(cert)
}

// sanitizeAppName delegates to iam.SanitizeAppName so the REST handler
// and any other in-package callers share the canonical sanitiser used
// by the fleet node deploy service when it pre-computes an expected
// AgentID for wait-online polling.
func sanitizeAppName(cn string) string {
	return iam.SanitizeAppName(cn)
}

// backendsFromRegisterMetadata returns the daemon's declared backends from the
// registration request metadata. Callers pass a comma-separated list under the
// "backends" key.
//
// An absent or empty key yields nil, and the record is written naming no
// backend. That is not a placeholder waiting to be filled in: the heartbeat
// DOES reconcile a record's backend axis now (go-quicbaas#699,
// orchestration.FleetNodeObservation), but it refuses an observation that reports
// no served backend, so a daemon that advertises nothing here stays
// advertising nothing until it serves something. A daemon whose runtime
// constructed no backend can honour no task, and the empty record is how that
// fault stays visible (go-quicbaas#681).
func backendsFromRegisterMetadata(meta map[string]string) []string {
	if meta == nil {
		return nil
	}
	raw, ok := meta["backends"]
	if !ok || raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// fleetRegistrarRefusal classifies a fleet-registry failure that is a refusal
// ABOUT THE CALLER rather than an operational fault, returning the status and
// error code the registration must answer with.
//
// Both refusals are answers to "may this certificate have this record?", and
// both must reach the daemon: a fleet node ID whose record belongs to a different
// principal is an identity takeover -- the ID is a SANITISED derivation of the
// certificate CommonName (iam.SanitizeAppName folds space, slash, colon and
// backslash to "-"), so two distinct subjects can address one record -- and an
// fleet node an operator disabled must not re-enroll its way back into service.
// A certificate naming the control plane or a name another registered node
// holds is refused too (orchestration.ErrFleetNodeNameTaken): the node link
// verifies a dialed node by name, so a colliding name would let one node
// answer for another.
//
// Everything else is operational and stays non-fatal to the registration.
func fleetRegistrarRefusal(err error) (status int, code string, refused bool) {
	switch {
	case errors.Is(err, orchestration.ErrFleetNodePrincipalMismatch):
		return http.StatusConflict, "agent_id_conflict", true
	case errors.Is(err, orchestration.ErrFleetNodeNameTaken):
		return http.StatusConflict, "agent_name_conflict", true
	case errors.Is(err, orchestration.ErrFleetNodeDisabled):
		return http.StatusForbidden, "agent_disabled", true
	default:
		return 0, "", false
	}
}

// fleetNodeCertAltNames returns the DNS names and IP addresses of cert,
// joined by commas.
// fleetNameReserver is a registrar that reserves the names on an enrolling
// node's certificate ahead of its registration (pkg/server
// fleetRegistrarAdapter), so HandleFleetEnroll refuses a taken name before
// it writes anything to IAM. The release it returns frees the names the
// call reserved; HandleFleetEnroll runs it when the enrolment fails after
// the reservation.
type fleetNameReserver interface {
	ReserveFleetNodeNames(ctx context.Context, req *iam.FleetRegistrarRequest) (release func(context.Context) error, err error)
}

func fleetNodeCertAltNames(cert *x509.Certificate) string {
	names := make([]string, 0, len(cert.DNSNames)+len(cert.IPAddresses))
	for _, name := range cert.DNSNames {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	for _, ip := range cert.IPAddresses {
		if ip != nil {
			names = append(names, ip.String())
		}
	}
	return strings.Join(names, ",")
}

// mergeRegisterMetadata produces the registry metadata we stamp on the
// registration record. Includes the daemon's sandbox policy and
// certificate fingerprint so operators auditing the registry can trace
// a row back to the issuing cert.
func mergeRegisterMetadata(req *fleetEnrollRequest, cert *x509.Certificate) map[string]string {
	out := map[string]string{
		"sandbox_policy": req.SandboxPolicy,
		"hostname":       req.Hostname,
	}
	if cert != nil && cert.SerialNumber != nil {
		out["cert_serial"] = cert.SerialNumber.Text(16)
	}
	if cert != nil && cert.Subject.CommonName != "" {
		// The record's OWNER. A re-registration may refresh this record only
		// when it presents the same principal, so this is load-bearing rather
		// than decorative (orchestration.FleetNodePrincipalMetadataKey).
		out[orchestration.FleetNodePrincipalMetadataKey] = cert.Subject.CommonName
	}
	if cert != nil {
		// The KEY that principal presented, in the stack's one canonical mTLS
		// identity algorithm -- the same thumbprint #674 binds onto the
		// enrolled user record. Refreshed on every registration and never
		// compared: a re-keyed renewal legitimately changes it, which is
		// exactly why EnrollFleetNodeCertIdentity re-pins the binding instead of
		// checking it.
		out[orchestration.FleetNodePrincipalKeyMetadataKey] = qrdbsdk.ComputeSPKIThumbprint(cert)
		// The other names the certificate answers to. Registration refuses a
		// certificate naming the control plane or another node
		// (orchestration.ErrFleetNodeNameTaken).
		if names := fleetNodeCertAltNames(cert); names != "" {
			out[orchestration.FleetNodeCertNamesMetadataKey] = names
		}
	}
	// The cert_ keys are the certificate's to fill: a body never sets one,
	// also when the certificate has no value for it.
	for k, v := range fleetnodecert.CallerMetadata(req.Metadata) {
		if _, exists := out[k]; !exists {
			out[k] = v
		}
	}
	return out
}

// registerMTLSApp creates a secondary OAuth2 application pinned to the fleet node's
// mTLS peer certificate using self_signed_tls_client_auth (RFC 8705 §2.2).
// On success it returns the new client_id; on failure it logs and returns "".
// Failure is non-fatal: the fleet node falls back to the legacy client_secret flow.
func registerMTLSApp(ctx context.Context, log interface {
	Warnf(format string, args ...interface{})
	Infof(format string, args ...interface{})
}, accessor fleetAppManagerAccessor, tenantID, baseAppName string, peer *x509.Certificate, beforeWrite func(*iam.Application)) string {
	appStorage, err := accessor.GetAppStorage(ctx)
	if err != nil || appStorage == nil {
		log.Warnf("agent register: app storage unavailable, skipping self_signed_tls_client_auth registration: %v", err)
		return ""
	}
	mtlsAppName := baseAppName + "-mtls"
	thumbprint := iam.CertThumbprintS256(peer)
	mtlsApp := &iam.Application{
		ClientID:                mtlsAppName,
		Name:                    mtlsAppName,
		TenantID:                tenantID,
		GrantTypes:              []string{iam.GrantTypeClientCredentials},
		ResponseTypes:           []string{},
		ResourcePrefix:          "agent-runtime",
		Scopes:                  iam.FleetRuntimeGrant(),
		TokenEndpointAuthMethod: iam.AuthMethodSelfSignedTLSClientAuth,
		MTLSCertThumbprint:      thumbprint,
	}
	announce := func() {
		if beforeWrite != nil {
			stored := *mtlsApp
			beforeWrite(&stored)
		}
	}
	announce()
	createErr := appStorage.CreateApp(ctx, mtlsApp)
	if createErr == nil {
		log.Infof("agent register: self_signed_tls_client_auth app registered: client_id=%s thumbprint=%s", mtlsAppName, thumbprint)
		return mtlsAppName
	}
	// coded-sentinel-ok: the whole already-exists class is the intent. The mTLS
	// client id is derived from the fleet node identity, so an already-present
	// record under it is this fleet node's own from an earlier enrollment; every
	// other failure class is the operational one this branch reports.
	if !errors.Is(createErr, iam.ErrAlreadyExists) {
		log.Warnf("agent register: failed to register self_signed_tls_client_auth app %s: %v", mtlsAppName, createErr)
		return ""
	}

	// The client id is derived from the fleet node identity, so a repeat enrollment
	// finds its own record. Re-pin it to the certificate the daemon is
	// presenting NOW -- a renewed certificate has a different thumbprint, and
	// leaving the old one pinned locks the daemon out of /oauth2/token-mtls --
	// and hand the id back, so the response is not silently missing the mTLS
	// credential on every registration after the first (go-quicbaas#644).
	announce()
	if updateErr := appStorage.UpdateApp(ctx, mtlsApp); updateErr != nil {
		log.Warnf("agent register: failed to re-pin self_signed_tls_client_auth app %s: %v", mtlsAppName, updateErr)
		return ""
	}
	log.Infof("agent register: self_signed_tls_client_auth app re-pinned: client_id=%s thumbprint=%s", mtlsAppName, thumbprint)
	return mtlsAppName
}

// assertCertAuthenticatesInto verifies the certificate authenticates into
// tenantID — the tenant whose IAM the enrolled identity is written to.
//
// go-qrdb derives an mTLS identity's tenant from the certificate's
// tenant-scoped SPIFFE SAN, falling back to the first Organizational Unit when
// there is none (pkg/auth MTLSAuthenticator.TenantFromCert). This endpoint
// requires OU=fleet nodes, so that fallback can never name a tenant: a certificate
// carrying no SPIFFE SAN authenticates into a tenant called "agents" and its
// principal is unresolvable wherever this enrollment writes it. Both
// conditions refuse the certificate.
//
// A malformed SAN fails closed, exactly as qrdb's authenticator does with it.
//
// trustDomain is the operator's configured SPIFFE trust domain: a service SAN
// from any other domain is refused, as normal authentication refuses it.
func assertCertAuthenticatesInto(peer *x509.Certificate, tenantID, trustDomain string) error {
	certTenant, err := qrdbsdk.TenantFromCert(peer, trustDomain)
	switch {
	case err == nil:
		if certTenant != tenantID {
			return &FleetNodeCertTenantMismatchError{Certificate: certTenant, Registering: tenantID}
		}
		// The SAN's kind marks the certificate as an agent's (ruling 62(a)):
		// a fleet node is a machine identity, never a human user's.
		id, idErr := qrdbsdk.WorkloadFromCert(peer)
		if idErr != nil {
			return &FleetNodeCertSPIFFEInvalidError{Cause: idErr}
		}
		if id.Kind != qrdbsdk.SpiffeKindService {
			return &FleetNodeCertKindError{Kind: id.Kind}
		}
		return nil
	case errors.Is(err, qrdbsdk.ErrSpiffeNoTenantID):
		return &FleetNodeCertNoSPIFFETenantError{CommonName: peer.Subject.CommonName}
	default:
		return &FleetNodeCertSPIFFEInvalidError{Cause: err}
	}
}

// FleetNodeCertKindError reports a client certificate whose tenant SPIFFE SAN
// names a workload kind other than svc. The kind is what marks a certificate
// as a fleet node's (ruling 62(a)); a user's certificate cannot register one.
type FleetNodeCertKindError struct {
	// Kind is the SPIFFE kind the certificate's SAN names.
	Kind string
}

func (e *FleetNodeCertKindError) Error() string {
	return fmt.Sprintf("agent register: peer certificate's SPIFFE SAN names kind %q, want %q",
		e.Kind, qrdbsdk.SpiffeKindService)
}

// enrollFleetNodeCertIdentity confers the fleet node runtime grant on the identity the
// daemon's client certificate authenticates as, through the identity store
// whose users and roles ARE go-qrdb's (pkg/server iam_init.go routes both to
// the embedded node). See iam.IdentityStore.EnrollFleetNodeCertIdentity for why a
// certificate principal can hold authority no other way.
func enrollFleetNodeCertIdentity(ctx context.Context, service interface{}, tenantID string, peer *x509.Certificate, beforeWrite func(*iam.User)) error {
	accessor, ok := service.(fleetIdentityStoreAccessor)
	if !ok {
		return errFleetNodeIdentityStoreUnavailable
	}
	store, err := accessor.GetIdentityStore(ctx)
	if err != nil {
		return err
	}
	if store == nil {
		return errFleetNodeIdentityStoreUnavailable
	}
	_, err = store.EnrollFleetNodeCertIdentity(ctx, tenantID, iam.FleetNodeCertIdentityOptions{
		Certificate: peer,
		DisplayName: peer.Subject.CommonName,
		// The ONE definition of what a fleet node daemon may do, shared with the
		// OAuth2 application grant: one daemon, one grant, whichever of its two
		// credentials it presents.
		Permissions: iam.FleetRuntimeGrant(),
		BeforeWrite: beforeWrite,
	})
	return err
}

// errFleetNodeAppStorageUnavailable indicates the application storage the
// node's current credentials are read from is not wired.
var errFleetNodeAppStorageUnavailable = errors.New("agent register: IAM application storage not available")

// FleetNodeCertTenantMismatchError reports a client certificate whose SPIFFE SAN
// authenticates into a different tenant than the one being registered.
type FleetNodeCertTenantMismatchError struct {
	// Certificate is the tenant the certificate authenticates into.
	Certificate string
	// Registering is the tenant the registration names.
	Registering string
}

// Error implements the error interface.
func (e *FleetNodeCertTenantMismatchError) Error() string {
	return "agent register: certificate authenticates into tenant " + strconv.Quote(e.Certificate) +
		", not the registering tenant " + strconv.Quote(e.Registering)
}

// FleetNodeCertNoSPIFFETenantError reports a client certificate carrying no
// tenant-scoped SPIFFE SAN. Such a certificate authenticates into a tenant
// named by its OU — "agents" on this endpoint — so no enrollment in the
// registering tenant could ever authorize it.
type FleetNodeCertNoSPIFFETenantError struct {
	// CommonName is the certificate subject, for the operator's log.
	CommonName string
}

// Error implements the error interface.
func (e *FleetNodeCertNoSPIFFETenantError) Error() string {
	return "agent register: certificate for " + strconv.Quote(e.CommonName) +
		" carries no tenant-scoped SPIFFE SAN, so it cannot authenticate into the registering tenant"
}

// FleetNodeCertSPIFFEInvalidError reports a malformed SPIFFE SAN. Fails closed,
// matching go-qrdb's authenticator.
type FleetNodeCertSPIFFEInvalidError struct {
	// Cause is the SPIFFE parse failure.
	Cause error
}

// Error implements the error interface.
func (e *FleetNodeCertSPIFFEInvalidError) Error() string {
	return "agent register: certificate SPIFFE identity is invalid: " + e.Cause.Error()
}

// Unwrap exposes the parse failure to errors.Is / errors.As.
func (e *FleetNodeCertSPIFFEInvalidError) Unwrap() error { return e.Cause }

// errFleetNodeIdentityStoreUnavailable indicates the identity store the fleet node's
// certificate principal must be enrolled in is not wired. Registration fails
// closed rather than issuing credentials the control plane will refuse.
var errFleetNodeIdentityStoreUnavailable = errors.New("agent register: IAM identity store not available")

// fleetEnrollErrorBody is the JSON shape for registration error
// responses. It mirrors the OAuth2 error envelope (RFC 6749 §5.2) so
// operators can parse errors with the same code as /oauth2/token.
type fleetEnrollErrorBody struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description,omitempty"`
}

// respondFleetEnrollError writes a structured error response.
func respondFleetEnrollError(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	body := &fleetEnrollErrorBody{Error: code, ErrorDescription: detail}
	w.Header().Set("Cache-Control", "no-store")
	enc, err := json.Marshal(body)
	if err != nil {
		RespondInternalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(enc)))
	w.WriteHeader(status)
	writeResponseBody(w, r, enc)
}

// Typed errors for fleet node mTLS register.
var (
	// errMissingPeerCertificate indicates the TLS handshake did not
	// present a peer certificate. Surfaced to operators as 401.
	errMissingPeerCertificate = errors.New("agent register: missing mTLS peer certificate")

	// errInvalidPeerOU indicates the peer certificate is not a fleet node
	// certificate: it names no service principal, or the control plane's CA
	// did not record it as a fleet node when it signed it.
	errInvalidPeerOU = errors.New("agent register: peer certificate is not a fleet node certificate this control plane's CA recorded")
)

// dialableFleetNodeHost returns a "host:port" string the orchestrator can
// dial to reach the daemon. When bindAddr uses a wildcard host (0.0.0.0
// or [::]) the function rewrites the host component using (in order of
// preference): the peer certificate's CN with the "agent-" prefix
// stripped (the issued cert uses the daemon's LAN IP as the CN — always
// resolvable), the first DNS SAN, and finally the self-reported
// hostname (a short hostname that may or may not resolve centrally).
// Returns bindAddr unchanged when the host is already a concrete IP or
// DNS name.
func dialableFleetNodeHost(bindAddr, hostname string, peer *x509.Certificate) string {
	if bindAddr == "" {
		return bindAddr
	}
	host, port, err := net.SplitHostPort(bindAddr)
	if err != nil {
		return bindAddr
	}
	if !isWildcardHost(host) {
		return bindAddr
	}
	if peer != nil {
		if cn := strings.TrimPrefix(peer.Subject.CommonName, "agent-"); cn != "" && cn != peer.Subject.CommonName {
			return net.JoinHostPort(cn, port)
		}
		if len(peer.DNSNames) > 0 {
			return net.JoinHostPort(peer.DNSNames[0], port)
		}
	}
	if hostname != "" {
		return net.JoinHostPort(hostname, port)
	}
	return bindAddr
}

// isWildcardHost reports whether host is a wildcard bind address that
// can't be dialed as a destination.
func isWildcardHost(host string) bool {
	return host == "" || host == "0.0.0.0" || host == "::" || host == "[::]"
}

// dialableEventIngestAddr rewrites a configured ingest URL whose host
// component is a wildcard bind (0.0.0.0 / ::) into a URL that uses the
// request's Host header instead. The fleet node already proved that Host is
// reachable by reaching this handler; using it for the gRPC dial keeps
// SNI/cert verification consistent with the REST connection.
//
// Returns the empty string when configured is empty so the response
// omits event_ingest_addr (fleet node then disables event forwarding rather
// than dialing a wrong port).
//
// Returns configured unchanged when its host is already a concrete IP
// or DNS name. Returns the empty string when configured is unparseable
// — a malformed configured URL is a server bug; refusing to advertise
// it is safer than returning a value the fleet node will fail to dial.
func dialableEventIngestAddr(configured string, r *http.Request) string {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return ""
	}
	u, err := url.Parse(configured)
	if err != nil || u.Host == "" {
		return ""
	}
	host := u.Hostname()
	if !isWildcardHost(host) {
		return u.String()
	}
	// Wildcard bind — substitute the request's Host (the dialable
	// endpoint the fleet node already used to reach this handler). Strip
	// any port from r.Host and reuse the configured URL's port.
	reqHost := r.Host
	if h, _, splitErr := net.SplitHostPort(reqHost); splitErr == nil {
		reqHost = h
	}
	if reqHost == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		u.Host = reqHost
	} else {
		u.Host = net.JoinHostPort(reqHost, port)
	}
	return u.String()
}

// Compile-time interface checks so a refactor of iam's types is caught
// before runtime.
var _ = orchestration.FleetNodeStatusRegistered
