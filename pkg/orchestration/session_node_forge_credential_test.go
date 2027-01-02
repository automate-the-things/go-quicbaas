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
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

const (
	currentForgeToken = "forge-token-of-today"
	forgeFile         = WorkspaceCredentialDir + "/checkout"
	forgeSpec         = `{"branch":"b1","credential_files":[{"name":"checkout","path":"` + forgeFile + `","https":true}]}`
)

var errForgeAway = errors.New("the forge is away")

// credentialNode is a node whose containers get their forge credential by a
// command. It records the order of what it was asked for.
type credentialNode struct {
	workspaceNode
	steps   []string
	execs   []ExecSpec
	execErr error
	exit    int
}

func (n *credentialNode) Resume(ctx context.Context, req *ResumeRequest) (*ResumeResult, error) {
	n.steps = append(n.steps, "resume")
	result, err := n.workspaceNode.Resume(ctx, req)
	if err == nil {
		result.Session.CredentialLeaseID = "lease-2"
	}
	return result, err
}

func (n *credentialNode) Prompt(ctx context.Context, req *PromptRequest) (*PromptResponse, error) {
	n.steps = append(n.steps, "prompt")
	return n.workspaceNode.Prompt(ctx, req)
}

func (n *credentialNode) ExecInSession(_ context.Context, _ string, spec *ExecSpec) (*ExecResult, error) {
	n.steps = append(n.steps, "credential")
	seen := *spec
	seen.Stdin = bytes.Clone(spec.Stdin)
	n.execs = append(n.execs, seen)
	if n.execErr != nil {
		return nil, n.execErr
	}
	// A command that prints what it was given must not make it reportable.
	return &ExecResult{ExitCode: n.exit, Stdout: string(spec.Stdin), Stderr: string(spec.Stdin)}, nil
}

func (n *credentialNode) heldResume(_ context.Context, sessionID string) (string, bool, error) {
	return "lease-2", n.liveSessions[sessionID], nil
}

// forgeSource answers token, or err, and records who asked. It answers the
// credential called only, or any when that is empty.
type forgeSource struct {
	token string
	err   error
	only  string
	asked []ForgeCredentialRequest
}

func (s *forgeSource) Serves(name string) bool { return s.only == "" || s.only == name }

func (s *forgeSource) ForgeCredential(_ context.Context, req ForgeCredentialRequest) ([]byte, error) {
	s.asked = append(s.asked, req)
	return []byte(s.token), s.err
}

// restartedWorkspace returns a control plane with one persistent session whose
// node restarted. The session's workspace was spawned with spec.
func restartedWorkspace(t *testing.T, spec string, source ForgeCredentialSource) (*resumeHarness, *credentialNode, string) {
	t.Helper()
	h, _ := nodeSession(t, true)
	node := &credentialNode{workspaceNode: workspaceNode{h.backend, "/srv/projects/acme/p1/workspace/attempt-1"}}
	useNodeBackend(h, node)
	if source != nil {
		h.service.SetForgeCredentialSource(source)
	}
	spawned, err := h.service.SpawnSession(ContextWithTenant(context.Background(), restartTenant), &SpawnSessionRequest{
		Backend: "mock", ProjectID: "p1", Persistent: true, HostAffinity: restartNode,
		Workspace: &SessionWorkspace{TenantID: restartTenant, ProjectID: "p1", Key: "attempt-1",
			Spec: &WorkspaceSpecFiles{Files: map[string][]byte{WorkspaceSpecFile: []byte(spec)}}},
	})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	delete(h.backend.liveSessions, spawned.SessionID)
	takeReport(t, h, reportFrom(restartNode, spawned.SessionID, "run-1"))
	return h, node, spawned.SessionID
}

// checkNoToken fails when text holds the token, plain or as JSON holds bytes.
func checkNoToken(t *testing.T, where, text string) {
	t.Helper()
	for _, form := range []string{currentForgeToken, base64.StdEncoding.EncodeToString([]byte(currentForgeToken))} {
		if strings.Contains(text, form) {
			t.Errorf("%s holds the forge credential", where)
		}
	}
}

// checkTokenUnrecorded fails when the session's record, its log or logger
// holds the token.
func checkTokenUnrecorded(t *testing.T, h *resumeHarness, sessionID string, logger *recordingLogger) {
	t.Helper()
	events, _, err := h.log.Range(context.Background(), restartTenant, sessionID, 0, 0)
	if err != nil {
		t.Fatalf("Range: %v", err)
	}
	for where, value := range map[string]any{
		"the session record": storedSession(t, h, sessionID), "the session's log": events} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("encode %s: %v", where, err)
		}
		checkNoToken(t, where, string(encoded))
	}
	checkNoToken(t, "the daemon's log", logger.all())
}

// TestPromptSession_AReplacementWorkspaceGetsTheForgeCredentialFirst: the
// container of the resume has none of the old one's files in memory. It gets
// the token that is current now, before the first turn, and nothing records it.
func TestPromptSession_AReplacementWorkspaceGetsTheForgeCredentialFirst(t *testing.T) {
	t.Parallel()
	source := &forgeSource{token: currentForgeToken}
	h, node, sessionID := restartedWorkspace(t, forgeSpec, source)
	logger := newRecordingLogger()
	h.service.logger = logger

	for range 2 {
		if err := promptSession(h, sessionID); err != nil {
			t.Fatalf("prompt: %v", err)
		}
	}
	if want := []string{"resume", "credential", "prompt", "prompt"}; !slices.Equal(node.steps, want) {
		t.Fatalf("the node was asked for %v, want %v", node.steps, want)
	}
	if want := (ForgeCredentialRequest{TenantID: restartTenant, ProjectID: "p1", SessionID: sessionID, Name: "checkout"}); len(source.asked) != 1 ||
		source.asked[0] != want {
		t.Errorf("the source was asked for %+v, want %+v once", source.asked, want)
	}
	spec := node.execs[0]
	if string(spec.Stdin) != currentForgeToken || !slices.Contains(spec.Cmd, forgeFile) {
		t.Errorf("the command %q does not write the token to %s", spec.Cmd, forgeFile)
	}
	checkNoToken(t, "the command line", strings.Join(spec.Cmd, " "))
	if len(spec.Env) != 0 {
		t.Error("the command has an environment, want the token on standard input alone")
	}
	checkTokenUnrecorded(t, h, sessionID, logger)
}

// TestPromptSession_WithoutItsForgeCredentialNoTurnRuns: a credential that
// cannot be resolved or delivered fails the prompt before a turn or a
// session_resumed event. The session stays resumable and the next prompt
// delivers it.
func TestPromptSession_WithoutItsForgeCredentialNoTurnRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		source forgeSource
		exec   error
		exit   int
		steps  []string
	}{
		{"the source fails", forgeSource{err: errForgeAway}, nil, 0, nil},
		{"the source answers an empty token", forgeSource{}, nil, 0, nil},
		{"the node cannot run the command", forgeSource{token: currentForgeToken}, ErrFleetNodeUnreachable, 0,
			[]string{"resume", "credential"}},
		{"the command fails", forgeSource{token: currentForgeToken}, nil, 1, []string{"resume", "credential"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, node, sessionID := restartedWorkspace(t, forgeSpec, &tc.source)
			logger := newRecordingLogger()
			h.service.logger = logger
			node.execErr, node.exit = tc.exec, tc.exit

			err := promptSession(h, sessionID)
			if !errors.Is(err, errForgeCredentialUndelivered) {
				t.Fatalf("prompt = %v, want errForgeCredentialUndelivered", err)
			}
			checkNoToken(t, "the error", err.Error())
			if !slices.Equal(node.steps, tc.steps) {
				t.Errorf("the node was asked for %v, want %v", node.steps, tc.steps)
			}
			if record := storedSession(t, h, sessionID); record.Status != SessionStateResumable || !record.NodeResumePending {
				t.Errorf("session is %v (pending %v), want resumable", record.Status, record.NodeResumePending)
			}
			if got := resumedEvents(t, h, sessionID); got != 0 {
				t.Errorf("%d session_resumed events for a workspace without its credential", got)
			}
			checkTokenUnrecorded(t, h, sessionID, logger)

			node.steps, node.execErr, node.exit = nil, nil, 0
			h.service.SetForgeCredentialSource(&forgeSource{token: currentForgeToken})
			if err := promptSession(h, sessionID); err != nil {
				t.Fatalf("the next prompt: %v", err)
			}
			if want := []string{"resume", "credential", "prompt"}; !slices.Equal(node.steps, want) {
				t.Errorf("the next prompt asked the node for %v, want %v", node.steps, want)
			}
			if got := resumedEvents(t, h, sessionID); got != 1 {
				t.Errorf("%d session_resumed events, want 1", got)
			}
		})
	}
}

// TestCloseSession_EndsAProcessThatNeverGotItsForgeCredential: the node
// started the process and its grant, and no record names them yet.
func TestCloseSession_EndsAProcessThatNeverGotItsForgeCredential(t *testing.T) {
	t.Parallel()
	h, node, sessionID := restartedWorkspace(t, forgeSpec, &forgeSource{token: currentForgeToken})
	node.exit = 1
	leases := &revokedLeases{}
	h.service.accountLeases = leases
	if err := promptSession(h, sessionID); !errors.Is(err, errForgeCredentialUndelivered) {
		t.Fatalf("prompt = %v, want errForgeCredentialUndelivered", err)
	}

	if err := closeSession(h, sessionID); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	if record := storedSession(t, h, sessionID); record.Status != SessionStateClosed {
		t.Errorf("session is %v, want closed", record.Status)
	}
	if h.backend.liveSessions[sessionID] || !slices.Contains(leases.ids, "lease-2") {
		t.Errorf("process live = %v, withdrawn grants = %v; want it ended and lease-2 withdrawn",
			h.backend.liveSessions[sessionID], leases.ids)
	}
}

// TestPromptSession_WithoutAForgeCredentialSource: a workspace that needs the
// credential is refused before its node starts anything, and one that needs
// none resumes.
func TestPromptSession_WithoutAForgeCredentialSource(t *testing.T) {
	t.Parallel()
	t.Run("the workspace names a credential", func(t *testing.T) {
		t.Parallel()
		h, node, sessionID := restartedWorkspace(t, forgeSpec, nil)
		if err := promptSession(h, sessionID); !errors.Is(err, ErrSessionResumeUnsupported) {
			t.Fatalf("prompt = %v, want ErrSessionResumeUnsupported", err)
		}
		if len(node.steps) != 0 {
			t.Errorf("the node was asked for %v, want nothing", node.steps)
		}
		if status := storedSession(t, h, sessionID).Status; status != SessionStateResumable {
			t.Errorf("session is %v, want resumable", status)
		}
	})
	t.Run("the workspace names none", func(t *testing.T) {
		t.Parallel()
		h, node, sessionID := restartedWorkspace(t, `{"branch":"b1"}`, nil)
		if err := promptSession(h, sessionID); err != nil {
			t.Fatalf("prompt: %v", err)
		}
		if want := []string{"resume", "prompt"}; !slices.Equal(node.steps, want) {
			t.Errorf("the node was asked for %v, want %v", node.steps, want)
		}
	})
}

// TestPromptSession_TheForgeCredentialGoesWhereTheSpecNamesIt: the path is the
// one of the declared file, whatever the package that declared it calls it.
func TestPromptSession_TheForgeCredentialGoesWhereTheSpecNamesIt(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"checkout", "another-name"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := WorkspaceCredentialPath(name)
			h, node, sessionID := restartedWorkspace(t,
				`{"credential_files":[{"name":"`+name+`","path":"`+path+`"}]}`, &forgeSource{token: currentForgeToken})
			if err := promptSession(h, sessionID); err != nil {
				t.Fatalf("prompt: %v", err)
			}
			if len(node.execs) != 1 {
				t.Fatalf("%d commands ran in the container, want the one that writes the token", len(node.execs))
			}
			spec := node.execs[0]
			if string(spec.Stdin) != currentForgeToken || spec.Cmd[len(spec.Cmd)-1] != path {
				t.Errorf("the command %q does not write the token to %s", spec.Cmd, path)
			}
		})
	}
}

// TestPromptSession_ASpecThatDoesNotPlaceItsForgeCredentialIsRefused: the
// session is refused before its node starts or writes anything and before the
// source is asked, with a reason that says what the spec holds.
// TestPromptSession_ACredentialTheSourceDoesNotServeIsRefused: a workspace
// whose one credential file is of another kind never gets the forge token. The
// session is refused before its node starts anything and before the source is
// asked, and it stays resumable.
func TestPromptSession_ACredentialTheSourceDoesNotServeIsRefused(t *testing.T) {
	t.Parallel()
	source := &forgeSource{token: currentForgeToken, only: "checkout"}
	h, node, sessionID := restartedWorkspace(t,
		`{"credential_files":[{"name":"registry","path":"`+WorkspaceCredentialPath("registry")+`"}]}`, source)
	logger := newRecordingLogger()
	h.service.logger = logger

	err := promptSession(h, sessionID)
	var refused *SessionResumeUnsupportedError
	if !errors.As(err, &refused) {
		t.Errorf("prompt = %v, want a SessionResumeUnsupportedError", err)
	} else {
		if !strings.Contains(refused.Reason, `"registry"`) {
			t.Errorf("reason = %q, want it to name the credential file", refused.Reason)
		}
		checkNoToken(t, "the error", err.Error())
	}
	if len(node.steps) != 0 || len(node.execs) != 0 || len(source.asked) != 0 {
		t.Errorf("the node was asked for %v and the source %d times, want nothing", node.steps, len(source.asked))
	}
	if status := storedSession(t, h, sessionID).Status; status != SessionStateResumable {
		t.Errorf("session is %v, want resumable", status)
	}
	checkTokenUnrecorded(t, h, sessionID, logger)
}

func TestPromptSession_ASpecThatDoesNotPlaceItsForgeCredentialIsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, spec, reason string }{
		{"two files", `{"credential_files":[{"name":"a","path":"` + WorkspaceCredentialPath("a") +
			`"},{"name":"b","path":"` + WorkspaceCredentialPath("b") + `"}]}`, "names 2 credential files"},
		{"the field of an earlier version", `{"forge_token_file":"` + forgeFile + `"}`, "forge_token_file"},
		{"the field of an earlier version beside a file", `{"forge_token_file":"` + forgeFile +
			`","credential_files":[{"name":"checkout","path":"` + forgeFile + `"}]}`, "forge_token_file"},
		{"the empty field of an earlier version", `{"forge_token_file":""}`, "forge_token_file"},
		{"the null field of an earlier version", `{"forge_token_file":null}`, "forge_token_file"},
		{"the field of an earlier version with another type", `{"forge_token_file":{}}`, "forge_token_file"},
		{"the empty field of an earlier version beside a file",
			`{"forge_token_file":"","credential_files":[{"name":"checkout","path":"` + forgeFile + `"}]}`, "forge_token_file"},
		{"a path outside the credential tier",
			`{"credential_files":[{"name":"checkout","path":"/workspace/checkout"}]}`, `"/workspace/checkout"`},
		{"a name that leaves the credential tier", `{"credential_files":[{"name":"../checkout","path":"` +
			WorkspaceCredentialPath("../checkout") + `"}]}`, "not a plain file name"},
		{"a file without a path", `{"credential_files":[{"name":"checkout"}]}`, `at ""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source := &forgeSource{token: currentForgeToken}
			h, node, sessionID := restartedWorkspace(t, tc.spec, source)
			err := promptSession(h, sessionID)
			var refused *SessionResumeUnsupportedError
			if !errors.As(err, &refused) {
				t.Errorf("prompt = %v, want a SessionResumeUnsupportedError", err)
			} else if !strings.Contains(refused.Reason, tc.reason) {
				t.Errorf("reason = %q, want it to say %q", refused.Reason, tc.reason)
			}
			if len(node.steps) != 0 || len(source.asked) != 0 {
				t.Errorf("the node was asked for %v and the source %d times, want nothing", node.steps, len(source.asked))
			}
			if status := storedSession(t, h, sessionID).Status; status != SessionStateResumable {
				t.Errorf("session is %v, want resumable", status)
			}
		})
	}
}

// TestPromptSession_AnUnreadableSpecFailsTheResume: a spec that cannot be
// decoded is a failed resume, not one the node does not support.
func TestPromptSession_AnUnreadableSpecFailsTheResume(t *testing.T) {
	t.Parallel()
	h, node, sessionID := restartedWorkspace(t, `{"credential_files":"checkout"}`, &forgeSource{token: currentForgeToken})
	var failed *SessionResumeError
	if err := promptSession(h, sessionID); !errors.As(err, &failed) {
		t.Errorf("prompt = %v, want a SessionResumeError", err)
	}
	if len(node.steps) != 0 {
		t.Errorf("the node was asked for %v, want nothing", node.steps)
	}
}
