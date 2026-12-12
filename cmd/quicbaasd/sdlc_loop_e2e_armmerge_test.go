//go:build integration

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

package main

import (
	"context"
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// ArmMerge refuses a moved head like e2eForge's MergePullRequest and
// otherwise arms nothing: the forge lands an armed pull request, so the fake
// never marks one merged (plan #2364 S3).
func (f *e2eForge) ArmMerge(_ context.Context, _ sdlc.RepoRef, number int, _ sdlc.MergeSpec, expectedHead string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pr, ok := f.prs[number]; ok && pr.HeadSHA != expectedHead {
		return &sdlc.HeadMovedError{Subject: strconv.Itoa(number), Reviewed: expectedHead, Current: pr.HeadSHA}
	}
	return nil
}

// DisarmMerge is idempotent and has nothing to undo.
func (f *e2eForge) DisarmMerge(context.Context, sdlc.RepoRef, int) error { return nil }
