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
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/test/bufconn"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// installRemoteBackendResolver wires the BackendDispatcher's optional
// resolver that routes daemon-kind registrations to a RemoteACPBackend. When
// the resolver returns (backend, true), the orchestrator dispatches through
// it; otherwise the dispatcher falls back to local backends registered at
// NewAgentService. The resolver is the runtime glue that turns the registry
// + daemon-side gRPC server into a working remote execution path.
//
// Prerequisites:
//   - s.fleetRegistry is non-nil (set during IAM init; see iam_init.go)
//
// When it is missing we log and skip resolver installation — the central
// continues to run with only local backends.
func (s *Server) installRemoteBackendResolver(agentSvc orchestration.AgentService) {
	if s.fleetRegistry == nil {
		s.logger.Warn("Remote backend resolver not installed: agent registry unavailable")
		return
	}
	wirer, ok := agentSvc.(interface {
		SetRemoteBackendResolver(orchestration.RemoteBackendResolver)
	})
	if !ok {
		s.logger.Warn("Remote backend resolver not installed: agent service lacks SetRemoteBackendResolver")
		return
	}

	adapter := logger.NewAdapter(s.logger)
	pool := newRemoteBackendPool(s.fleetRegistry, s.config.Orchestration.HostAffinity, adapter)
	// A daemon silent past the heartbeat bound is not dispatched to, and a
	// spawn that mounts this daemon's signing socket is placed only on an agent
	// that proved it can reach this daemon's sockets root (go-quicbaas#981).
	pool.staleAfter = s.config.Orchestration.HeartbeatTimeout
	pool.auditor = newOrchestrationStoreAuditor(s.auditLoggerForStores)
	if socketsRoot, rootErr := s.socketsRoot(); rootErr == nil {
		pool.signingRoot = socketsRoot
	}
	// Placement ranks eligible agents by the jobs live on each, so work
	// spreads across the fleet rather than onto the first agent listed.
	if reporter, ok := agentSvc.(orchestration.FleetLoadReporter); ok {
		pool.liveLoad = reporter.LiveJobsByHost
	}
	// Every signature relayed to a fleet node lands on the platform audit
	// trail, beside the orchestration stores' own records.
	pool.signingAudit = newSigningRelayAuditor(s.auditLoggerForStores)

	// Wire the embedded dialer registry so in-process agents bypass TCP.
	// Initialized here so the pool is ready before embedded agent startup;
	// the registry itself is populated later by installEmbeddedBackendDialer.
	if s.embeddedDialerRegistry == nil {
		s.embeddedDialerRegistry = NewEmbeddedDialerRegistry()
	}
	pool.embeddedDialers = s.embeddedDialerRegistry

	// A fleet node is dialed with mutual TLS: this server's node-link client
	// credential, read at each handshake so a renewed one is presented, and
	// the CAs that sign fleet node certificates.
	pool.nodeLinkTLS = s.nodeLinkClientTLS
	pool.nodeLinkRoots = s.nodeLinkRootCAs
	pool.trustGeneration = s.nodeLinkTrustGeneration
	pool.trustsCA = s.nodeLinkTrustsCA
	// A change of the trusted CAs (UpdateCA, a member CA refresh) revalidates
	// the pool's node links at once, so a connection under a withdrawn CA is
	// closed without waiting for the next lookup of its host.
	s.onNodeLinkTrustChange(pool.revalidateLinks)

	// The embedded agent heartbeats nothing, so placement samples this host
	// for it. Without a sampler it stays unmeasured and admission refuses it.
	if sampler, samplerErr := s.embeddedHostMetricsSampler(adapter); samplerErr != nil {
		s.logger.Warnf("Embedded agent host metrics unavailable; admission will refuse it: %v", samplerErr)
	} else {
		pool.embeddedMetrics = sampler.Sample
	}

	wirer.SetRemoteBackendResolver(pool.resolve)
	s.logger.Info("Remote backend resolver installed: daemon-kind registrations will be dispatched via RemoteACPBackend")
}

// embeddedHostMetricsSampler returns a sampler of this host for the embedded
// agent, measuring disk where the embedded agent works. It is sampled once
// here because CPU utilisation is derived between two samples: the first
// placement then reads a utilisation rather than finding it unread.
func (s *Server) embeddedHostMetricsSampler(log interfaces.Logger) (fleet.HostMetricsSampler, error) {
	workDir := s.config.Server.EmbeddedFleetNode.DataDir
	if workDir == "" {
		workDir = s.config.Storage.DataDir
	}
	sampler, err := fleet.NewHostMetricsSampler(log, workDir)
	if err != nil {
		return nil, err
	}
	sampler.Sample(context.Background())
	return sampler, nil
}

// ownListenHost returns the host this server's listeners actually bind: the
// enabled listeners' shared bind_address (NodeListenHost), or server.host when
// none is set. On a conflict the boot already refuses (buildQRDBConfig), so
// server.host is only a fallback here. wildcard reports an empty or
// unspecified address, which is not dialable as such.
func ownListenHost(cfg *config.ServerConfig) (host string, wildcard bool) {
	h := cfg.Host
	if resolved, _, ok := cfg.NodeListenHost(); ok {
		h = resolved
	}
	h = strings.TrimSpace(h)
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if h == "" {
		return "", true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsUnspecified() {
		return h, true
	}
	return h, false
}

// nodeLinkClientTLS returns the mutual TLS this server dials a fleet node's
// runtime link with: its node-link client credential
// (nodeLinkClientCredential), which the node accepts as the control
// plane's, and only the CAs that sign fleet node certificates
// (nodeLinkRootCAs): the platform CA, with every member's in cluster mode.
// The listener's certificate is never presented: it may serve TLS only, and
// what it names does not make it the control plane's. Nil while the platform
// CA is not ready, its bundle cannot be read or the credential cannot be
// issued; orchestration.NewRemoteACPBackend then refuses the dial.
func (s *Server) nodeLinkClientTLS() *tls.Config {
	roots := s.nodeLinkRootCAs()
	if roots == nil {
		return nil
	}
	if _, err := s.nodeLinkClientCredential(context.Background()); err != nil {
		if s.logger != nil {
			s.logger.Warnf("Fleet node link unavailable: %v", err)
		}
		return nil
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    roots,
		// Read at each handshake, so a renewed credential is the one
		// presented by a backend built before the renewal.
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return s.nodeLinkClientCredential(context.Background())
		},
	}
}

// =============================================================================
// remoteBackendPool
// =============================================================================

// remoteBackendPool caches RemoteACPBackend instances so we don't re-dial per
// spawn request. The cache is two levels — daemon host, then the backend name
// the caller asked for — because both axes vary independently: one daemon
// serves several backends, and each backend name needs its own instance to
// stamp on the wire (go-quicbaas#937). Cache entries are evicted when the
// backing registration goes offline (via heartbeat expiry detected on next
// resolve call) or is replaced by a new registration on the same host.
type remoteBackendPool struct {
	registry orchestration.FleetRegistry
	logger   interfaces.Logger

	// hostAffinityCfg carries the operator-level enforcement default for
	// host_affinity hints. Per-request HostAffinityStrict overrides via
	// context still take precedence; this is the fall-through default.
	hostAffinityCfg config.SchedulerHostAffinityConfig

	// embeddedDialers maps FleetNode.Host to a bufconn dialer for
	// embedded agents. When non-nil and a dialer is found for a host, the
	// pool bypasses the TCP/TLS dial path entirely.
	embeddedDialers *EmbeddedDialerRegistry

	// staleAfter is the heartbeat bound past which a registration is not
	// dispatched to, whatever its status says. Non-positive selects
	// orchestration.DefaultFleetHeartbeatTimeout.
	staleAfter time.Duration

	// now is the clock liveness is judged against; nil is time.Now.
	now func() time.Time

	// auditor records remote spawns a daemon refused for an exhausted
	// account pool; nil records nothing.
	auditor orchestration.StoreAuditor

	// signingRoot is this daemon's signing sockets root. Its marker names the
	// identifier a signing spawn requires of an agent; empty (or a root with
	// no marker yet) means no agent can be proved to reach it.
	signingRoot string

	// liveLoad reports the jobs live on each agent host, which placement ranks
	// eligible agents by. Nil counts every agent as idle.
	liveLoad func() map[string]int

	// signingAudit records every signature relayed to a fleet node.
	signingAudit orchestration.SigningRelayAuditor

	// nodeLinkTLS returns the mutual TLS a fleet node is dialed with (the
	// control plane's certificate and the cluster CA). Nil, or a nil answer,
	// leaves a node reachable only through an embedded dialer:
	// orchestration.NewRemoteACPBackend refuses a dial without TLS.
	nodeLinkTLS func() *tls.Config

	// nodeLinkRoots returns the CAs a node's certificate must verify under,
	// read at each node-link handshake (Server.nodeLinkRootCAs), so a
	// backend built before a CA joined the trust verifies a node that
	// reconnects under it. Nil verifies against nodeLinkTLS's RootCAs as built.
	nodeLinkRoots func() *x509.CertPool

	// trustGeneration names the CAs nodeLinkTLS verifies nodes against
	// (Server.nodeLinkTrustGeneration). A change retires every pooled backend
	// whose node link was not verified under a CA that is still trusted
	// (trustsCA). Nil is a trust that never changes.
	trustGeneration func() string

	// trustsCA reports whether the CA certificate (DER) is still one
	// nodeLinkTLS verifies nodes against (Server.nodeLinkTrustsCA). Every
	// node-link handshake must verify under a CA it reports, so a backend
	// built under an older trust never connects under a CA that has left it;
	// and a backend whose last handshake verified under a CA it still
	// reports survives a change of the other CAs. Nil is a trust that never
	// changes.
	trustsCA func(der []byte) bool

	// links maps each backend this pool built with node-link TLS -> the
	// record of the CA its handshakes verified under. Guarded by mu.
	links map[*orchestration.RemoteACPBackend]*nodeLinkRecord

	// detached holds the backends a re-enrollment or replacement dropped
	// from entries and retired (storeBackend): one an operation still uses
	// keeps its connection until the operation ends. They keep their links
	// record, and revalidateLinks closes those whose CA left the trust, as
	// it does the pooled ones. Guarded by mu.
	detached map[*orchestration.RemoteACPBackend]struct{}

	// linkMu orders a handshake's trust check and the write of its CA
	// (recordingLinkTLS) with every read of a record (stillVerified): a
	// revalidation either sees the CA the handshake records, or the
	// handshake checks the trust after the change and is refused. Taken
	// after mu, never before it.
	linkMu sync.Mutex

	// embeddedMetrics samples this host for the embedded agent, which
	// heartbeats nothing. Nil leaves the embedded agent unmeasured, which
	// admission refuses.
	embeddedMetrics func(context.Context) *fleetregistry.HostMetrics

	// placeMu guards placements and admission.
	placeMu sync.Mutex
	// admission is what a new session's agent must pass: health, declared
	// width and measured room. Built on first use (admissionLocked) so its
	// stale bound is staleAfter as configured.
	admission *orchestration.FleetAdmission
	// placements maps agent host -> when spawns were placed there, pruned to
	// recentPlacementWindow on read.
	placements map[string][]time.Time

	mu sync.Mutex
	// entries maps daemon host -> the backends constructed for it.
	entries map[string]*pooledDaemon
}

// pooledDaemon holds every backend instance constructed for one daemon host.
//
// THE HOST IS THE INVALIDATION UNIT, THE BACKEND NAME IS THE CACHE AXIS. A
// daemon replaced at the same address, re-enrolled under another principal or
// key invalidates all of its backends at once, which a flat map keyed by
// host+backend could only do by scanning; a lookup for a second backend on a
// live daemon adds an instance beside the first rather than replacing it. A
// change of trust is judged per backend, by the CA its own connection
// verified under (nodeLinkRecord).
type pooledDaemon struct {
	// binding is what the backends were dialed against (backendBinding).
	binding string
	// identity is the node the backends were dialed against (nodeIdentity).
	identity string
	// backends maps the REQUESTED backend name -> the instance that serves it.
	backends map[string]*orchestration.RemoteACPBackend
}

// nodeLinkRecord is the CA one backend's node link was last verified under.
// The backend's handshakes write it, after the node's chain verified under a
// CA the pool still trusts and the node's certificate names the identity and
// key its registration records; the pool reads it when the trust changes.
type nodeLinkRecord struct {
	mu sync.Mutex
	ca []byte
}

func (r *nodeLinkRecord) set(der []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ca = bytes.Clone(der)
}

func (r *nodeLinkRecord) get() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ca
}

// retireBackends retires every instance of a pool entry the pool dropped;
// each closes its conn pool once no operation uses it. A nil entry is none.
func retireBackends(entry *pooledDaemon) {
	if entry == nil {
		return
	}
	for _, b := range entry.backends {
		if b != nil {
			b.Retire()
		}
	}
}

func newRemoteBackendPool(
	registry orchestration.FleetRegistry,
	hostAffinityCfg config.SchedulerHostAffinityConfig,
	logger interfaces.Logger,
) *remoteBackendPool {
	return &remoteBackendPool{
		registry:        registry,
		hostAffinityCfg: hostAffinityCfg,
		logger:          logger,
		entries:         map[string]*pooledDaemon{},
	}
}

// resolve implements orchestration.RemoteBackendResolver. Returns (backend,
// true) when a registered daemon satisfies all of: serving the requested
// backend, host-affinity, and GPU constraints; returns (nil, false) to let
// the dispatcher fall through to local backends.
//
// Filtering rules applied in order:
//  1. Backend filter: agent must serve the named backend, primary or capability
//     (orchestration.FleetNodeServesBackend — the one predicate every backend
//     filter in the stack shares).
//  2. Host-affinity filter (when non-empty): Name, Host exact match, or Host prefix match.
//  3. GPU filter (when GpuRequired): agent Capabilities must contain "gpu".
//
// When all online agents exist but none survives filtering, a
// NoMatchingFleetNodeError is logged; (nil, false) is still returned so the
// dispatcher can surface BackendNotFoundError to the caller.
func (p *remoteBackendPool) resolve(ctx context.Context, backend, projectID string) (orchestration.AgentBackend, bool) {
	if orchestration.TenantFromContext(ctx) == "" {
		return nil, false
	}
	// A registration that is superseded while its backend is bound is never
	// dispatched to, nor replaced by the record read in its place: selection
	// runs again from the registry with the same constraints (status, host
	// affinity, capability, spawn admission), so a node disabled or moved
	// meanwhile is not sent the call.
	var lost *orchestration.FleetNode
	for attempt := 0; attempt < remoteBackendBindAttempts; attempt++ {
		built, ok, superseded := p.resolveOnce(ctx, backend, projectID)
		if superseded != nil {
			lost = superseded
			continue
		}
		if !ok && lost != nil {
			// The request was placed on a node that has since gone; finding
			// no replacement is not an ordinary miss, and it never falls
			// through to a local backend of the same name. A refusal the
			// reselection stashed itself stays the answer (first one wins).
			p.logger.Warnf("remote resolver: no replacement for a superseded node: host=%s backend=%s", lost.Host, backend)
			orchestration.StashResolveError(ctx, &orchestration.RemoteNodeUnusableError{
				NodeID: lost.ID, Host: lost.Host, Backend: backend, Cause: errRemoteBindingChanged,
			})
		}
		return built, ok
	}
	p.logger.Warnf("remote resolver: registrations kept changing: backend=%s", backend)
	orchestration.StashResolveError(ctx, &orchestration.RemoteNodeUnusableError{
		Host: orchestration.HostAffinityFromContext(ctx), Backend: backend, Cause: errRemoteBindingChanged,
	})
	return nil, false
}

// resolveOnce selects a node for backend and binds its backend; superseded
// reports that the selected registration changed while it was being bound.
func (p *remoteBackendPool) resolveOnce(ctx context.Context, backend, projectID string) (orchestration.AgentBackend, bool, *orchestration.FleetNode) {
	tenantID := orchestration.TenantFromContext(ctx)
	hostAffinity := orchestration.HostAffinityFromContext(ctx)
	gpuRequired := orchestration.GpuRequiredFromContext(ctx)
	image := orchestration.ContainerImageFromContext(ctx)

	// Pull all tenant+backend matches across multiple status values; a
	// just-enrolled daemon is in FleetNodeStatusRegistered until its first
	// heartbeat, which would otherwise hide it from dispatch.
	var allRegs []*orchestration.FleetNode
	for _, status := range []orchestration.FleetNodeStatus{
		orchestration.FleetNodeStatusRunning,
		orchestration.FleetNodeStatusIdle,
		orchestration.FleetNodeStatusRegistered,
	} {
		regs, err := p.registry.ListFleetNodes(ctx, tenantID, &orchestration.FleetNodeFilter{
			Backend: backend,
			Status:  status,
		})
		if err != nil {
			p.logger.Warnf("remote resolver: list agents failed: tenant=%s backend=%s status=%s err=%v",
				tenantID, backend, status, err)
			continue
		}
		allRegs = append(allRegs, regs...)
	}
	if len(allRegs) == 0 {
		return nil, false, nil
	}

	// FRESHNESS DECIDES PLACEMENT ONLY. A new session is not sent to an agent
	// that has gone quiet; an existing session's operation still goes to the
	// agent that holds it, whose own answer is the only one that counts — a
	// missed heartbeat is not evidence the session is gone.
	if orchestration.SpawnPlacementFromContext(ctx) {
		allRegs = p.measureEmbedded(ctx, p.liveRegistrations(allRegs))
	}
	signingTrait, signingErr := p.requiredSigningTrait(ctx)
	if signingErr != nil {
		p.logger.Warnf("remote resolver: signing placement: %v", signingErr)
	}
	// SELECTION AND ITS RECORD ARE ONE DECISION for a new session: made
	// separately, a burst of concurrent spawns all ranked the fleet before any
	// of them was recorded, and all chose the same agent.
	placing := orchestration.SpawnPlacementFromContext(ctx)
	reg, constraint, refusals := p.chooseDaemon(allRegs, backend, hostAffinity, gpuRequired, signingTrait, image,
		orchestration.JobSlotHostsFromContext(ctx), placing)
	if reg == nil && len(refusals) > 0 {
		// EVERY CANDIDATE REFUSED ON HEALTH OR CAPACITY. That is the answer,
		// stashed so the spawn reports it instead of falling through to a
		// local backend no one measured.
		refused := &orchestration.FleetCapacityRefusedError{Backend: backend, Refusals: refusals}
		orchestration.StashResolveError(ctx, refused)
		p.logger.Warnf("remote resolver: %v tenant=%s", refused, tenantID)
		return nil, false, nil
	}
	if reg == nil {
		noMatchErr := buildNoMatchError(backend, hostAffinity, gpuRequired, constraint)
		// In hard mode (operator default OR per-request override) and when
		// the failure was specifically the host-affinity filter, stash the
		// typed error on the context so the public-API handler can surface
		// 400 no_matching_agent rather than the soft 404 fall-through.
		strict := orchestration.HostAffinityStrictFromContext(ctx) || p.hostAffinityCfg.IsHard()
		if strict && constraint == "host_affinity" {
			noMatchErr.Detail = "host " + hostAffinity + " is offline"
			orchestration.StashResolveError(ctx, noMatchErr)
		}
		p.logger.Warnf("remote resolver: %s tenant=%s strict=%v", noMatchErr.Error(), tenantID, strict)
		return nil, false, nil
	}
	// One binding attempt only: a binding lost to a concurrent change (trust,
	// another resolver's install) is not retried with this reg, which may no
	// longer qualify; it is superseded, so selection runs again from the
	// registry and the reservation below is released first.
	built, ok, superseded, retry := p.bindBackendOnce(ctx, reg, backend)
	if placing && !ok {
		// Nothing was placed after all; the reservation would only skew the
		// next ranking (and a selection run again reserves anew).
		p.forgetPlacement(reg.Host)
	}
	if superseded || retry {
		return nil, false, reg
	}
	return built, ok, nil
}

// chooseDaemon is pickDaemon made atomic with its record: under the placement
// lock it ranks the fleet and, when place is set, records the choice before
// any concurrent placement can rank. When place is set the choice must also
// pass fleet admission; the refusals it returns are why no agent was chosen.
func (p *remoteBackendPool) chooseDaemon(
	regs []*orchestration.FleetNode,
	backend, hostAffinity string,
	gpuRequired bool,
	signingTrait string,
	image string,
	slots orchestration.JobSlotHosts,
	place bool,
) (*orchestration.FleetNode, string, []orchestration.FleetNodeRefusal) {
	p.placeMu.Lock()
	defer p.placeMu.Unlock()
	reg, constraint, refusals := p.pickDaemonLocked(regs, backend, hostAffinity, gpuRequired, signingTrait, image, slots, place)
	if reg != nil && place {
		p.notePlacementLocked(reg.Host)
	}
	return reg, constraint, refusals
}

// pickDaemon chooses, among every daemon-kind or embedded agent that
// satisfies the spawn's constraints, the least-loaded one. It returns the
// chosen registration and an empty constraint name on success. On failure it
// returns (nil, <constraint>) where constraint names the first filter that
// eliminated all candidates, helping callers build actionable error messages.
//
// Constraint evaluation order mirrors the priority operators expect:
//  1. backend — the agent must serve the named backend
//  2. host_affinity — Name, Host exact match, or Host prefix match
//  3. gpu — Capabilities must contain "gpu"
//  4. signing_agent — for a spawn that mounts this daemon's signing socket,
//     the agent is embedded, advertises this daemon's signing-agent trait, or
//     advertises the signing relay (go-quicbaas#1013)
//  5. image — a spawn that names a container image goes only to an agent
//     that has reported having it (or has never reported its images)
//  6. capacity — an unpinned spawn skips an agent already at its advertised
//     MaxConcurrentJobs; a spawn being placed must also pass fleet admission
//     (see leastLoaded)
//
// THE FIRST ELIGIBLE AGENT IS NOT THE ANSWER. It was, and every spawn landed on
// whichever agent the registry listed first while the rest of the fleet sat
// registered, online and idle. See leastLoaded for the ranking.
func (p *remoteBackendPool) pickDaemon(
	regs []*orchestration.FleetNode,
	backend, hostAffinity string,
	gpuRequired bool,
	signingTrait string,
) (reg *orchestration.FleetNode, failedConstraint string) {
	reg, failedConstraint, _ = p.chooseDaemon(regs, backend, hostAffinity, gpuRequired, signingTrait, "", nil, false)
	return reg, failedConstraint
}

// pickDaemonLocked is pickDaemon, applying fleet admission when admit is set;
// the caller holds placeMu.
func (p *remoteBackendPool) pickDaemonLocked(
	regs []*orchestration.FleetNode,
	backend, hostAffinity string,
	gpuRequired bool,
	signingTrait string,
	image string,
	slots orchestration.JobSlotHosts,
	admit bool,
) (reg *orchestration.FleetNode, failedConstraint string, refusals []orchestration.FleetNodeRefusal) {
	passedBackend := false
	passedAffinity := false
	passedGPU := false
	passedSigning := false
	eligible := make([]*orchestration.FleetNode, 0, len(regs))

	for _, r := range regs {
		if r == nil {
			continue
		}
		kind := r.EffectiveKind()
		if kind != orchestration.FleetNodeKindDaemon && kind != orchestration.FleetNodeKindEmbedded {
			continue
		}
		if !orchestration.FleetNodeServesBackend(r, backend) {
			continue
		}
		passedBackend = true

		if hostAffinity != "" && r.Name != hostAffinity && r.Host != hostAffinity && !strings.HasPrefix(r.Host, hostAffinity+":") {
			continue
		}
		passedAffinity = true

		if gpuRequired && !capabilityContains(r.Capabilities, "gpu") {
			continue
		}
		passedGPU = true

		if signingTrait != "" && !canServeSigningSocket(r, signingTrait) {
			continue
		}
		passedSigning = true

		// THE IMAGE IS ON THE HOST, OR THE SPAWN FAILS THERE. Worker images
		// are loaded onto hosts rather than pulled, so an agent without the
		// spawn's image fails it at image pull (measured 2026-09-23: every
		// review placed on a fleet node without the reviewer image failed).
		if !orchestration.FleetNodeHasImage(r, image) {
			continue
		}
		eligible = append(eligible, r)
	}

	if len(eligible) == 0 {
		// Identify the earliest constraint that blocked all candidates.
		switch {
		case !passedBackend:
			return nil, "backend", nil
		case hostAffinity != "" && !passedAffinity:
			return nil, "host_affinity", nil
		case gpuRequired && !passedGPU:
			return nil, "gpu", nil
		case signingTrait != "" && !passedSigning:
			return nil, "signing_agent", nil
		default:
			return nil, "image", nil
		}
	}
	chosen, refusals := p.leastLoaded(eligible, hostAffinity != "", slots, admit)
	if chosen == nil {
		return nil, "capacity", refusals
	}
	return chosen, "", nil
}

// canServeSigningSocket reports whether a spawn that mounts this daemon's
// signing socket can run on r. An EMBEDDED agent runs inside this daemon, so
// the socket is local to it by construction (its mount policy admits the
// sockets root); a daemon-kind agent either proves it reaches the root — this
// daemon's signing-agent trait — or serves the socket from a relay over its
// FleetRuntime link.
func canServeSigningSocket(r *orchestration.FleetNode, signingTrait string) bool {
	return r.EffectiveKind() == orchestration.FleetNodeKindEmbedded ||
		capabilityContains(r.Capabilities, signingTrait) ||
		capabilityContains(r.Capabilities, fleetregistry.FleetNodeTraitSigningRelay)
}

// recentPlacementWindow is how long a placement counts as recent when two
// agents are otherwise equally loaded. A burst of spawns is placed before any
// of them has a live session record to count, and without this tie-break the
// whole burst would go to the one agent the name order favours.
const recentPlacementWindow = 10 * time.Minute

// leastLoaded returns the eligible agent with the lowest load relative to its
// capacity, or nil when every one is full.
//
// THE RANKING, in order:
//  1. live jobs on the agent (orchestration.FleetLoadReporter) over its
//     advertised MaxConcurrentJobs — compared as cross products, so no
//     division and no floating point; an agent reporting no capacity is
//     ranked as a capacity of one and is never skipped as full;
//  2. fewest placements within recentPlacementWindow;
//  3. name, then host, so the choice is deterministic.
//
// A PINNED SELECTION IS NEVER SKIPPED FOR CAPACITY. Without admit the caller
// routes an existing session's operation to the host that holds it; that
// session's slot was counted when it was placed.
//
// A SPAWN BEING PLACED (admit) MUST PASS FLEET ADMISSION
// (orchestration.FleetAdmission): health, declared width, and measured room
// after the spawns placed since the agent's sample. Only on a host in slots,
// where the spawn's job already has a live session, does it pass on health
// alone; it shares that job's slot, but an unhealthy, unmeasured or stale
// agent takes nothing. An affinity is not a slot: a new job aimed at a full
// agent is refused like any other. The refusals are returned when no agent
// passed.
//
// The caller holds placeMu.
func (p *remoteBackendPool) leastLoaded(
	eligible []*orchestration.FleetNode,
	pinned bool,
	slots orchestration.JobSlotHosts,
	admit bool,
) (*orchestration.FleetNode, []orchestration.FleetNodeRefusal) {
	load := map[string]int{}
	if p.liveLoad != nil {
		load = p.liveLoad()
	}
	recent := p.recentPlacementsLocked()

	var admission *orchestration.FleetAdmission
	if admit {
		built, err := p.admissionLocked()
		if err != nil {
			p.logger.Errorf("remote resolver: fleet admission unavailable, refusing placement: %v", err)
			return nil, unavailableAdmissionRefusals(eligible, err)
		}
		admission = built
		p.recalibrateLocked(admission, eligible, load)
	}

	var best *orchestration.FleetNode
	var refusals []orchestration.FleetNodeRefusal
	for _, r := range eligible {
		if admission != nil {
			if refusal := p.admitLocked(admission, r, load[r.Host], slots.Holds(r.Host)); refusal != nil {
				p.logger.Debugf("remote resolver: skipping agent: %s", refusal)
				refusals = append(refusals, *refusal)
				continue
			}
		} else if !pinned && r.MaxConcurrentJobs > 0 && load[r.Host] >= r.MaxConcurrentJobs {
			p.logger.Debugf("remote resolver: skipping agent %s (%s): at capacity %d/%d",
				r.ID, r.Host, load[r.Host], r.MaxConcurrentJobs)
			continue
		}
		if best == nil || lessLoaded(r, best, load, recent) {
			best = r
		}
	}
	if best != nil {
		return best, nil
	}
	return nil, refusals
}

// fleetRecalibrationMinimumJobs is the fewest live jobs placement measures the
// job profile from. Fewer leaves the profile as it was: one job's share of a
// host is mostly the host's own baseline.
const fleetRecalibrationMinimumJobs = 4

// admissionLocked returns the fleet admission placement applies, building it
// on first use with staleAfter as its stale bound. The caller holds placeMu.
func (p *remoteBackendPool) admissionLocked() (*orchestration.FleetAdmission, error) {
	if p.admission != nil {
		return p.admission, nil
	}
	admission, err := orchestration.NewDefaultFleetAdmission(p.staleAfter)
	if err != nil {
		return nil, err
	}
	p.admission = admission
	return admission, nil
}

// recalibrateLocked measures the job profile from the agents being ranked and
// the jobs live on them, passing the spawns placed on each since its sample so
// a sample is never divided by jobs it predates. A refused measurement keeps
// the profile it had. The caller holds placeMu.
func (p *remoteBackendPool) recalibrateLocked(admission *orchestration.FleetAdmission, nodes []*orchestration.FleetNode, live map[string]int) {
	loads := make(map[string]orchestration.FleetNodeLoad, len(nodes))
	for _, node := range nodes {
		if node == nil {
			continue
		}
		// A host registered by several nodes keeps the most placements any of
		// its samples missed, so no stale sample of it is measured.
		load := loads[node.Host]
		load.Live = live[node.Host]
		load.PlacedSinceSample = max(load.PlacedSinceSample, p.placedSinceSampleLocked(node))
		loads[node.Host] = load
	}
	adopted, err := admission.Recalibrate(nodes, loads, fleetRecalibrationMinimumJobs, p.clock())
	if err != nil {
		p.logger.Warnf("remote resolver: job profile not recalibrated: %v", err)
		return
	}
	if adopted {
		profile := admission.Profile()
		p.logger.Debugf("remote resolver: job profile recalibrated: %.2f cores, %d bytes over %d jobs",
			profile.CPUCores, profile.MemoryBytes, profile.SampleSize)
	}
}

// admitLocked applies fleet admission to one agent. A spawn whose job already
// holds a slot on the agent is judged on health alone. The caller holds
// placeMu.
func (p *remoteBackendPool) admitLocked(
	admission *orchestration.FleetAdmission,
	node *orchestration.FleetNode,
	live int,
	holdsSlot bool,
) *orchestration.FleetNodeRefusal {
	now := p.clock()
	if holdsSlot {
		return admission.AdmitContinuation(node, now)
	}
	return admission.Admit(node, orchestration.FleetNodeLoad{
		Live:              live,
		PlacedSinceSample: p.placedSinceSampleLocked(node),
	}, now)
}

// placedSinceSampleLocked counts the spawns placed on node's host after its
// latest host sample was collected: work that sample cannot show. The caller
// holds placeMu.
func (p *remoteBackendPool) placedSinceSampleLocked(node *orchestration.FleetNode) int {
	if node == nil || node.HostMetrics == nil {
		return 0
	}
	placed := 0
	for _, at := range p.placements[node.Host] {
		if at.After(node.HostMetrics.CollectedAt) {
			placed++
		}
	}
	return placed
}

// unavailableAdmissionRefusals refuses every eligible agent when admission
// itself could not be built: placing unjudged would be failing open.
func unavailableAdmissionRefusals(eligible []*orchestration.FleetNode, err error) []orchestration.FleetNodeRefusal {
	refusals := make([]orchestration.FleetNodeRefusal, 0, len(eligible))
	for _, r := range eligible {
		refusals = append(refusals, orchestration.FleetNodeRefusal{
			NodeID: r.ID,
			Host:   r.Host,
			Reason: orchestration.FleetAdmissionUnhealthy,
			Detail: "fleet admission unavailable: " + err.Error(),
		})
	}
	return refusals
}

// measureEmbedded gives each embedded agent this host's current sample. The
// embedded agent is this process and heartbeats nothing, so its registration
// carries no sample of its own; without a sampler it stays unmeasured, which
// admission refuses.
func (p *remoteBackendPool) measureEmbedded(ctx context.Context, regs []*orchestration.FleetNode) []*orchestration.FleetNode {
	if p.embeddedMetrics == nil {
		return regs
	}
	measured := make([]*orchestration.FleetNode, len(regs))
	var sample *fleetregistry.HostMetrics
	for i, r := range regs {
		measured[i] = r
		if r == nil || r.EffectiveKind() != orchestration.FleetNodeKindEmbedded {
			continue
		}
		if sample == nil {
			sample = p.embeddedMetrics(ctx)
		}
		embedded := *r
		embedded.HostMetrics = sample
		embedded.LastSeen = p.clock().UnixNano()
		measured[i] = &embedded
	}
	return measured
}

// lessLoaded reports whether a ranks before b. See leastLoaded.
func lessLoaded(a, b *orchestration.FleetNode, load, recent map[string]int) bool {
	left := load[a.Host] * rankingCapacity(b)
	right := load[b.Host] * rankingCapacity(a)
	if left != right {
		return left < right
	}
	if recent[a.Host] != recent[b.Host] {
		return recent[a.Host] < recent[b.Host]
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.Host < b.Host
}

// rankingCapacity is the capacity an agent is ranked against: its advertised
// MaxConcurrentJobs, or one when it advertises none.
func rankingCapacity(r *orchestration.FleetNode) int {
	if r.MaxConcurrentJobs > 0 {
		return r.MaxConcurrentJobs
	}
	return 1
}

// notePlacementLocked records that a spawn was placed on host. The caller
// holds placeMu.
func (p *remoteBackendPool) notePlacementLocked(host string) {
	if p.placements == nil {
		p.placements = map[string][]time.Time{}
	}
	p.placements[host] = append(p.placements[host], p.clock())
}

// forgetPlacement drops the newest placement recorded on host: one reserved
// for a spawn that then went nowhere.
func (p *remoteBackendPool) forgetPlacement(host string) {
	p.placeMu.Lock()
	defer p.placeMu.Unlock()
	times := p.placements[host]
	switch len(times) {
	case 0:
	case 1:
		delete(p.placements, host)
	default:
		p.placements[host] = times[:len(times)-1]
	}
}

// recentPlacementsLocked counts, per host, the placements within
// recentPlacementWindow, dropping the older ones as it goes. The caller holds
// placeMu.
func (p *remoteBackendPool) recentPlacementsLocked() map[string]int {
	cutoff := p.clock().Add(-recentPlacementWindow)
	counts := make(map[string]int, len(p.placements))
	for host, times := range p.placements {
		kept := times[:0]
		for _, at := range times {
			if at.After(cutoff) {
				kept = append(kept, at)
			}
		}
		if len(kept) == 0 {
			delete(p.placements, host)
			continue
		}
		p.placements[host] = kept
		counts[host] = len(kept)
	}
	return counts
}

// clock is the pool's notion of now.
func (p *remoteBackendPool) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// liveRegistrations drops every registration that is not a daemon that will
// take work — above all one whose last heartbeat is older than the bound.
//
// A CRASHED DAEMON CANNOT MARK ITSELF OFFLINE, so its record keeps saying
// "running" until something decides otherwise, and nothing else did: the
// dispatcher routed the remote fleet node's reviews to a daemon that had been dead for hours,
// and every one failed on a refused connection. The same predicate the fleet's
// capacity sum uses decides it here (orchestration.FleetNodeAlive).
func (p *remoteBackendPool) liveRegistrations(regs []*orchestration.FleetNode) []*orchestration.FleetNode {
	staleAfter := p.staleAfter
	if staleAfter <= 0 {
		staleAfter = orchestration.DefaultFleetHeartbeatTimeout
	}
	now := p.clock()
	live := make([]*orchestration.FleetNode, 0, len(regs))
	for _, r := range regs {
		// An embedded agent is this process: it is alive exactly when the
		// resolver asking is, and it heartbeats nothing to prove it.
		if r != nil && r.EffectiveKind() == orchestration.FleetNodeKindEmbedded {
			live = append(live, r)
			continue
		}
		if orchestration.FleetNodeAlive(r, now, staleAfter) {
			live = append(live, r)
			continue
		}
		if r != nil {
			p.logger.Debugf("remote resolver: skipping agent %s (%s): no heartbeat within %s",
				r.ID, r.Host, staleAfter)
		}
	}
	return live
}

// requiredSigningTrait is the trait a spawn resolved under ctx requires of an
// agent: this daemon's signing-agent trait when the spawn mounts the signing
// socket, "" when it does not. A signing spawn on a daemon whose sockets root
// carries no identifier yet can be placed on no agent, and gets a trait no
// agent holds rather than none at all.
func (p *remoteBackendPool) requiredSigningTrait(ctx context.Context) (string, error) {
	if !orchestration.SigningAgentRequiredFromContext(ctx) {
		return "", nil
	}
	if p.signingRoot == "" {
		return unreachableSigningTrait, nil
	}
	id, err := orchestration.ReadSigningRootID(p.signingRoot)
	if err != nil {
		return unreachableSigningTrait, err
	}
	return fleetregistry.SigningAgentTrait(id), nil
}

// localSigningTrait is this daemon's signing-agent trait, or "" when its
// sockets root carries no identifier: what a remote backend compares an
// agent's capabilities against to decide between a direct mount and a relay.
func (p *remoteBackendPool) localSigningTrait() string {
	if p.signingRoot == "" {
		return ""
	}
	id, err := orchestration.ReadSigningRootID(p.signingRoot)
	if err != nil {
		return ""
	}
	return fleetregistry.SigningAgentTrait(id)
}

// unreachableSigningTrait is a trait no agent can advertise — its identifier
// is not the shape DiscoverSigningRootIDs reports — so a signing spawn this
// daemon cannot identify is placed on no agent.
const unreachableSigningTrait = fleetregistry.FleetNodeTraitSigningAgentPrefix + "unidentified"

// buildNoMatchError constructs a NoMatchingFleetNodeError that names the
// unsatisfied constraint and all active filters for clear operator messaging.
func buildNoMatchError(backend, hostAffinity string, gpuRequired bool, constraint string) *orchestration.NoMatchingFleetNodeError {
	detail := "no online agents serve backend=" + backend
	if hostAffinity != "" {
		detail += " and host_affinity=" + hostAffinity
	}
	if gpuRequired {
		detail += " and have capability=gpu"
	}
	switch constraint {
	case "signing_agent":
		detail += " and can mount or relay this daemon's signing socket"
	case "image":
		detail += " and has the spawn's container image loaded"
	case "capacity":
		detail += " and have a free job slot"
	}
	return &orchestration.NoMatchingFleetNodeError{
		Constraint: constraint,
		Detail:     detail,
	}
}

// capabilityContains reports whether the capabilities slice advertises the
// named trait. The backend axis is answered by
// orchestration.FleetNodeServesBackend; this is the trait axis — "gpu" — which a
// registration carries beside its backends rather than as one of them.
func capabilityContains(caps []string, backend string) bool {
	for _, c := range caps {
		if c == backend {
			return true
		}
	}
	return false
}

// backendFor returns a cached *RemoteACPBackend for the (daemon, backend)
// pair, or constructs one on first use.
//
// BOTH HALVES OF THE KEY ARE LOAD-BEARING. The host is the dialable target;
// the backend is the name the instance stamps on every RPC. Keying on the host
// alone handed a request for "codex" the instance built for "claude", which
// then asked the daemon for claude — a working session running the wrong model
// family, with the session record still saying codex (go-quicbaas#937).
//
// A registration that does not serve the requested backend is refused rather
// than served by its primary: NewRemoteACPBackend returns a typed
// NoMatchingFleetNodeError, which is stashed on the context so the public API
// surfaces the refusal instead of silently falling through to a local backend.
func (p *remoteBackendPool) backendFor(
	ctx context.Context,
	reg *orchestration.FleetNode,
	backend string,
) (orchestration.AgentBackend, bool) {
	built, ok, superseded := p.bindBackend(ctx, reg, backend)
	if superseded {
		p.logger.Warnf("remote resolver: registration superseded while binding: host=%s backend=%s", reg.Host, backend)
		orchestration.StashResolveError(ctx, &orchestration.RemoteNodeUnusableError{
			NodeID: reg.ID, Host: reg.Host, Backend: backend, Cause: errRemoteBindingChanged,
		})
		return nil, false
	}
	return built, ok
}

// bindBackend returns the backend of reg's node for backend, building and
// publishing one when none is cached for reg's binding. superseded reports
// that reg is no longer the node's current registration (another binding was
// installed, or the record changed or went away): nothing was evicted or
// published for it, and the caller resolves the call again from the registry,
// with the constraints that selected reg, rather than dispatching to the
// snapshot or to a record that was never checked against them.
//
// A snapshot is checked against the registry (registrationCurrent) before it
// may displace a cached entry or publish a build, and storeBackend publishes
// only over the very entry this lookup observed: a resolver that read an
// older registration, however it is delayed, cannot evict or replace the
// backend of a newer one.
func (p *remoteBackendPool) bindBackend(
	ctx context.Context,
	reg *orchestration.FleetNode,
	backend string,
) (built orchestration.AgentBackend, ok bool, superseded bool) {
	for attempt := 0; attempt < remoteBackendBindAttempts; attempt++ {
		built, ok, superseded, retry := p.bindBackendOnce(ctx, reg, backend)
		if !retry {
			return built, ok, superseded
		}
	}
	p.logger.Warnf("remote resolver: binding kept changing: host=%s backend=%s", reg.Host, backend)
	orchestration.StashResolveError(ctx, &orchestration.RemoteNodeUnusableError{
		NodeID: reg.ID, Host: reg.Host, Backend: backend, Cause: errRemoteBindingChanged,
	})
	return nil, false, false
}

// bindBackendOnce is one attempt of bindBackend; retry reports that the build
// lost to a change of binding (another resolver's entry, or the trust) and is
// made again after reg is checked against the registry once more.
func (p *remoteBackendPool) bindBackendOnce(
	ctx context.Context,
	reg *orchestration.FleetNode,
	backend string,
) (built orchestration.AgentBackend, ok bool, superseded bool, retry bool) {
	cached, binding, observed, hit := p.cachedBackend(reg, backend)
	if hit {
		return cached, true, false, false
	}
	current, err := p.registrationCurrent(ctx, reg, binding)
	if err != nil {
		p.logger.Warnf("remote resolver: re-reading registration failed: host=%s backend=%s err=%v",
			reg.Host, backend, err)
		orchestration.StashResolveError(ctx, &orchestration.RemoteNodeUnusableError{
			NodeID: reg.ID, Host: reg.Host, Backend: backend, Cause: err,
		})
		return nil, false, false, false
	}
	if !current {
		return nil, false, true, false
	}
	instance, err := p.buildBackend(reg, backend)
	if err != nil {
		// The registry has confirmed reg, so an observed entry filed under
		// another identity is obsolete: it stops taking new operations even
		// though its replacement could not be built.
		p.retireObsolete(reg, observed)
		p.logger.Warnf("remote resolver: build RemoteACPBackend failed: host=%s backend=%s err=%v",
			reg.Host, backend, err)
		// A refusal the caller can act on travels as it is. Any other
		// failure towards the node the spawn was placed on (its link TLS,
		// its credential, the construction) ends the spawn: it never falls
		// through to a local backend.
		var noMatch *orchestration.NoMatchingFleetNodeError
		if errors.As(err, &noMatch) {
			orchestration.StashResolveError(ctx, noMatch)
		} else {
			orchestration.StashResolveError(ctx, &orchestration.RemoteNodeUnusableError{
				NodeID: reg.ID, Host: reg.Host, Backend: backend, Cause: err,
			})
		}
		return nil, false, false, false
	}
	// PUBLICATION IS CHECKED AGAINST THE REGISTRY AGAIN: a re-enrolment, a
	// disable or a removal committed while instance was being built leaves
	// the cache untouched, so only the registry shows that reg is no longer
	// the node's current registration. Both sides are bound under the trust
	// generation of now: a trust change alone is storeBackend's to refuse.
	current, err = p.registrationCurrent(ctx, reg, p.backendBinding(reg))
	if err != nil || !current {
		p.mu.Lock()
		delete(p.links, instance)
		p.mu.Unlock()
		_ = instance.CloseAll()
		if err != nil {
			p.logger.Warnf("remote resolver: re-reading registration failed: host=%s backend=%s err=%v",
				reg.Host, backend, err)
			orchestration.StashResolveError(ctx, &orchestration.RemoteNodeUnusableError{
				NodeID: reg.ID, Host: reg.Host, Backend: backend, Cause: err,
			})
			return nil, false, false, false
		}
		return nil, false, true, false
	}
	stored, ok := p.storeBackend(reg, backend, binding, observed, instance)
	if !ok {
		// Another binding was installed for this host while instance was
		// being made, or the trust changed: check reg and build again.
		_ = instance.CloseAll()
		return nil, false, false, true
	}
	p.logger.Infof("remote resolver: routed backend=%q tenant=%s → daemon=%s host=%s primary=%q",
		backend, reg.TenantID, reg.Name, reg.Host, reg.Backend)
	return stored, true, false, false
}

// registrationCurrent reports whether reg is still its node's registration as
// the registry holds it now: same host, same binding. With no registry wired
// the snapshot is the only record there is.
func (p *remoteBackendPool) registrationCurrent(ctx context.Context, reg *orchestration.FleetNode, binding string) (bool, error) {
	if p.registry == nil {
		return true, nil
	}
	current, err := p.registry.GetFleetNode(ctx, reg.TenantID, reg.ID)
	if err != nil {
		// The fleet registry reports a missing node as FleetNodeNotFoundError
		// (ErrFleetNodeNotFound); a node removed since selection is
		// superseded, not a registry failure.
		if errors.Is(err, orchestration.ErrFleetNodeNotFound) || dberrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if current == nil || current.Host != reg.Host || !dispatchableStatus(current.Status) {
		return false, nil
	}
	return p.backendBinding(current) == binding, nil
}

// dispatchableStatus reports whether a node in status may be sent a call: the
// statuses resolveOnce selects from. A node disabled (or gone offline or in
// error) since selection no longer qualifies, whatever its key.
func dispatchableStatus(status orchestration.FleetNodeStatus) bool {
	switch status {
	case orchestration.FleetNodeStatusRunning, orchestration.FleetNodeStatusIdle, orchestration.FleetNodeStatusRegistered:
		return true
	default:
		return false
	}
}

// retireObsolete drops and retires observed when it is still the host's entry
// and is filed under an identity other than reg's, which the registry has
// confirmed: operations already admitted drain, new ones are refused and
// resolve again. A change of trust alone is not enough: a backend whose link
// is still verified keeps working (revalidateLinks decides that).
func (p *remoteBackendPool) retireObsolete(reg *orchestration.FleetNode, observed *pooledDaemon) {
	if observed == nil {
		return
	}
	p.mu.Lock()
	if p.entries[reg.Host] != observed || observed.identity == nodeIdentity(reg) {
		p.mu.Unlock()
		return
	}
	// The retired backends keep their link records, so a later withdrawal of
	// their CA still closes them (revalidateLinks).
	p.forgetBackends(observed)
	delete(p.entries, reg.Host)
	p.mu.Unlock()
	retireBackends(observed)
}

// remoteBackendBindAttempts bounds how often backendFor rebuilds a backend
// because the node's binding changed while it was being built.
const remoteBackendBindAttempts = 3

// errRemoteBindingChanged is the cause recorded when a node's binding kept
// changing while its backend was being built.
var errRemoteBindingChanged = errors.New("the node's binding changed while its backend was being built")

// buildBackend constructs the *RemoteACPBackend for the (daemon, backend)
// pair.
func (p *remoteBackendPool) buildBackend(
	reg *orchestration.FleetNode,
	backend string,
) (*orchestration.RemoteACPBackend, error) {
	// For embedded agents, use the in-memory listener so RPCs stay
	// in-process. The listener is keyed by Host, which is the logical agent
	// name set at registration time (e.g. the hostname or host-affinity tag) —
	// the backend axis of the cache key above does not reach this lookup, so
	// an embedded daemon serving several backends resolves the same listener
	// for each.
	var inProcess *bufconn.Listener
	isEmbedded := false
	if p.embeddedDialers != nil {
		if lis, ok := p.embeddedDialers.Lookup(reg.Host); ok && lis != nil {
			inProcess = lis
			isEmbedded = true
		}
	}

	// Embedded agents run in-process with a synthetic identity set on their
	// GRPCSpawnServer (see embedded_fleet_node.go buildEmbeddedFleetNodeIdentity),
	// so their bufconn link has no TLS; only remote daemon backends dial with
	// the node link's mutual TLS.
	var linkTLS *tls.Config
	var link *nodeLinkRecord
	if !isEmbedded && p.nodeLinkTLS != nil {
		link = &nodeLinkRecord{}
		linkTLS = p.recordingLinkTLS(p.nodeLinkTLS(), reg, link)
	}
	// Only a TLS node link reads the roots at each handshake.
	var rootsNow func() *x509.CertPool
	if linkTLS != nil {
		rootsNow = p.nodeLinkRoots
	}

	built, err := orchestration.NewRemoteACPBackend(orchestration.RemoteACPBackendDeps{
		Registration:    reg,
		Backend:         backend,
		ClientTLSConfig: linkTLS,
		ClientRootCAs:   rootsNow,
		Logger:          p.logger,
		Auditor:         p.auditor,
		SigningTrait:    p.localSigningTrait,
		SigningAudit:    p.signingAudit,

		InProcessListener: inProcess,
	})
	if err != nil {
		return nil, err
	}
	if link != nil && linkTLS != nil {
		p.mu.Lock()
		if p.links == nil {
			p.links = map[*orchestration.RemoteACPBackend]*nodeLinkRecord{}
		}
		p.links[built] = link
		p.mu.Unlock()
	}
	return built, nil
}

// recordingLinkTLS returns cfg with a check, after any check cfg already
// runs, that the node's chain verified under a CA the pool trusts now
// (trustsCA), not only under the roots cfg captured when the backend was
// built: a handshake verified only under a CA that has since left the trust
// is refused. When the node's certificate also names the identity and key
// reg records, the CA is written to link. Nil stays nil.
func (p *remoteBackendPool) recordingLinkTLS(cfg *tls.Config, reg *orchestration.FleetNode, link *nodeLinkRecord) *tls.Config {
	if cfg == nil {
		return nil
	}
	host := reg.Host
	principal := strings.TrimSpace(orchestration.FleetNodePrincipal(reg))
	key := ""
	if reg.Metadata != nil {
		key = strings.TrimSpace(reg.Metadata[orchestration.FleetNodePrincipalKeyMetadataKey])
	}
	out := cfg.Clone()
	prev := out.VerifyConnection
	out.VerifyConnection = func(cs tls.ConnectionState) error {
		if prev != nil {
			if err := prev(cs); err != nil {
				return err
			}
		}
		p.linkMu.Lock()
		defer p.linkMu.Unlock()
		chain, err := p.currentlyTrustedChain(host, cs.VerifiedChains)
		if err != nil {
			return err
		}
		if link != nil && nodeLinkLeafIsRegistered(chain[0], principal, key) {
			link.set(chain[len(chain)-1].Raw)
		}
		return nil
	}
	return out
}

// nodeLinkRootWithdrawnError refuses a node-link handshake whose chain
// verified only under CAs the control plane no longer trusts.
type nodeLinkRootWithdrawnError struct {
	host string
}

func (e *nodeLinkRootWithdrawnError) Error() string {
	return fmt.Sprintf("node link to %s: the node's certificate does not verify under a CA the control plane trusts now", e.host)
}

// currentlyTrustedChain returns the first verified chain whose root the pool
// trusts now (trustsCA). No verified chain, or none under a trusted root, is
// a *nodeLinkRootWithdrawnError. With no trustsCA the trust never changes,
// and the first chain is returned.
func (p *remoteBackendPool) currentlyTrustedChain(host string, chains [][]*x509.Certificate) ([]*x509.Certificate, error) {
	for _, chain := range chains {
		if len(chain) == 0 {
			continue
		}
		if p.trustsCA == nil || p.trustsCA(chain[len(chain)-1].Raw) {
			return chain, nil
		}
	}
	return nil, &nodeLinkRootWithdrawnError{host: host}
}

// nodeLinkLeafIsRegistered reports whether leaf names principal and holds
// the key key (an SPKI thumbprint), the identity and key the registration
// records and orchestration's own check pins. A registration that records
// no principal pins neither.
func nodeLinkLeafIsRegistered(leaf *x509.Certificate, principal, key string) bool {
	if principal == "" {
		return true
	}
	if leaf == nil || key == "" || leaf.VerifyHostname(principal) != nil || !nodeLinkLeafNamesIdentity(leaf, principal) {
		return false
	}
	return qrdbsdk.ComputeSPKIThumbprint(leaf) == key
}

// nodeLinkLeafNamesIdentity reports whether leaf names identity exactly, as
// orchestration's node-identity check requires on top of VerifyHostname: as
// its common name, a DNS name (case-insensitively), an IP address or a URI.
// A name VerifyHostname accepts only through a wildcard does not count, so
// the CA of a handshake that check refuses is never recorded.
func nodeLinkLeafNamesIdentity(leaf *x509.Certificate, identity string) bool {
	if leaf.Subject.CommonName == identity {
		return true
	}
	for _, name := range leaf.DNSNames {
		if strings.EqualFold(name, identity) {
			return true
		}
	}
	if ip := net.ParseIP(identity); ip != nil {
		for _, addr := range leaf.IPAddresses {
			if addr.Equal(ip) {
				return true
			}
		}
	}
	for _, uri := range leaf.URIs {
		if uri != nil && uri.String() == identity {
			return true
		}
	}
	return false
}

// nodeIdentity names the node a backend for reg is dialed against: the
// registration id and the principal and key it records (which the dial's
// TLS check pins).
func nodeIdentity(reg *orchestration.FleetNode) string {
	key := ""
	if reg.Metadata != nil {
		key = reg.Metadata[orchestration.FleetNodePrincipalKeyMetadataKey]
	}
	return strings.Join([]string{reg.ID, orchestration.FleetNodePrincipal(reg), key}, "\x00")
}

// backendBinding names what a backend for reg is dialed against: the node's
// identity (nodeIdentity) and the trust generation the node's chain
// verifies under. A re-enrolment that changes the key makes a new binding
// for every backend of the host; a change of trust makes a new binding too,
// and cachedBackend keeps only the backends whose own node link verified
// under a CA that is still trusted (retainVerifiedBackends). An embedded
// agent's binding carries no trust generation: only its registration binds
// it.
func (p *remoteBackendPool) backendBinding(reg *orchestration.FleetNode) string {
	trust := ""
	if p.embeddedHost(reg.Host) {
		// An embedded agent's in-process link has no TLS chain to
		// revalidate: a change of trust leaves its binding, and its live
		// connections, as they are. Its registration still binds it.
		trust = embeddedLinkTrust
	} else if p.trustGeneration != nil {
		trust = p.trustGeneration()
	}
	return nodeIdentity(reg) + "\x00" + trust
}

// embeddedLinkTrust is the trust part of an embedded agent's binding
// (backendBinding): constant, since its link is not verified under a CA.
const embeddedLinkTrust = "embedded"

// embeddedHost reports whether the pool dials host through an embedded
// (in-process) dialer, as buildBackend does.
func (p *remoteBackendPool) embeddedHost(host string) bool {
	if p.embeddedDialers == nil {
		return false
	}
	_, ok := p.embeddedDialers.Lookup(host)
	return ok
}

// revalidateLinks retires, at once, every node-link backend, pooled or
// detached (forgetBackends), whose
// link did not verify under a CA that is still trusted, and closes it: a
// change of the trusted CAs (Server.onNodeLinkTrustChange) calls it, so a
// long-running stream under a withdrawn CA is torn down without waiting for
// a later lookup of its host (cachedBackend). Embedded agents' backends are
// not CA-bound and are left alone.
func (p *remoteBackendPool) revalidateLinks() {
	if p.trustGeneration == nil {
		return
	}
	trust := p.trustGeneration()
	var evicted []*orchestration.RemoteACPBackend
	defer func() { p.closeEvicted(evicted) }()
	p.mu.Lock()
	defer p.mu.Unlock()
	for host, entry := range p.entries {
		if p.embeddedHost(host) {
			continue
		}
		binding := entry.identity + "\x00" + trust
		if entry.binding == binding {
			continue
		}
		evicted = append(evicted, p.retainVerifiedBackends(entry)...)
		entry.binding = binding
	}
	for b := range p.detached {
		if !p.stillVerified(b) {
			delete(p.detached, b)
			delete(p.links, b)
			evicted = append(evicted, b)
		}
	}
}

// stillVerified reports whether b's node link last verified under a CA the
// pool still trusts. A backend with no record, or whose handshake has not
// verified a CA yet, is not. Called with mu held; takes linkMu, so no
// handshake's check and record straddle the read.
func (p *remoteBackendPool) stillVerified(b *orchestration.RemoteACPBackend) bool {
	link := p.links[b]
	if link == nil || p.trustsCA == nil {
		return false
	}
	p.linkMu.Lock()
	defer p.linkMu.Unlock()
	ca := link.get()
	return ca != nil && p.trustsCA(ca)
}

// retainVerifiedBackends drops, from entry, every backend whose node link
// did not verify under a CA that is still trusted (stillVerified), and
// returns them for the caller to close (closeEvicted) once mu is released,
// so no session keeps a connection whose CA has left the trust. Called with
// mu held.
func (p *remoteBackendPool) retainVerifiedBackends(entry *pooledDaemon) []*orchestration.RemoteACPBackend {
	var evicted []*orchestration.RemoteACPBackend
	for name, b := range entry.backends {
		if !p.stillVerified(b) {
			delete(entry.backends, name)
			delete(p.links, b)
			evicted = append(evicted, b)
		}
	}
	return evicted
}

// closeEvicted closes the backends retainVerifiedBackends dropped: their
// connections are torn down and every later call on them fails. Called
// without mu held.
func (p *remoteBackendPool) closeEvicted(evicted []*orchestration.RemoteACPBackend) {
	for _, b := range evicted {
		if err := b.CloseAll(); err != nil && p.logger != nil {
			p.logger.Warnf("Closing a node-link backend whose CA left the trust: %v", err)
		}
	}
}

// forgetBackends moves the backends of an entry the pool drops, and retires
// rather than closes, to detached: their records stay, so a later withdrawal of their CA
// still closes them (revalidateLinks). Called with mu held.
func (p *remoteBackendPool) forgetBackends(entry *pooledDaemon) {
	for _, b := range entry.backends {
		if p.links[b] == nil {
			continue
		}
		if p.detached == nil {
			p.detached = map[*orchestration.RemoteACPBackend]struct{}{}
		}
		p.detached[b] = struct{}{}
	}
}

// cachedBackend returns the pooled instance for the (daemon, backend) pair,
// the binding reg is built against, and the entry the host's slot held at
// lookup. An entry under another binding (the daemon at this host was
// replaced, re-enrolled or is verified under other trust) is not served and
// not dropped here: which of the two registrations is current is decided
// against the registry (registrationCurrent), and the entry is replaced, with
// every backend cached for the host, only by storeBackend.
//
// An entry under the same node identity whose binding differs only by the
// trust is not a newer registration: it keeps, in place, only the backends
// whose own node link verified under a CA that is still trusted
// (retainVerifiedBackends), and takes the new binding.
//
// Replaced instances are retired, not closed: an operation that began before
// the replacement (a turn, an Infer stream, a signing relay) still uses its
// instance's conn, and closing the pool underneath it would fail it. A
// retired instance closes its pool when its last operation ends
// (RemoteACPBackend.Retire), so no conn pool outlives its use.
func (p *remoteBackendPool) cachedBackend(
	reg *orchestration.FleetNode,
	backend string,
) (*orchestration.RemoteACPBackend, string, *pooledDaemon, bool) {
	var evicted []*orchestration.RemoteACPBackend
	defer func() { p.closeEvicted(evicted) }()
	p.mu.Lock()
	defer p.mu.Unlock()
	binding := p.backendBinding(reg)
	entry, ok := p.entries[reg.Host]
	if !ok {
		return nil, binding, nil, false
	}
	if entry.binding != binding {
		if entry.identity != nodeIdentity(reg) {
			// Not evicted here: reg may be the older of the two
			// registrations. storeBackend replaces this entry only once reg
			// has been checked against the registry, and only if it is
			// still this entry.
			return nil, binding, entry, false
		}
		evicted = p.retainVerifiedBackends(entry)
		entry.binding = binding
	}
	cached, ok := entry.backends[backend]
	return cached, binding, entry, ok
}

// storeBackend records a freshly constructed instance, built for binding
// (the binding cachedBackend read), and returns the one the pool now holds. A
// concurrent caller that constructed the same pair first wins, so every
// caller for one (daemon, backend) shares a single conn pool.
//
// The binding is read again under the same lock as the pool entry: when it is
// no longer the node's binding, built was made for the old one and is neither
// stored nor returned (false).
//
// An entry under another binding is replaced (and its backends retired) only
// when it is still observed, the entry the lookup saw, which the caller has
// checked reg against the registry to displace. Any other entry was installed
// after the lookup by another resolver: it is kept, built is neither stored
// nor returned (false), and the caller resolves again, so an older
// registration snapshot never retires the backend of a newer one.
func (p *remoteBackendPool) storeBackend(
	reg *orchestration.FleetNode,
	backend string,
	binding string,
	observed *pooledDaemon,
	built *orchestration.RemoteACPBackend,
) (*orchestration.RemoteACPBackend, bool) {
	var evicted []*orchestration.RemoteACPBackend
	defer func() { p.closeEvicted(evicted) }()
	p.mu.Lock()
	if p.backendBinding(reg) != binding {
		delete(p.links, built)
		p.mu.Unlock()
		return nil, false
	}
	entry, ok := p.entries[reg.Host]
	if ok && entry.binding != binding && entry.identity == nodeIdentity(reg) {
		// Only the trust changed: the entry is this node's, not another
		// registration's, and keeps its still-verified backends in place.
		evicted = p.retainVerifiedBackends(entry)
		entry.binding = binding
	}
	if ok && entry.binding == binding {
		defer p.mu.Unlock()
		if existing, ok := entry.backends[backend]; ok {
			delete(p.links, built)
			return existing, true
		}
		entry.backends[backend] = built
		return built, true
	}
	if entry != observed {
		// The slot changed since the lookup: another resolver installed its
		// binding, which this build must not displace.
		delete(p.links, built)
		p.mu.Unlock()
		return nil, false
	}
	if entry != nil {
		// The replaced backends keep their records, so a later withdrawal
		// of their CA still closes them (revalidateLinks).
		p.forgetBackends(entry)
	}
	p.entries[reg.Host] = &pooledDaemon{
		binding:  binding,
		identity: nodeIdentity(reg),
		backends: map[string]*orchestration.RemoteACPBackend{backend: built},
	}
	p.mu.Unlock()
	retireBackends(entry)
	return built, true
}
