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
	// A backend that cannot say which sessions it holds still ran the resume
	// this daemon has the result of, and must not run it twice.
	earlier := r.completedResume(req.SessionID)
	_, saysHeld := backend.(sessionHolder)
	if r.HoldsSession(req.SessionID) || earlier != nil && !saysHeld {
		r.sessionTenantsMu.Lock()
		owner := r.sessionTenants[req.SessionID]
		r.sessionTenantsMu.Unlock()
		if owner != tenantID {
			return nil, &orchestration.SessionNotFoundError{SessionID: req.SessionID}
		}
		if earlier != nil && earlier.tenantID == tenantID {
			return earlier.result, nil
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

// completedResume returns the resume that started the session in this run of
// the daemon, nil when none did or the session was closed since.
func (r *Runtime) completedResume(sessionID string) *sessionResume {
	stored, ok := r.resumed.Load(sessionID)
	if !ok {
		return nil
	}
	done, isResume := stored.(*sessionResume)
	if !isResume {
		return nil
	}
	return done
}

// CheckResume reports whether Resume could start the session, and starts
// nothing: nil when it could, *SessionResumeUnsupportedError when the backend
// cannot, *SessionAlreadyLiveError when this daemon has the session.
func (r *Runtime) CheckResume(
	ctx context.Context, tenantID, backendName string, req *orchestration.ResumeRequest) error {
	if req == nil || req.Spawn == nil {
		return &orchestration.InputValidationError{Field: "spawn", Message: "cannot be nil"}
	}
	if req.SessionID == "" {
		return &orchestration.InputValidationError{Field: "session_id", Message: "cannot be empty"}
	}
	backend, ok := r.lookupBackend(backendName)
	if !ok {
		return &SentinelDetailError{Sentinel: ErrRuntimeUnknownBackend, Detail: fmt.Sprintf("%q", backendName)}
	}
	// A resume that is still running may start the session any moment.
	if running, loaded := r.resuming.Load(req.SessionID); loaded {
		if first, isResume := running.(*sessionResume); isResume {
			if first.tenantID != tenantID {
				return &orchestration.SessionNotFoundError{SessionID: req.SessionID}
			}
			return &orchestration.SessionAlreadyLiveError{SessionID: req.SessionID}
		}
	}
	// A session started in this run has an owner here, also on a backend that
	// cannot say which sessions it holds.
	r.sessionTenantsMu.Lock()
	owner, started := r.sessionTenants[req.SessionID]
	r.sessionTenantsMu.Unlock()
	if started || r.HoldsSession(req.SessionID) {
		if owner != tenantID {
			return &orchestration.SessionNotFoundError{SessionID: req.SessionID}
		}
		return &orchestration.SessionAlreadyLiveError{SessionID: req.SessionID}
	}
	if _, resumes := backend.(orchestration.SessionResumer); !resumes {
		return &orchestration.SessionResumeUnsupportedError{
			Backend: backendName, SessionID: req.SessionID, Reason: "the backend does not implement session resume"}
	}
	if checker, checks := backend.(orchestration.ResumeChecker); checks {
		return checker.CheckResume(ctx, req)
	}
	return nil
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

// ResumeSession serves Runtime.Resume, and Runtime.CheckResume for a request
// that is a check only. Its caller is authorized as for Spawn.
// A backend that cannot resume the session is an answer rather than an error
// status, so the control plane can tell it from a daemon that does not know
// the call.
func (s *GRPCSpawnServer) ResumeSession(
	ctx context.Context, req *proto.ResumeSessionRequest) (_ *proto.ResumeSessionResponse, err error) {
	begin, verb := time.Now(), "resume"
	if req.GetCheckOnly() {
		verb = "resume_check"
	}
	spawn := req.GetSpawn()
	tenantID, agentID := spawn.GetTenantId(), ""
	defer func() {
		s.auditRPC(ctx, verb, tenantID, agentID, req.GetSessionId(), err)
		observeRPC(verb, err, begin)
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
	resume := &orchestration.ResumeRequest{
		SessionID:  req.GetSessionId(),
		Spawn:      spawnReq,
		Transcript: transcriptFromProto(req.GetSessionId(), req.GetTranscript()),
	}
	if req.GetCheckOnly() {
		if checkErr := s.runtime.CheckResume(ctx, identity.TenantID, spawn.GetBackend(), resume); checkErr != nil {
			refused, refusal := resumeRefusal(checkErr)
			return refused, s.withHeldResume(refusal, identity.TenantID, spawn.GetBackend(), resume)
		}
		return &proto.ResumeSessionResponse{}, nil
	}
	result, resumeErr := s.runtime.Resume(ctx, identity.TenantID, spawn.GetBackend(), resume)
	if resumeErr != nil {
		return resumeRefusal(resumeErr)
	}
	return resumeResponse(spawn.GetBackend(), spawnReq, result), nil
}

func resumeResponse(
	backend string, spawn *orchestration.SpawnRequest, result *orchestration.ResumeResult) *proto.ResumeSessionResponse {
	return &proto.ResumeSessionResponse{
		Session:       spawnResponse(backend, spawn, result.Session),
		Mode:          string(result.Mode),
		ReplayedTurns: int32(result.ReplayedTurns),
		OmittedTurns:  int32(result.OmittedTurns),
	}
}

// withHeldResume adds to the refusal of a check the result of the resume that
// started the session here, or a result without a session while that resume is
// still running. A caller that never got the result learns from it which
// credential grant the session holds.
func (s *GRPCSpawnServer) withHeldResume(
	refusal error, tenantID, backend string, req *orchestration.ResumeRequest) error {
	if status.Code(refusal) != codes.AlreadyExists {
		return refusal
	}
	// A resume stores its result before it stops counting as running, so this
	// order misses neither.
	_, running := s.runtime.resuming.Load(req.SessionID)
	detail := &proto.ResumeSessionResponse{}
	if done := s.runtime.completedResume(req.SessionID); done != nil && done.tenantID == tenantID {
		detail = resumeResponse(backend, req.Spawn, done.result)
	} else if !running {
		return refusal
	}
	detailed, err := status.Convert(refusal).WithDetails(detail)
	if err != nil {
		return refusal
	}
	return detailed.Err()
}

// resumeRefusal is the answer for a session that was not resumed because of err.
func resumeRefusal(err error) (*proto.ResumeSessionResponse, error) {
	var unsupported *orchestration.SessionResumeUnsupportedError
	if errors.As(err, &unsupported) {
		return &proto.ResumeSessionResponse{Unsupported: unsupported.Reason}, nil
	}
	var live *orchestration.SessionAlreadyLiveError
	if errors.As(err, &live) {
		return nil, status.Error(codes.AlreadyExists, live.Error())
	}
	return nil, orchestration.AttachSpawnFaultEvidence(mapRuntimeError(err), err)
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
