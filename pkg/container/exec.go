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

package container

import (
	"strings"
)

// =============================================================================
// Running a command inside a container that is already running
// =============================================================================
//
// The interface had Run, RunInteractive, Stop, Remove, Logs, IsRunning and
// Pull: everything about a container's LIFECYCLE and nothing about its
// inside. The only channel into a live sandboxed session was the agent's own
// stdio pipe — which means the only way to make something happen in a worker's
// container was to ask the worker to do it, in its own conversation.
//
// That is the wrong instrument for a step the SYSTEM owns. A delivery's commit
// and push are not the worker's judgement to exercise: they must happen once,
// with the identity the project configured, whatever the agent decided to say
// that turn. So the runtime grows one verb for them.
//
// WHAT THIS IS NOT. It is not a general remote-execution surface. No transport
// exposes it — a caller that could name a container and a command would have
// arbitrary code execution inside another tenant's sandbox — and it takes a
// container id, not a session id, so reaching it at all means already holding
// the engine's own handle on a running container.

// ExecSpec is one command run inside a container that is already running.
//
// It carries no image, no mounts and no network: those are the LAUNCH
// configuration, they were measured when the container started
// (ContainerConfigDigest), and a command that could change them would be a
// second, unmeasured launch wearing an exec's clothes.
type ExecSpec struct {
	// Cmd is the argument vector, entry point first. It is executed
	// directly, never through a shell: a caller that wants shell semantics
	// asks for a shell by name.
	Cmd []string `json:"cmd"`

	// Env is added to the environment the container already has. It travels
	// in a private 0600 --env-file exactly as a launch environment does —
	// never as "-e KEY=VALUE" in the argument vector, where every local user
	// can read it out of /proc/<pid>/cmdline. See execruntime/env_file.go.
	Env map[string]string `json:"env,omitempty"`

	// WorkDir is the directory inside the CONTAINER the command runs in.
	// Empty takes the container's own working directory.
	WorkDir string `json:"work_dir,omitempty"`

	// Stdin is fed to the command. Empty leaves stdin closed, which is what
	// a non-interactive command should see.
	Stdin []byte `json:"-"`
}

// Validate checks that the ExecSpec names a command that can be run.
func (s *ExecSpec) Validate() error {
	if s == nil {
		return &InputValidationError{Field: "spec", Message: "cannot be nil"}
	}
	if len(s.Cmd) == 0 {
		return &InputValidationError{Field: "cmd", Message: "cannot be empty"}
	}
	if strings.TrimSpace(s.Cmd[0]) == "" {
		return &InputValidationError{Field: "cmd[0]", Message: "cannot be blank"}
	}
	return ValidateContainerEnv(s.Env)
}

// ExecResult is what one command did.
//
// A NON-ZERO ExitCode IS NOT AN ERROR. The command ran and answered; whether
// its answer is a failure is the caller's judgement, and callers routinely
// want the non-zero one — "git rev-parse --verify" answers a question by its
// exit status. An error from Exec means the command could not be run at all.
type ExecResult struct {
	// ExitCode is the command's exit status.
	ExitCode int `json:"exit_code"`

	// Stdout is everything the command wrote to standard output.
	Stdout string `json:"stdout,omitempty"`

	// Stderr is everything it wrote to standard error.
	//
	// Like CommandError.Output this is evidence, not a message: a build step
	// that echoes a token before dying puts that token here. Nothing renders
	// it into an error string; a caller with somewhere safe to put it asks
	// for it by name.
	Stderr string `json:"stderr,omitempty"`
}

// Succeeded reports whether the command exited zero.
func (r *ExecResult) Succeeded() bool { return r != nil && r.ExitCode == 0 }

// Output is the command's stdout with surrounding whitespace removed, which
// is what a caller reading a one-line answer (a SHA, a count) wants.
func (r *ExecResult) Output() string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Stdout)
}
