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

package orchestration

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// =============================================================================
// A fleet node restarted
// =============================================================================
//
// A node daemon that starts reads the session records it left on disk and
// reports each one whose process is gone. The report arrives on the event
// stream the node already keeps open (PushEvents) as a SessionEvent of kind
// KindSessionProcessGone. It is a message to the control plane and is never
// appended to the session's log: what lands there is its effect, the ending of
// a session that is not persistent.

// Values of PushEventAck that answer a KindSessionProcessGone event.
//
// A control plane that does not know the kind acknowledges the event as a
// duplicate, because the event carries no sequence number. The node therefore
// reads NodeRestartAckTaken and nothing else as "the report was taken".
const (
	// NodeRestartAckTaken is the ack detail of a report that took effect, now
	// or earlier.
	NodeRestartAckTaken = "node_restart_taken"

	// NodeRestartAckRetry is the ack status of a report the control plane
	// could not carry out yet; the node sends it again.
	NodeRestartAckRetry = "retry"
)

// NodeRestartPayload is the payload for KindSessionProcessGone.
type NodeRestartPayload struct {
	// RunID names the daemon run that made the report. A report taken twice
	// under one RunID has the effect of one.
	RunID string `json:"run_id"`
}

// NodeRestartReport states that a session's process did not survive a restart
// of the node that ran it.
type NodeRestartReport struct {
	// TenantID is the tenant the caller authenticated for.
	TenantID string

	// SessionID is the session whose process is gone.
	SessionID string

	// RunID names the daemon run that made the report.
	RunID string

	// NodePrincipal and NodeKey are the CommonName and the SPKI thumbprint of
	// the client certificate the caller presented. They come from the verified
	// connection, never from the message.
	NodePrincipal string
	NodeKey       string
}

// NodeRestartReporter is implemented by an agent service that takes a node's
// report of a session whose process is gone.
type NodeRestartReporter interface {
	TakeNodeRestartReport(ctx context.Context, report NodeRestartReport) error
}

var _ NodeRestartReporter = (*agentServiceImpl)(nil)

var (
	// ErrNodeRestartReportRefused indicates a report from a caller the session
	// is not bound to.
	ErrNodeRestartReportRefused = errors.New("agent: node restart report refused")

	// ErrSessionProcessGone indicates a session whose node no longer has its
	// process, which is what a restart of the node leaves behind.
	ErrSessionProcessGone = errors.New("agent: the session's process did not survive a node restart")
)

// NodeRestartReportRefusedError reports why a node's report was refused.
type NodeRestartReportRefusedError struct {
	SessionID string
	Reason    string
}

// Error implements the error interface.
func (e *NodeRestartReportRefusedError) Error() string {
	return ErrNodeRestartReportRefused.Error() + ": session " + e.SessionID + ": " + e.Reason
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *NodeRestartReportRefusedError) Unwrap() error { return ErrNodeRestartReportRefused }

// SessionProcessGoneError reports a turn sent to a node that no longer has the
// session's process. The control plane still holds the session: the node's
// report ends it or makes it resumable.
type SessionProcessGoneError struct {
	SessionID string
	Host      string
}

// Error implements the error interface.
func (e *SessionProcessGoneError) Error() string {
	return ErrSessionProcessGone.Error() + ": session " + e.SessionID + " on node " + e.Host +
		"; the session ends or becomes resumable when the node reports it"
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *SessionProcessGoneError) Unwrap() error { return ErrSessionProcessGone }

// The faults a SessionFaultEvidence names. A closed set: a reader treats any
// other value as no evidence.
const (
	// sessionFaultProcessMissing: the node holds no process for the session.
	sessionFaultProcessMissing = "session_process_missing"

	// sessionFaultReportRefused: the caller is not the node the session is
	// bound to, and will not be when it reports again.
	sessionFaultReportRefused = "node_restart_report_refused"
)

// SessionProcessMissingStatus is the answer of a node that holds no process
// for the session. The bare code is also the answer for a backend the node
// does not serve, so the reason travels as a status detail.
func SessionProcessMissingStatus(sessionID, message string) error {
	return sessionFaultStatus(codes.NotFound, sessionFaultProcessMissing, sessionID, message)
}

// NodeRestartReportRefusedStatus is the answer to a report that is refused for
// good. The detail tells it from a refusal of the whole event stream, which
// says nothing about one report.
func NodeRestartReportRefusedStatus(sessionID, message string) error {
	return sessionFaultStatus(codes.PermissionDenied, sessionFaultReportRefused, sessionID, message)
}

// IsNodeRestartReportRefused reports whether err is the control plane's final
// refusal of the report about sessionID.
func IsNodeRestartReportRefused(err error, sessionID string) bool {
	return hasSessionFault(err, codes.PermissionDenied, sessionFaultReportRefused, sessionID)
}

// sessionFaultStatus is a status with a SessionFaultEvidence.
func sessionFaultStatus(code codes.Code, fault, sessionID, message string) error {
	st := status.New(code, message)
	detailed, err := st.WithDetails(&proto.SessionFaultEvidence{Fault: fault, SessionId: sessionID})
	if err != nil {
		return st.Err()
	}
	return detailed.Err()
}

// hasSessionFault reports whether err is a status of this code that names this
// fault of this session.
func hasSessionFault(err error, code codes.Code, fault, sessionID string) bool {
	st, ok := status.FromError(err)
	if !ok || st.Code() != code {
		return false
	}
	for _, detail := range st.Details() {
		if evidence, is := detail.(*proto.SessionFaultEvidence); is &&
			evidence.GetFault() == fault && evidence.GetSessionId() == sessionID {
			return true
		}
	}
	return false
}

// nodeRestartEvidence is the detail recorded with a session that ends because
// its node restarted.
func nodeRestartEvidence(record *SessionRecord) string {
	return "the node the session ran on (" + record.HostAffinity + ") restarted, " +
		"and the session is not persistent, so its process did not survive"
}

// conclusionDetailKey is the context key of a conclusionDetail.
type conclusionDetailKey struct{}

// conclusionDetail is what a caller adds to the terminal event it writes. It
// names the reason it belongs to, so a retry that writes another caller's
// reason does not attach it.
type conclusionDetail struct {
	reason SessionConclusionReason
	detail string
}

// withConclusionDetail returns a context under which an ending written for
// reason carries detail on the session's log.
func withConclusionDetail(ctx context.Context, reason SessionConclusionReason, detail string) context.Context {
	return context.WithValue(ctx, conclusionDetailKey{}, conclusionDetail{reason: reason, detail: detail})
}

// conclusionDetailFor returns the detail ctx carries for reason, or "".
func conclusionDetailFor(ctx context.Context, reason SessionConclusionReason) string {
	carried, ok := ctx.Value(conclusionDetailKey{}).(conclusionDetail)
	if !ok || carried.reason != reason {
		return ""
	}
	return carried.detail
}

// TakeNodeRestartReport ends a session whose process a node restart took, or
// marks it resumable when it is persistent.
//
// Only the node the session is bound to may say so, and it is known by its
// certificate. A session that is unknown in the caller's tenant or already
// closed needs nothing, so its report is taken without effect. An error other
// than ErrNodeRestartReportRefused means the report was not carried out and
// may be sent again.
func (s *agentServiceImpl) TakeNodeRestartReport(ctx context.Context, report NodeRestartReport) error {
	if report.TenantID == "" || report.SessionID == "" || report.RunID == "" {
		return &NodeRestartReportRefusedError{
			SessionID: report.SessionID, Reason: "it must name a tenant, a session and a daemon run"}
	}
	if caller := TenantFromContext(ctx); caller != report.TenantID {
		return &NodeRestartReportRefusedError{
			SessionID: report.SessionID, Reason: "the caller is not of the session's tenant"}
	}

	// A resume of this session and a second copy of the report wait here, so
	// neither acts on a record the other is changing.
	unlock := s.resumeMu.lock(report.SessionID)
	defer unlock()

	record, err := s.store.GetSession(ctx, report.TenantID, report.SessionID)
	if errors.Is(err, ErrAgentStoreNotFound) {
		s.logger.Infof("orchestration: a node reported session %s lost to its restart; tenant %s has no such session",
			report.SessionID, report.TenantID)
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.authorizeNodeRestartReport(ctx, record, report); err != nil {
		return err
	}
	if record.Status == SessionStateClosed || record.NodeRestartRun == report.RunID {
		return nil
	}
	if record.Persistent {
		return s.markNodeSessionResumable(ctx, record, report.RunID)
	}

	// The node says the process is gone, so the ending owes it no Close call.
	if mem, ok := s.liveSessionRecord(record.SessionID); ok {
		mem.resumable.Store(true)
	}
	evidence := nodeRestartEvidence(record)
	finding := s.conclude(withConclusionDetail(ctx, ConcludedByNodeRestart, evidence),
		record, ConcludedByNodeRestart, evidence)
	if finding.Verdict == SessionReconcileFailed {
		return &AgentServiceError{Sentinel: ErrAgentServiceUnavailable, Message: finding.Evidence}
	}
	// Losing to a conclusion at work says nothing about how that one ends, and
	// a report taken is not sent again. So the closed record is what takes it.
	if finding.Verdict != SessionReconcileConcluded {
		current, readErr := s.store.GetSession(ctx, report.TenantID, report.SessionID)
		if errors.Is(readErr, ErrAgentStoreNotFound) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		if current.Status != SessionStateClosed {
			return &AgentServiceError{
				Sentinel: ErrAgentServiceUnavailable,
				Message:  "session " + report.SessionID + " is being concluded and its ending is not recorded yet",
			}
		}
		return nil
	}
	s.logger.Infof("orchestration: session %s concluded (%s): %s",
		record.SessionID, ConcludedByNodeRestart, evidence)
	return nil
}

// authorizeNodeRestartReport refuses a report from any caller but the node the
// record is bound to. The registry says which principal and key that node
// enrolled with; when several registrations answer to the binding, all of them
// must be the caller's. While none does, nothing is known about the caller and
// the report may be sent again.
func (s *agentServiceImpl) authorizeNodeRestartReport(
	ctx context.Context, record *SessionRecord, report NodeRestartReport) error {
	refuse := func(reason string) error {
		return &NodeRestartReportRefusedError{SessionID: record.SessionID, Reason: reason}
	}
	if record.BackendLocal {
		return refuse("the session does not run on a fleet node")
	}
	if report.NodePrincipal == "" || report.NodeKey == "" {
		return refuse("the caller presented no node certificate")
	}
	if s.fleetRegistry == nil {
		return refuse("no fleet registry is configured")
	}
	nodes, err := s.fleetRegistry.ListFleetNodes(
		fleetTenantContext(ctx, record.TenantID), record.TenantID, nil)
	if err != nil {
		return err
	}
	bound := false
	for _, node := range nodes {
		if !sessionPinnedToAgent(record, node) {
			continue
		}
		if FleetNodePrincipal(node) != report.NodePrincipal ||
			node.Metadata[FleetNodePrincipalKeyMetadataKey] != report.NodeKey {
			return refuse("the session is bound to another node")
		}
		bound = true
	}
	if !bound {
		// The report says nothing false: a node that is just up reports before
		// its registration is back.
		return &AgentServiceError{
			Sentinel: ErrAgentServiceUnavailable,
			Message:  "the node session " + record.SessionID + " is bound to is not registered",
		}
	}
	return nil
}

// markNodeSessionResumable records that a persistent session waits for its next
// prompt. A session whose resume already failed keeps its error, which is the
// only account of why it stopped, and one that was closed since the report was
// read stays closed.
func (s *agentServiceImpl) markNodeSessionResumable(ctx context.Context, record *SessionRecord, runID string) error {
	current, err := s.store.TransitionSession(ctx, record.TenantID, record.SessionID, func(r *SessionRecord) bool {
		if r.Status == SessionStateClosed || r.NodeRestartRun == runID {
			return false
		}
		if r.Status != SessionStateError {
			r.Status = SessionStateResumable
		}
		r.NodeRestartRun = runID
		r.NodeResumePending = true
		return true
	})
	if errors.Is(err, ErrAgentStoreNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if mem, ok := s.liveSessionRecord(record.SessionID); ok {
		mem.resumable.Store(current.AwaitsNodeResume())
	}
	if current.Status != SessionStateResumable {
		return nil
	}
	s.setSessionMetaStatus(ctx, record.TenantID, record.SessionID, SessionStateResumable)
	s.logger.Infof("orchestration: session %s is resumable: its node (%s) restarted",
		record.SessionID, record.HostAffinity)
	return nil
}

// sessionClosedError reports a session that was closed, on this cluster member
// or on another one.
func sessionClosedError(sessionID string) error {
	return &AgentServiceError{Sentinel: ErrSessionClosed, Message: "session " + sessionID + " was closed"}
}

// attachNodeSession gives a session on a fleet node a live entry on this
// cluster member when its node can be addressed from here, and reports whether
// it did. Without that entry nothing here could reach the process.
func (s *agentServiceImpl) attachNodeSession(ctx context.Context, record *SessionRecord) bool {
	if record.BackendLocal || record.HostAffinity == "" {
		return false
	}
	mem := liveEntryOf(record)
	if _, held := s.sessions.LoadOrStore(record.SessionID, mem); held {
		return true
	}
	if _, err := s.lookupBackendCtx(s.pinSessionBackend(ctx, record.SessionID), record.Backend, ""); err != nil {
		s.sessions.CompareAndDelete(record.SessionID, mem)
		return false
	}
	return true
}

// refreshNodeSessionTeardown brings what a teardown reads from the live entry
// of a persistent session on a fleet node into line with its durable record:
// whether there is a process to end, and every grant to withdraw. Another cluster member may have resumed the session since this one
// last looked at it.
func (s *agentServiceImpl) refreshNodeSessionTeardown(
	ctx context.Context, mem *sessionRecord, storageTenant, sessionID string) error {
	if mem.BackendLocal || !mem.Persistent || s.store == nil {
		return nil
	}
	record, err := s.store.GetSession(ctx, storageTenant, sessionID)
	if errors.Is(err, ErrAgentStoreNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	mem.resumable.Store(record.AwaitsNodeResume())
	for _, leaseID := range record.CredentialLeaseIDs {
		mem.AddCredentialLease(leaseID)
	}
	return nil
}

// endResumedUnderClose ends the process of a session that was resumed between
// the teardown, which found none, and the write that closed the record. A
// resume that commits after that write finds the closed record and ends its
// own process (resumeSession).
func (s *agentServiceImpl) endResumedUnderClose(
	ctx context.Context, mem *sessionRecord, storageTenant, sessionID string, backend AgentBackend) error {
	if mem.BackendLocal || !mem.Persistent || s.store == nil {
		return nil
	}
	record, err := s.store.GetSession(ctx, storageTenant, sessionID)
	if errors.Is(err, ErrAgentStoreNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.NodeResumePending {
		return nil
	}
	return s.concludeBackend(ctx, mem, storageTenant, sessionID, backend)
}

// nodeSessionCheckTimeout bounds how long the caller of a prompt waits for the
// session's node to say whether it can run the turn.
const nodeSessionCheckTimeout = 5 * time.Second

// admitNodeTurn refuses a turn on a fleet node that a restart of the node has
// made impossible, while its caller still waits for an answer: the session was
// closed, its node lost the process and has not reported it, or the node
// cannot resume it. Nothing is written to the session's log for such a turn.
//
// A node that gives no answer refuses nothing. The turn is accepted, and its
// own error says what is wrong with the node.
func (s *agentServiceImpl) admitNodeTurn(ctx context.Context, plan *promptTurnPlan) error {
	sessionID := plan.request.SessionID
	mem, held := s.liveSessionRecord(sessionID)
	remote, isRemote := plan.backend.(*RemoteACPBackend)
	if !held || mem.BackendLocal || !isRemote {
		return nil
	}
	record, err := s.store.GetSession(ctx, mem.TenantID, sessionID)
	if err != nil {
		s.logger.Warnf("orchestration: session %s: its record could not be read before a turn: %v", sessionID, err)
		return nil
	}
	if record.Status == SessionStateClosed {
		return sessionClosedError(sessionID)
	}

	// The mode a resume would run under. One the policies refuse is the
	// resume's to report, which records why the session stopped.
	mode, err := s.resolveSandboxMode(
		relaunchContext(ctx, record), &SpawnSessionRequest{SandboxMode: record.SandboxMode}, true)
	if err != nil {
		mode = record.SandboxMode
	}
	checkCtx, cancel := context.WithTimeout(ctx, nodeSessionCheckTimeout)
	defer cancel()
	missing, err := remote.checkResume(checkCtx, sessionID, &SpawnRequest{
		ProjectID:   record.ProjectID,
		Persistent:  record.Persistent,
		SandboxMode: mode,
		Sandboxed:   mode == SandboxModeRequired,
	})
	if record.AwaitsNodeResume() {
		if errors.Is(err, ErrSessionResumeUnsupported) {
			return err
		}
		return nil
	}
	if missing {
		return &SessionProcessGoneError{SessionID: sessionID, Host: remote.ResolvedHost()}
	}
	return nil
}

// refreshNodeSessionResumable brings the live entry of a persistent session on
// a fleet node into line with its durable record. The node's report, or the
// resume that answered it, may have been taken by another cluster member.
func (s *agentServiceImpl) refreshNodeSessionResumable(ctx context.Context, sessionID string, mem *sessionRecord) error {
	record, err := s.store.GetSession(ctx, mem.TenantID, sessionID)
	if errors.Is(err, ErrAgentStoreNotFound) {
		return nil
	}
	if err != nil {
		return &SessionResumeError{SessionID: sessionID, Cause: err}
	}
	if record.Status == SessionStateClosed {
		return sessionClosedError(sessionID)
	}
	// A resume that failed is tried again by the next prompt, as a local one is.
	mem.resumable.Store(record.AwaitsNodeResume())
	return nil
}
