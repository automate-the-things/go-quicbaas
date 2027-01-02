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

package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// =============================================================================
// SpawnSession's half of a named workspace
// =============================================================================
//
// A spawn that names its workspace (SpawnSessionRequest.Workspace) is placed
// and provisioned in three steps, each of which refuses rather than degrades:
//
//  1. admitSessionWorkspace — the name is well formed, belongs to the tenant
//     the spawn runs under, and is not combined with a host path.
//  2. workspaceSpawnContext / requireWorkspacePlacement — a pinned workspace
//     resolves to the host that holds it, strictly, and the resolution is
//     checked after the fact. The dispatcher's soft fallback (a pinned host
//     that is offline falls through to the in-process backend) is exactly
//     the "fresh clone somewhere else" a pin exists to forbid.
//  3. provisionDaemonWorkspace — a spawn that resolved to this daemon's own
//     backend is provisioned here, under this daemon's projects root. A spawn
//     that resolved to a fleet node is provisioned THERE, and the agent
//     reports the directory back (requireAgentWorkspace).

// SetWorkspaceProvisioner configures the provisioner a spawn that names its
// workspace uses when it runs on this daemon's own in-process backend. Nil
// leaves such spawns refused with SessionWorkspaceUnsupportedError; a spawn
// dispatched to a fleet node is provisioned by that agent and never needs it.
func (s *agentServiceImpl) SetWorkspaceProvisioner(p WorkspaceProvisioner) {
	s.workspaces = p
}

// admitSessionWorkspace refuses a named workspace before anything is resolved
// or started.
func admitSessionWorkspace(ctx context.Context, req *SpawnSessionRequest) error {
	ws := req.Workspace
	if err := ws.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(req.WorkDir) != "" {
		return &SessionWorkspaceInvalidError{
			Field:  "work_dir",
			Reason: "a spawn names its workspace or gives a work directory, never both",
		}
	}
	// THE WORKSPACE IS THE SPAWNING TENANT'S OR IT IS NOTHING. Every host
	// authorizes mounts tenant-scoped under its projects root, so a spawn
	// naming another tenant's workspace would be refused at the mount check
	// anyway — refusing it here names the actual fault.
	if tenant := StorageTenant(ctx); ws.TenantID != tenant {
		return &SessionWorkspaceTenantError{SpawnTenant: tenant, WorkspaceTenant: ws.TenantID}
	}
	return nil
}

// workspaceSpawnContext threads a pinned workspace's placement into the
// resolver's context: strict affinity to the agent that holds it, or a pin to
// this daemon's in-process backend. An unpinned workspace leaves ctx alone.
func workspaceSpawnContext(ctx context.Context, ws *SessionWorkspace) context.Context {
	if !ws.Pinned() {
		return ctx
	}
	if ws.Pin.OnDaemon() {
		return withLocalBackendPin(ctx)
	}
	return WithHostAffinityStrict(WithHostAffinity(ctx, ws.Pin.AgentHost))
}

// requireWorkspacePlacement checks that a pinned spawn resolved to the host
// holding its workspace. resolveErr is the resolver's own failure, which for a
// pinned spawn is the pinned host being unavailable and is reported as such.
func requireWorkspacePlacement(req *SpawnSessionRequest, backend AgentBackend, fromRemote bool, resolveErr error) error {
	ws := req.Workspace
	if !ws.Pinned() {
		return resolveErr
	}
	refusal := &WorkspaceFleetNodeUnavailableError{
		AgentHost: ws.Pin.AgentHost,
		Key:       ws.Key,
		Backend:   req.Backend,
	}
	if resolveErr != nil {
		return refusal
	}
	if fromRemote {
		refusal.ResolvedHost = sessionHostAffinity(backend, "")
	}
	switch {
	case ws.Pin.OnDaemon() && !fromRemote:
		return nil
	case !ws.Pin.OnDaemon() && fromRemote && refusal.ResolvedHost == ws.Pin.AgentHost:
		return nil
	}
	return refusal
}

// pinnedFleetNodeUnreachable reports a pinned spawn whose agent resolved — its
// heartbeat still fresh — and then did not answer the spawn, as the workspace
// refusal it is.
//
// RESOLUTION IS NOT REACHABILITY. An agent that died inside its heartbeat
// window resolves like a live one, and the RPC then fails ErrFleetNodeUnreachable.
// Left as that, the job takes the ordinary environmental requeue — and the
// next job inherits no pin and may clone afresh elsewhere, exactly what the pin
// forbids. For a pinned spawn it is the pinned host being gone, so it is
// reported as WorkspaceFleetNodeUnavailableError and the job parks. Every other
// failure, and every unpinned spawn, is returned unchanged.
func pinnedFleetNodeUnreachable(req *SpawnSessionRequest, resolvedHost string, err error) error {
	if !req.Workspace.Pinned() || !errors.Is(err, ErrFleetNodeUnreachable) {
		return err
	}
	return &WorkspaceFleetNodeUnavailableError{
		AgentHost:    req.Workspace.Pin.AgentHost,
		Key:          req.Workspace.Key,
		Backend:      req.Backend,
		ResolvedHost: resolvedHost,
		Cause:        err,
	}
}

// provisionDaemonWorkspace provisions a named workspace for a spawn that runs
// on this daemon's own backend.
func (s *agentServiceImpl) provisionDaemonWorkspace(ws *SessionWorkspace) (*ProvisionedWorkspace, error) {
	if s.workspaces == nil {
		return nil, &SessionWorkspaceUnsupportedError{Host: "this daemon"}
	}
	return s.workspaces.ProvisionSession(ws)
}

// requireAgentWorkspace refuses a remote session whose agent did not provision
// the workspace the spawn named.
//
// AN AGENT THAT PREDATES NAMED WORKSPACES IGNORES THE FIELD. It spawns a
// container with no workspace mounted at all, and the checkout would then be
// made inside the container's own layer — gone with the container, and never
// the directory the job's later sessions are pinned to. An empty WorkDir on the
// session is that agent, and it is refused rather than used.
func requireAgentWorkspace(session *Session, agentHost string) error {
	if session == nil || strings.TrimSpace(session.WorkDir) == "" {
		host := agentHost
		if host == "" {
			host = "the agent"
		}
		return &SessionWorkspaceUnsupportedError{Host: host}
	}
	return nil
}

// workspacePlacement is the placement a spawn reports for the workspace it
// named, nil when it named none.
func workspacePlacement(ws *SessionWorkspace, backend, agentHost, dir string) *WorkspacePlacement {
	if ws == nil {
		return nil
	}
	return &WorkspacePlacement{AgentHost: agentHost, Backend: backend, Key: ws.Key, Dir: dir}
}

// recordWorkspace keeps the workspace a fleet node provisions for the session.
// The spec's bytes are copied, because the spawn wipes its own.
func (r *SessionRecord) recordWorkspace(ws *SessionWorkspace) {
	if ws == nil {
		return
	}
	r.Workspace = ws.clone()
	r.Workspace.Spec = nil
	if ws.Spec != nil {
		r.WorkspaceSpecFiles = cloneSpecFiles(ws.Spec.Files)
	}
}

// namedWorkspace is the recorded workspace as a spawn names it, with a spec of
// its own to wipe; nil for a session without one.
func (r *SessionRecord) namedWorkspace() *SessionWorkspace {
	ws := r.Workspace.clone()
	if ws != nil && len(r.WorkspaceSpecFiles) > 0 {
		ws.Spec = &WorkspaceSpecFiles{Files: cloneSpecFiles(r.WorkspaceSpecFiles)}
	}
	return ws
}

// ForgeCredentialRequest names the session whose container needs the forge
// credential of its checkout again.
type ForgeCredentialRequest struct {
	// TenantID, ProjectID and SessionID are the ones of the session's record.
	TenantID  string
	ProjectID string
	SessionID string

	// Name is the credential the session's workspace spec declares, as the
	// package that declared it calls it.
	Name string

	// JobID is the job that spawned the session, "" for none, and AgentID the
	// catalog agent the session runs as. A reviewer works under a forge
	// identity of its own, and these say which session is one.
	JobID   string
	AgentID string
}

// ForgeCredentialSource answers the forge credential a session's checkout
// authenticates with.
type ForgeCredentialSource interface {
	// Serves reports whether the source answers the credential called name. A
	// workspace may declare a credential of another kind, and a token written
	// in its place would reach a container that was never given one.
	Serves(name string) bool

	// ForgeCredential returns the token that is current now, for the forge
	// identity the session was spawned with, or an error when it cannot tell
	// which one that is. The caller wipes the bytes.
	ForgeCredential(ctx context.Context, req ForgeCredentialRequest) ([]byte, error)
}

// SetForgeCredentialSource configures where the forge credential of a
// replacement workspace comes from. Without a source, a session on a fleet
// node whose workspace holds such a credential is not resumed.
func (s *agentServiceImpl) SetForgeCredentialSource(source ForgeCredentialSource) {
	s.forgeCredentials = source
}

// errForgeCredentialUndelivered reports a replacement workspace that did not
// get its forge credential. The session stays resumable, and the next resume
// delivers it.
var errForgeCredentialUndelivered = errors.New(
	"agent: the workspace did not get its forge credential after the restart of its node")

// writeOwnerOnlyScript writes standard input to the file named by $1, which
// only its owner can read from the moment it exists.
const writeOwnerOnlyScript = `umask 077 && rm -f -- "$1" && cat > "$1" && chmod 0400 "$1"`

// forgeCredentialFile returns the credential file the session's workspace was
// spawned with, one without a path for none. The file was on the
// container's own tmpfs and is gone with the container. A spec that does not
// say which one file to write, and where on the credential tier, is answered
// with a refusal that says what it holds.
func (r *SessionRecord) forgeCredentialFile() (file WorkspaceCredentialFile, refusal string, err error) {
	none := WorkspaceCredentialFile{}
	content, ok := r.WorkspaceSpecFiles[WorkspaceSpecFile]
	if !ok {
		return none, "", nil
	}
	var spec struct {
		CredentialFiles []WorkspaceCredentialFile `json:"credential_files"`
		// Superseded is the one file an earlier version named. The worker no
		// longer reads it, so a credential written there would serve nobody.
		// It is kept undecoded: a spec that has the key is of that version,
		// whatever the value.
		Superseded json.RawMessage `json:"forge_token_file"`
	}
	if decodeErr := json.Unmarshal(content, &spec); decodeErr != nil {
		return none, "", decodeErr
	}
	if spec.Superseded != nil {
		return none, "its workspace spec names its credential in forge_token_file, which this version does not read; " +
			"start a new session", nil
	}
	switch len(spec.CredentialFiles) {
	case 0:
		return none, "", nil
	case 1:
	default:
		return none, "its workspace spec names " + strconv.Itoa(len(spec.CredentialFiles)) +
			" credential files, and only one can be delivered again", nil
	}
	declared := spec.CredentialFiles[0]
	placed, placeErr := placeCredentialFiles(spec.CredentialFiles)
	if placeErr != nil {
		return none, "its workspace spec is refused: " + placeErr.Error(), nil
	}
	if declared.Path != placed[0].Path {
		return none, "its workspace spec puts the credential file " + strconv.Quote(declared.Name) + " at " +
			strconv.Quote(declared.Path) + ", which is not its path on the credential tier", nil
	}
	return declared, "", nil
}

// requireForgeCredentialSource refuses the resume of a session whose workspace
// needs a credential that cannot be delivered: its spec does not say where, or
// nobody here answers the credential of that name. It returns the file the
// credential is delivered to, one without a path when the workspace needs none.
func (s *agentServiceImpl) requireForgeCredentialSource(record *SessionRecord) (WorkspaceCredentialFile, error) {
	file, refusal, err := record.forgeCredentialFile()
	if err != nil {
		return WorkspaceCredentialFile{}, &SessionResumeError{SessionID: record.SessionID, Cause: err}
	}
	if file.Path != "" {
		switch {
		case s.forgeCredentials == nil:
			refusal = "no source is configured for the forge credential of its workspace"
		case !s.forgeCredentials.Serves(file.Name):
			refusal = "the configured source does not answer the credential file " + strconv.Quote(file.Name) +
				" of its workspace"
		}
	}
	if refusal != "" {
		return WorkspaceCredentialFile{}, &SessionResumeUnsupportedError{
			Backend:   record.Backend,
			SessionID: record.SessionID,
			Reason:    "the node the session ran on (" + record.HostAffinity + ") restarted, and " + refusal,
		}
	}
	return file, nil
}

// currentForgeCredential resolves the forge credential of a session's
// workspace, nil when the workspace has none. The caller wipes it.
func (s *agentServiceImpl) currentForgeCredential(ctx context.Context, record *SessionRecord) ([]byte, error) {
	file, err := s.requireForgeCredentialSource(record)
	if err != nil || file.Path == "" {
		return nil, err
	}
	token, err := s.forgeCredentials.ForgeCredential(relaunchContext(ctx, record), ForgeCredentialRequest{
		TenantID:  record.TenantID,
		ProjectID: record.ProjectID,
		SessionID: record.SessionID,
		Name:      file.Name,
		JobID:     record.JobID,
		AgentID:   record.ResolvedAgentID,
	})
	if err == nil && len(token) == 0 {
		err = errors.New("its source answered an empty one")
	}
	if err != nil {
		clear(token)
		return nil, undeliveredForgeCredential(record.SessionID, err)
	}
	return token, nil
}

// deliverForgeCredential writes token to the file the session's workspace spec
// declares, in the container backend runs the session in. The token travels on the command's standard
// input, which is neither recorded nor visible to a process listing, and what
// the command printed is not reported.
func deliverForgeCredential(ctx context.Context, backend AgentBackend, record *SessionRecord, token []byte) error {
	if len(token) == 0 {
		return nil
	}
	sessionID := record.SessionID
	file, refusal, err := record.forgeCredentialFile()
	if err == nil && file.Path == "" {
		err = errors.New("its workspace spec names no file for it: " + refusal)
	}
	if err != nil {
		return undeliveredForgeCredential(sessionID, err)
	}
	executor, ok := backend.(SessionContainerExecutor)
	if !ok {
		return undeliveredForgeCredential(sessionID, &SessionExecUnsupportedError{SessionID: sessionID})
	}
	result, err := executor.ExecInSession(ctx, sessionID, &ExecSpec{
		WorkDir: WorkspaceCheckoutRoot,
		Cmd:     []string{"sh", "-c", writeOwnerOnlyScript, "sh", file.Path},
		Stdin:   token,
	})
	if err != nil {
		return undeliveredForgeCredential(sessionID, err)
	}
	if !result.Succeeded() {
		status := "no result"
		if result != nil {
			status = "exit status " + strconv.Itoa(result.ExitCode)
		}
		return undeliveredForgeCredential(sessionID, errors.New(status))
	}
	return nil
}

func undeliveredForgeCredential(sessionID string, cause error) error {
	return &SessionResumeError{SessionID: sessionID, Cause: errors.Join(errForgeCredentialUndelivered, cause)}
}

// cloneSpecFiles copies a spec directory's content, nil for none.
func cloneSpecFiles(files map[string][]byte) map[string][]byte {
	if files == nil {
		return nil
	}
	out := make(map[string][]byte, len(files))
	for name, content := range files {
		out[name] = append([]byte(nil), content...)
	}
	return out
}
