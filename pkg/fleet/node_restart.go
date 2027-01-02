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

package fleet

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// Sessions a restart took
// =============================================================================
//
// A node that starts holds a record of every session its previous run served
// and had not closed. The processes behind them are gone, and only the node
// knows it. The control plane is told over the event stream, one event per
// session, and a record is removed only once its report was taken: a report
// that is lost is made again at the next start.

const (
	// lostSessionReportTimeout bounds the reports of one stream.
	lostSessionReportTimeout = 2 * time.Minute

	// lostSessionReportBackoff is the first wait between two attempts, and
	// lostSessionReportBackoffMax the longest.
	lostSessionReportBackoff    = time.Second
	lostSessionReportBackoffMax = time.Minute
)

// lostSessions is what one start of the node found: the sessions to report and
// the ID that tells this run's reports from another's.
type lostSessions struct {
	runID    string
	sessions []PersistedSession
}

// FindSessionsLostToRestart reads the node's session records and keeps those
// whose process this runtime does not hold, for ReportSessionsLostToRestart.
// It returns how many there are. A session the runtime does hold belongs to
// the tenant and the backend its record names from then on, as after a spawn.
//
// It belongs at startup, before the spawn server accepts anything, so every
// record it reads is a previous run's. An error says some records could not be
// read; those that could are kept all the same.
func (r *Runtime) FindSessionsLostToRestart(ctx context.Context) (int, error) {
	records, err := r.LoadPersistedSessions(ctx)
	lost := lostSessions{runID: rand.Text()}
	for _, record := range records {
		if r.HoldsSession(record.SessionID) {
			r.recordSessionOwner(record.TenantID, record.Backend, record.SessionID)
			continue
		}
		lost.sessions = append(lost.sessions, record)
	}
	r.lostSessionsMu.Lock()
	r.lostSessions = lost
	r.lostSessionsMu.Unlock()
	return len(lost.sessions), err
}

// ReportSessionsLostToRestart reports over forwarder's connection every session
// FindSessionsLostToRestart kept, and removes the record of each one the
// control plane has taken. It returns when each was answered or ctx ends, so
// it runs beside the daemon, never in the way of its start.
//
// A report the control plane refuses is logged and its record stays; it is
// made again at the next start and not before.
func (r *Runtime) ReportSessionsLostToRestart(ctx context.Context, forwarder *EventForwarder) {
	r.lostSessionsMu.Lock()
	lost := r.lostSessions
	r.lostSessions = lostSessions{}
	r.lostSessionsMu.Unlock()

	backoff := lostSessionReportBackoff
	for len(lost.sessions) > 0 {
		remaining, err := forwarder.reportLostSessions(ctx, lost, r.HoldsSession, r.forgetLostSession)
		lost.sessions = remaining
		if len(remaining) == 0 {
			return
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			r.logger.Warnf("agent runtime: %d session(s) a restart took are not reported yet: %v", len(remaining), err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, lostSessionReportBackoffMax)
	}
}

// forgetLostSession removes the record of a session whose report was taken. A
// session resumed here since then has a process again and keeps its record:
// persistSession writes under the same lock, after the backend holds it.
func (r *Runtime) forgetLostSession(sessionID string) {
	r.persistMu.Lock()
	defer r.persistMu.Unlock()
	if r.HoldsSession(sessionID) {
		return
	}
	r.removePersistedSession(sessionID)
}

// reportLostSessions sends one report per session on a PushEvents stream of its
// own and reads each answer before the next. The queue ObserveEvent feeds
// cannot carry them: it numbers its events and drops the server's answer, and
// a report is only done when the answer says it was taken.
//
// A report that is refused for good ends its stream. It is left out, and the
// ones after it go on a new stream at once.
//
// It returns the sessions still to be reported: those the control plane asked
// to have sent again and, with an error, those the stream did not reach.
func (f *EventForwarder) reportLostSessions(
	ctx context.Context, lost lostSessions, held func(string) bool, taken func(string),
) ([]PersistedSession, error) {
	conn, err := f.dial(ctx)
	if err != nil {
		return lost.sessions, &OpError{Op: "dial", Cause: err}
	}
	defer func() { _ = conn.Close() }()

	var again []PersistedSession
	for len(lost.sessions) > 0 {
		remaining, err := f.reportOnStream(ctx, conn, lost, held, taken)
		again = append(again, remaining.again...)
		if err == nil {
			return again, nil
		}
		if len(remaining.unreached) == 0 ||
			!orchestration.IsNodeRestartReportRefused(err, remaining.unreached[0].SessionID) {
			return append(again, remaining.unreached...), err
		}
		f.logger.Warnf("event forwarder: the control plane refused the report that session %s was lost to a "+
			"restart; it is made again at the next start: %v", remaining.unreached[0].SessionID, err)
		lost.sessions = remaining.unreached[1:]
	}
	return again, nil
}

// unreportedSessions is what one stream of reports left: the sessions the
// control plane asked to have sent again, and those it gave no answer about,
// of which the first is the one the stream failed at.
type unreportedSessions struct {
	again     []PersistedSession
	unreached []PersistedSession
}

// reportOnStream sends the reports of lost on one stream.
func (f *EventForwarder) reportOnStream(
	ctx context.Context, conn grpc.ClientConnInterface, lost lostSessions, held func(string) bool, taken func(string),
) (unreportedSessions, error) {
	streamCtx, cancel := context.WithTimeout(ctx, lostSessionReportTimeout)
	defer cancel()
	streamCtx, err := f.attachAuth(streamCtx)
	if err != nil {
		return unreportedSessions{unreached: lost.sessions}, &OpError{Op: "attach auth", Cause: err}
	}
	stream, err := pb.NewOrchestratorServiceClient(conn).PushEvents(streamCtx)
	if err != nil {
		return unreportedSessions{unreached: lost.sessions}, &OpError{Op: "open stream", Cause: err}
	}

	var again []PersistedSession
	for i, session := range lost.sessions {
		// Resumed here since the start: it has a process and is not lost.
		if held(session.SessionID) {
			continue
		}
		req, err := lostSessionReport(lost.runID, session)
		if err != nil {
			return unreportedSessions{again, lost.sessions[i:]}, err
		}
		if err := stream.Send(req); err != nil {
			// The stream's own error is on Recv; Send reports io.EOF.
			if _, recvErr := stream.Recv(); recvErr != nil {
				err = recvErr
			}
			return unreportedSessions{again, lost.sessions[i:]}, &OpError{Op: "send session report", Cause: err}
		}
		ack, err := stream.Recv()
		if err != nil {
			return unreportedSessions{again, lost.sessions[i:]}, &OpError{Op: "receive session report ack", Cause: err}
		}
		switch {
		case ack.GetStatus() == orchestration.NodeRestartAckRetry:
			again = append(again, session)
		case ack.GetDetail() == orchestration.NodeRestartAckTaken:
			taken(session.SessionID)
		default:
			// Refused, or a control plane of an older version that does not
			// know the report and acknowledges it as a duplicate event.
			f.logger.Warnf("event forwarder: the control plane did not take the report that session %s "+
				"was lost to a restart (%s: %s); it is made again at the next start",
				session.SessionID, ack.GetStatus(), ack.GetDetail())
		}
	}
	_ = stream.CloseSend()
	return unreportedSessions{again: again}, nil
}

// lostSessionReport builds the event that reports one session. It carries no
// sequence number, because it is no entry of the session's log.
func lostSessionReport(runID string, session PersistedSession) (*pb.PushEventRequest, error) {
	now := time.Now().UTC()
	payload, err := json.Marshal(&orchestration.SessionEvent{
		SessionID:   session.SessionID,
		TenantID:    session.TenantID,
		Timestamp:   now,
		Source:      "system:node",
		Kind:        orchestration.KindSessionProcessGone,
		NodeRestart: &orchestration.NodeRestartPayload{RunID: runID},
	})
	if err != nil {
		return nil, &OpError{Op: "encode session report", Cause: err}
	}
	return &pb.PushEventRequest{
		SessionId:   session.SessionID,
		TenantId:    session.TenantID,
		PayloadJson: payload,
		EmittedAt:   timestamppb.New(now),
	}, nil
}
