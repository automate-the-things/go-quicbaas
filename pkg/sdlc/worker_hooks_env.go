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

package sdlc

import (
	"context"
	"encoding/json"

	softwarefactoryworker "github.com/jeremyhahn/go-quicbaas/deployments/agents/software-factory-worker"
)

// workerHooksEnv is the environment that hands this task's settings to the
// worker image's profile hooks, which refuse a violation at commit time. Only
// the ai-native profile has any. A setting the binding does not make is left
// out, and its hook then does nothing.
//
// A bug fix is read from the task's own issue, by the rule guardLockedTests
// uses. An issue that cannot be read fails the spawn: a worker told nothing
// would find out from the daemon's guard, a round later, that it changed a
// locked test.
//
// The hooks are the worker's early answer and never the proof. The daemon
// still judges what was pushed (guardPushedDiff, guardLockedTests).
func (s *runnerRun) workerHooksEnv(ctx context.Context) (map[string]string, error) {
	binding := s.attempt.binding
	if binding.Profile != ProfileAINative {
		return nil, nil
	}
	env := map[string]string{softwarefactoryworker.EnvHookBaseBranch: s.delivery.Base}
	for name, list := range map[string][]string{
		softwarefactoryworker.EnvHookProtectedPaths: ProtectedPaths(binding.Profile),
		softwarefactoryworker.EnvHookFormat:         binding.Hooks.Format,
		softwarefactoryworker.EnvHookLint:           binding.Hooks.Lint,
		softwarefactoryworker.EnvHookTestPaths:      binding.Hooks.TestPaths,
	} {
		if len(list) == 0 {
			continue
		}
		// JSON keeps any entry whole and the value on one line, which is all
		// an environment entry may be.
		value, err := json.Marshal(list)
		if err != nil {
			return nil, err
		}
		env[name] = string(value)
	}
	if len(binding.Hooks.BugLabels) == 0 || len(binding.Hooks.TestPaths) == 0 {
		return env, nil
	}
	issue, err := s.runner.hooks.loadIssue(ctx, s.attempt)
	if err != nil {
		return nil, err
	}
	if testsLocked(binding.Hooks, issue.Labels) {
		env[softwarefactoryworker.EnvHookBugFix] = softwarefactoryworker.HookBugFix
	}
	return env, nil
}
