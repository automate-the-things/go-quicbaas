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

package sdlc

import (
	"context"
	"strconv"
)

// The arm and disarm verbs of the test forges (plan #2364 S3). They live
// apart from the fakes' other methods so the slices that edit those files do
// not collide. Arming never marks a pull request merged: the forge, not
// ArmMerge, lands it.

// ArmMerge refuses a head that moved past the one named, like the real
// adapters, and otherwise arms nothing the fake tracks.
func (f *fakeForge) ArmMerge(_ context.Context, _ RepoRef, number int, _ MergeSpec, expectedHead string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pr, ok := f.prs[number]; ok && pr.HeadSHA != expectedHead {
		return &HeadMovedError{Subject: strconv.Itoa(number), Reviewed: shortSHA(expectedHead), Current: shortSHA(pr.HeadSHA)}
	}
	return nil
}

// DisarmMerge is idempotent and has nothing to undo; it records the pull
// request it was asked about so a test can see a push disarm it.
func (f *fakeForge) DisarmMerge(_ context.Context, _ RepoRef, number int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disarmed = append(f.disarmed, number)
	return f.disarmErr
}

func (s *stubForge) ArmMerge(context.Context, RepoRef, int, MergeSpec, string) error { return nil }
func (s *stubForge) DisarmMerge(context.Context, RepoRef, int) error                 { return nil }
