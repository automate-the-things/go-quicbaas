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
	"errors"
	"slices"
	"testing"
)

const (
	armHead  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	armMoved = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// newArmRig is a bound project with open pull requests 41 (still on the
// armed head), 42 (pushed past it), 43 (merged) and 44 (closed); 45 does
// not exist.
func newArmRig() (*fakeForge, *ProjectBinding, []ArmedMerge) {
	forge := newFakeForge()
	forge.prs[41] = &ForgePullRequest{Number: 41, State: "open", HeadRef: "issue/41-a", BaseRef: "main", HeadSHA: armHead}
	forge.prs[42] = &ForgePullRequest{Number: 42, State: "open", HeadRef: "issue/42-b", BaseRef: "main", HeadSHA: armMoved}
	forge.prs[43] = &ForgePullRequest{Number: 43, State: "closed", Merged: true, MergeSHA: armMoved, HeadRef: "issue/43-c", BaseRef: "main", HeadSHA: armHead}
	forge.prs[44] = &ForgePullRequest{Number: 44, State: "closed", HeadRef: "issue/44-d", BaseRef: "main", HeadSHA: armMoved}
	armed := []ArmedMerge{{41, armHead}, {42, armHead}, {43, armHead}, {44, armHead}, {45, armHead}}
	return forge, testBinding(), armed
}

// TestReconcileMergeArming_DisarmsAMovedHeadWithoutAWebhook proves the poll
// alone disarms a pull request pushed past its armed head, keeps the one
// still on it, and drops the merged, closed and vanished ones untouched.
func TestReconcileMergeArming_DisarmsAMovedHeadWithoutAWebhook(t *testing.T) {
	forge, binding, armed := newArmRig()
	still, disarmed, err := ReconcileMergeArming(context.Background(), forge, binding, armed)
	if err != nil {
		t.Fatalf("ReconcileMergeArming: %v", err)
	}
	if !slices.Equal(disarmed, []int{42}) || !slices.Equal(forge.disarmed, []int{42}) {
		t.Errorf("disarmed = %v (forge saw %v), want only #42", disarmed, forge.disarmed)
	}
	if !slices.Equal(still, []ArmedMerge{{41, armHead}}) {
		t.Errorf("still = %v, want only #41 on its armed head", still)
	}

	// A second pass over what is left changes nothing.
	again, disarmed, err := ReconcileMergeArming(context.Background(), forge, binding, still)
	if err != nil || len(disarmed) != 0 || !slices.Equal(again, still) {
		t.Errorf("second pass = %v, %v, %v; want no change", again, disarmed, err)
	}
}

// TestReconcileMergeArming_KeepsWhatItCouldNotSettle proves a failed read
// or a failed disarm keeps the record for the next poll and reports the
// error, while the other records are still reconciled; and that a forge
// that cannot arm, or has lost the pull request, counts as disarmed.
func TestReconcileMergeArming_KeepsWhatItCouldNotSettle(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("forge down")

	forge, binding, armed := newArmRig()
	forge.getPRErrs = []error{boom}
	still, disarmed, err := ReconcileMergeArming(ctx, forge, binding, armed)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the failed read", err)
	}
	if !slices.Equal(still, []ArmedMerge{{41, armHead}}) || !slices.Equal(disarmed, []int{42}) {
		t.Errorf("still = %v, disarmed = %v; want #41 kept for its failed read and #42 disarmed", still, disarmed)
	}

	forge, binding, armed = newArmRig()
	forge.disarmErr = boom
	still, disarmed, err = ReconcileMergeArming(ctx, forge, binding, armed)
	if !errors.Is(err, boom) || len(disarmed) != 0 {
		t.Fatalf("err = %v, disarmed = %v; want the failed disarm and nothing disarmed", err, disarmed)
	}
	if !slices.Equal(still, []ArmedMerge{{41, armHead}, {42, armHead}}) {
		t.Errorf("still = %v, want #42 kept for the next poll", still)
	}

	for name, answer := range map[string]error{
		"unsupported": &ForgeUnsupportedError{Type: ForgeGitea, Capability: "merge arming"},
		"not found":   &NotFoundError{Entity: "pull request", ID: "42"},
	} {
		forge, binding, armed = newArmRig()
		forge.disarmErr = answer
		still, disarmed, err = ReconcileMergeArming(ctx, forge, binding, armed)
		if err != nil || !slices.Equal(disarmed, []int{42}) || !slices.Equal(still, []ArmedMerge{{41, armHead}}) {
			t.Errorf("%s: still = %v, disarmed = %v, err = %v; want #42 counted as disarmed", name, still, disarmed, err)
		}
	}

	forge, binding, _ = newArmRig()
	forge.getPRNil = true
	still, _, err = ReconcileMergeArming(ctx, forge, binding, []ArmedMerge{{42, armHead}})
	if err == nil || !slices.Equal(still, []ArmedMerge{{42, armHead}}) {
		t.Errorf("nil read: still = %v, err = %v; want the record kept and an error", still, err)
	}
}

// TestReconcileMergeArming_RefusesBadInput proves a missing forge or
// binding is refused, a record without a number or head is reported and
// dropped, and a cancelled context returns the unreconciled records.
func TestReconcileMergeArming_RefusesBadInput(t *testing.T) {
	forge, binding, armed := newArmRig()
	if _, _, err := ReconcileMergeArming(context.Background(), nil, binding, armed); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("nil forge err = %v, want ErrInvalidInput", err)
	}
	if _, _, err := ReconcileMergeArming(context.Background(), forge, nil, armed); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("nil binding err = %v, want ErrInvalidInput", err)
	}
	still, _, err := ReconcileMergeArming(context.Background(), forge, binding, []ArmedMerge{{0, armHead}, {42, " "}})
	if !errors.Is(err, ErrInvalidInput) || len(still) != 0 || len(forge.disarmed) != 0 {
		t.Errorf("bad records: still = %v, err = %v, disarmed = %v", still, err, forge.disarmed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	still, disarmed, err := ReconcileMergeArming(ctx, forge, binding, armed)
	if !errors.Is(err, context.Canceled) || len(disarmed) != 0 || !slices.Equal(still, armed) {
		t.Errorf("cancelled: still = %v, disarmed = %v, err = %v; want every record back", still, disarmed, err)
	}
}
