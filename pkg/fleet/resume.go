package fleet

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// Resume starts a new agent process for a persistent session whose process a
// restart of this daemon ended, under the ID the session already has. The
// spawn configuration passes every check of Spawn before the backend's own
// Resume runs.
//
// One resume of a session runs at a time and has one result: a second caller
// waits for the first, and it and every later caller get the result of the
// first for as long as this daemon holds the session. A held session no resume
// started is refused, and one of another tenant is not found.
func (r *Runtime) Resume(
	ctx context.Context, tenantID, backendName string, req *orchestration.ResumeRequest) (*orchestration.ResumeResult, error) {
	if req == nil || req.Spawn == nil {
		return nil, &orchestration.InputValidationError{Field: "spawn", Message: "cannot be nil"}
	}
	if req.SessionID == "" {
		return nil, &orchestration.InputValidationError{Field: "session_id", Message: "cannot be empty"}
	}
	backend, ok := r.lookupBackend(backendName)
	if !ok {
		return nil, &SentinelDetailError{Sentinel: ErrRuntimeUnknownBackend, Detail: fmt.Sprintf("%q", backendName)}
	}
	if _, resumes := backend.(orchestration.SessionResumer); !resumes {
		return nil, &orchestration.SessionResumeUnsupportedError{
			Backend: backendName, SessionID: req.SessionID, Reason: "the backend does not implement session resume"}
	}

	// Two resumes of one session would both find it gone and start it twice.
	mine := &sessionResume{tenantID: tenantID, done: make(chan struct{})}
	for {
		running, loaded := r.resuming.LoadOrStore(req.SessionID, mine)
		if !loaded {
			break
		}
		first, isResume := running.(*sessionResume)
		if !isResume || first.tenantID != tenantID {
			return nil, &orchestration.SessionNotFoundError{SessionID: req.SessionID}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-first.done:
		}
		if first.result != nil {
			return first.result, nil
		}
		// The first one failed, possibly because its caller went away, so this
		// one tries for itself.
	}
	defer func() {
		r.resuming.Delete(req.SessionID)
		close(mine.done)
	}()
	if r.HoldsSession(req.SessionID) {
		r.sessionTenantsMu.Lock()
		owner := r.sessionTenants[req.SessionID]
		r.sessionTenantsMu.Unlock()
		if owner != tenantID {
			return nil, &orchestration.SessionNotFoundError{SessionID: req.SessionID}
		}
		if earlier, ok := r.resumed.Load(req.SessionID); ok {
			if first, isResume := earlier.(*sessionResume); isResume && first.tenantID == tenantID {
				return first.result, nil
			}
		}
		return nil, &orchestration.SessionAlreadyLiveError{SessionID: req.SessionID}
	}

	var result *orchestration.ResumeResult
	_, err := r.startSession(ctx, tenantID, nil, backendName, req.Spawn,
		func(ctx context.Context, backend orchestration.AgentBackend) (*orchestration.Session, error) {
			resumer, resumes := backend.(orchestration.SessionResumer)
			if !resumes {
				return nil, &orchestration.SessionResumeUnsupportedError{
					Backend: backendName, SessionID: req.SessionID, Reason: "the backend was replaced by one that cannot resume"}
			}
			resumed, err := resumer.Resume(ctx, req)
			if err != nil {
				return nil, err
			}
			if resumed == nil || resumed.Session == nil {
				return nil, &orchestration.SessionResumeError{SessionID: req.SessionID, Cause: ErrResumeWithoutSession}
			}
			result = resumed
			return resumed.Session, nil
		})
	if err != nil {
		return nil, err
	}
	mine.result = result
	r.resumed.Store(req.SessionID, mine)
	return result, nil
}

// sessionResume is one run of Resume. result is written before done closes
// and stays nil when the run failed.
type sessionResume struct {
	tenantID string
	done     chan struct{}
	result   *orchestration.ResumeResult
}

// ErrResumeWithoutSession reports a backend that said a resume succeeded and
// returned no session.
var ErrResumeWithoutSession = errors.New("agent runtime: the backend resumed the session and returned none")

// ResumeSession serves Runtime.Resume. Its caller is authorized as for Spawn.
// A backend that cannot resume the session is an answer rather than an error
// status, so the control plane can tell it from a daemon that does not know
// the call.
func (s *GRPCSpawnServer) ResumeSession(
	ctx context.Context, req *proto.ResumeSessionRequest) (_ *proto.ResumeSessionResponse, err error) {
	begin := time.Now()
	spawn := req.GetSpawn()
	tenantID, agentID := spawn.GetTenantId(), ""
	defer func() {
		s.auditRPC(ctx, "resume", tenantID, agentID, req.GetSessionId(), err)
		observeRPC("resume", err, begin)
	}()

	identity, authErr := s.authorize(spawn.GetTenantId(), orchestration.AgentScopeRuntimeSpawn)
	if authErr != nil {
		return nil, authErr
	}
	tenantID, agentID = identity.TenantID, identity.AgentID
	if spawn.GetBackend() == "" {
		return nil, status.Error(codes.InvalidArgument, "backend is required")
	}
	// A draining daemon starts nothing new, as in Spawn.
	if s.draining.Load() {
		return nil, status.Error(codes.Unavailable, errNodeDraining.Error())
	}

	spawnReq := spawnRequestFromProto(spawn)
	// The session's own record on the control plane still holds the account
	// slot this resume claims again.
	spawnReq.ReplacesSessionID = req.GetSessionId()
	result, resumeErr := s.runtime.Resume(ctx, identity.TenantID, spawn.GetBackend(), &orchestration.ResumeRequest{
		SessionID:  req.GetSessionId(),
		Spawn:      spawnReq,
		Transcript: transcriptFromProto(req.GetSessionId(), req.GetTranscript()),
	})
	var unsupported *orchestration.SessionResumeUnsupportedError
	var live *orchestration.SessionAlreadyLiveError
	switch {
	case errors.As(resumeErr, &unsupported):
		return &proto.ResumeSessionResponse{Unsupported: unsupported.Reason}, nil
	case errors.As(resumeErr, &live):
		return nil, status.Error(codes.AlreadyExists, live.Error())
	case resumeErr != nil:
		return nil, orchestration.AttachSpawnFaultEvidence(mapRuntimeError(resumeErr), resumeErr)
	}
	return &proto.ResumeSessionResponse{
		Session:       spawnResponse(spawn.GetBackend(), spawnReq, result.Session),
		Mode:          string(result.Mode),
		ReplayedTurns: int32(result.ReplayedTurns),
		OmittedTurns:  int32(result.OmittedTurns),
	}, nil
}

// transcriptFromProto is the conversation of sessionID that in carries, nil
// when it carries none.
func transcriptFromProto(sessionID string, in *proto.SessionTranscript) *orchestration.ReplayTranscript {
	if in == nil {
		return nil
	}
	out := &orchestration.ReplayTranscript{
		SessionID:    sessionID,
		SystemPrompt: in.GetSystemPrompt(),
		Omitted:      int(in.GetOmitted()),
		Turns:        make([]orchestration.ReplayTurn, 0, len(in.GetTurns())),
	}
	for _, turn := range in.GetTurns() {
		out.Turns = append(out.Turns, orchestration.ReplayTurn{
			Role: orchestration.ReplayRole(turn.GetRole()), Text: turn.GetText()})
	}
	return out
}
