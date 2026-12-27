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

package fleet

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// failingPromptBackend answers every prompt with err.
type failingPromptBackend struct {
	*spawnBackend
	err error
}

func (b *failingPromptBackend) Prompt(
	context.Context, *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	return nil, b.err
}

// TestPrompt_OnlyAMissingProcessReadsAsANodeRestart: the node answers NotFound
// both for a session it has no process for and for a backend it does not run.
// Only the first means that a restart took the process; the second keeps the
// node's own words.
func TestPrompt_OnlyAMissingProcessReadsAsANodeRestart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		gone bool
	}{
		{"no process", &orchestration.SessionNotFoundError{SessionID: "ses-1"}, true},
		{"no backend", &SentinelDetailError{Sentinel: ErrRuntimeUnknownBackend, Detail: `"acp"`}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			remote, cleanup := newContractBoundary(t,
				&failingPromptBackend{spawnBackend: &spawnBackend{}, err: tc.err}, &orchestration.MountPolicy{}, nil, nil)
			defer cleanup()
			_, err := remote.Prompt(context.Background(),
				&orchestration.PromptRequest{SessionID: "ses-1", Prompt: "still there?"})
			if err == nil || errors.Is(err, orchestration.ErrSessionProcessGone) != tc.gone {
				t.Fatalf("Prompt = %v, want ErrSessionProcessGone: %v", err, tc.gone)
			}
			if !tc.gone && !strings.Contains(err.Error(), tc.err.Error()) {
				t.Fatalf("Prompt = %v, which does not say %q", err, tc.err)
			}
		})
	}
}
