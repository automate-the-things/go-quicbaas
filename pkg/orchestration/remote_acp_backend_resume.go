package orchestration

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/api/proto"
)

// Compile-time check: a session on a fleet node is resumed as a local one is.
var _ SessionResumer = (*RemoteACPBackend)(nil)

// Resume asks the session's node to start a new process for it. The node runs
// its own backend's Resume behind the checks of Spawn.
//
// A node that cannot do it is a *SessionResumeUnsupportedError, whether its
// backend cannot or the node runs a version that does not know the call. A
// node that already runs the session is a *SessionAlreadyLiveError.
func (b *RemoteACPBackend) Resume(ctx context.Context, req *ResumeRequest) (*ResumeResult, error) {
	if req == nil || req.Spawn == nil {
		return nil, &InputValidationError{Field: "spawn", Message: "cannot be nil"}
	}
	if req.SessionID == "" {
		return nil, &InputValidationError{Field: "session_id", Message: "cannot be empty"}
	}
	release, err := b.beginOp()
	if err != nil {
		return nil, err
	}
	defer release()
	client, err := b.client(ctx)
	if err != nil {
		return nil, err
	}

	// The relay of the process that is gone has nobody left to sign for.
	b.stopSigningRelay(req.SessionID)
	relaySpec, relaySocket, extraMounts, err := b.signingRelayFor(ctx, req.Spawn)
	if err != nil {
		return nil, err
	}
	rpcCtx, err := b.authCtx(ctx)
	if err != nil {
		return nil, err
	}
	resp, rpcErr := client.ResumeSession(rpcCtx, &proto.ResumeSessionRequest{
		SessionId:  req.SessionID,
		Spawn:      b.spawnRequestToProto(req.Spawn, extraMounts, relaySpec),
		Transcript: transcriptToProto(req.Transcript),
	})
	if rpcErr != nil {
		resumeErr := b.resumeError(ctx, req, rpcErr)
		var live *SessionAlreadyLiveError
		if errors.As(resumeErr, &live) {
			// The answer to an earlier resume was lost, and with it the
			// moment its relay would have been attached.
			if relayErr := b.attachSigningRelay(ctx, client, req.SessionID, relaySocket, relaySpec); relayErr != nil {
				return nil, &SessionResumeError{SessionID: req.SessionID, Cause: relayErr}
			}
		}
		return nil, resumeErr
	}
	if reason := resp.GetUnsupported(); reason != "" {
		return nil, b.resumeUnsupported(req.SessionID, reason)
	}
	if relayErr := b.attachSigningRelay(ctx, client, req.SessionID, relaySocket, relaySpec); relayErr != nil {
		return nil, &SessionResumeError{SessionID: req.SessionID, Cause: relayErr}
	}
	session := b.startedSession(req.Spawn, resp.GetSession())
	// The session keeps its ID whatever the node echoes.
	session.ID = req.SessionID
	return &ResumeResult{
		Session:       session,
		Mode:          ResumeMode(resp.GetMode()),
		ReplayedTurns: int(resp.GetReplayedTurns()),
		OmittedTurns:  int(resp.GetOmittedTurns()),
	}, nil
}

// resumeUnknownReason is why a node of an older version resumes nothing.
const resumeUnknownReason = "it runs a version that does not know how to resume a session"

// checkResume asks the session's node whether it has a process for the session
// and, when it has none, whether it could resume it. It starts nothing.
//
// missing is true only when the node says it has none. A node that cannot
// resume the session is a *SessionResumeUnsupportedError; any other error
// means the node gave no answer about the session.
func (b *RemoteACPBackend) checkResume(ctx context.Context, sessionID string, spawn *SpawnRequest) (missing bool, err error) {
	release, err := b.beginOp()
	if err != nil {
		return false, err
	}
	defer release()
	client, err := b.client(ctx)
	if err != nil {
		return false, err
	}
	rpcCtx, err := b.authCtx(ctx)
	if err != nil {
		return false, err
	}
	resp, rpcErr := client.ResumeSession(rpcCtx, &proto.ResumeSessionRequest{
		SessionId: sessionID,
		Spawn:     b.spawnRequestToProto(spawn, nil, nil),
		CheckOnly: true,
	})
	switch grpcstatus.Code(rpcErr) {
	case codes.OK:
	case codes.AlreadyExists:
		return false, nil
	case codes.Unimplemented:
		return false, b.resumeUnsupported(sessionID, resumeUnknownReason)
	default:
		return false, &RemoteBackendRPCError{Op: "ResumeSession", Err: rpcErr}
	}
	if reason := resp.GetUnsupported(); reason != "" {
		return true, b.resumeUnsupported(sessionID, reason)
	}
	return true, nil
}

// resumeError types the failure of a ResumeSession call.
func (b *RemoteACPBackend) resumeError(ctx context.Context, req *ResumeRequest, rpcErr error) error {
	switch grpcstatus.Code(rpcErr) {
	case codes.Unimplemented:
		return b.resumeUnsupported(req.SessionID, resumeUnknownReason)
	case codes.AlreadyExists:
		return &SessionResumeError{
			SessionID: req.SessionID, Cause: &SessionAlreadyLiveError{SessionID: req.SessionID}}
	}
	fault := wrapRemoteSpawnFault("ResumeSession", rpcErr)
	b.auditPoolExhaustion(ctx, req.Spawn, fault)
	return &SessionResumeError{
		SessionID: req.SessionID, Cause: &RemoteBackendRPCError{Op: "ResumeSession", Err: fault}}
}

func (b *RemoteACPBackend) resumeUnsupported(sessionID, reason string) error {
	return &SessionResumeUnsupportedError{
		Backend:   b.backend,
		SessionID: sessionID,
		Reason:    "the node the session ran on (" + b.ResolvedHost() + ") restarted, and " + reason,
	}
}

// resumeUnanswered reports a resume no node decided: it was not reached, was
// draining, or its answer did not arrive in time.
func resumeUnanswered(err error) bool {
	if errors.Is(err, ErrFleetNodeUnreachable) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var rpc *RemoteBackendRPCError
	if !errors.As(err, &rpc) {
		return false
	}
	code := grpcstatus.Code(rpc.Err)
	return code == codes.Unavailable || code == codes.DeadlineExceeded || code == codes.Canceled
}

// transcriptToProto is in as a node receives it, nil for none.
func transcriptToProto(in *ReplayTranscript) *proto.SessionTranscript {
	if in == nil {
		return nil
	}
	out := &proto.SessionTranscript{SystemPrompt: in.SystemPrompt, Omitted: int32(in.Omitted)}
	for _, turn := range in.Turns {
		out.Turns = append(out.Turns, &proto.SessionTranscriptTurn{Role: string(turn.Role), Text: turn.Text})
	}
	return out
}
