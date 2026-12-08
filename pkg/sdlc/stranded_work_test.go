package sdlc

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeTrees maps commit SHAs to tree SHAs; a commit in fail errors.
type fakeTrees struct {
	trees map[string]string
	fail  map[string]error
	reads []string
}

func (f *fakeTrees) CommitTree(_ context.Context, _ RepoRef, sha string) (string, error) {
	f.reads = append(f.reads, sha)
	if err := f.fail[sha]; err != nil {
		return "", err
	}
	tree, ok := f.trees[sha]
	if !ok {
		return "", &NotFoundError{Entity: "commit", ID: sha}
	}
	return tree, nil
}

type recordingDeleter struct {
	deleted []string
	err     error
}

func (d *recordingDeleter) DeleteBranch(_ context.Context, _ RepoRef, branch string) error {
	d.deleted = append(d.deleted, branch)
	return d.err
}

func TestSF_MR_05_DetectStranded(t *testing.T) {
	repo := RepoRef{Owner: "acme", Repo: "api"}
	trees := &fakeTrees{
		trees: map[string]string{
			"tip1": "tree-a", "merge1": "tree-a", // squash of the tip: same tree
			"tip2": "tree-b", "merge2": "tree-a", // a commit after the pinned head
			"tipEmpty": "",
		},
		fail: map[string]error{"tipBad": errors.New("forge unavailable")},
	}
	cases := []struct {
		name       string
		tip, merge string
		landed     bool
		reason     string
	}{
		{name: "equal trees landed", tip: "tip1", merge: "merge1", landed: true},
		{name: "extra commit stranded", tip: "tip2", merge: "merge2", reason: "carries work"},
		{name: "branch tree read error stranded", tip: "tipBad", merge: "merge1", reason: "forge unavailable"},
		{name: "merge commit missing stranded", tip: "tip1", merge: "nosuch", reason: "could not be read"},
		{name: "empty tree stranded", tip: "tipEmpty", merge: "merge1", reason: "empty tree"},
		{name: "no branch tip stranded", tip: "", merge: "merge1", reason: "branch tip is not known"},
		{name: "no merge commit stranded", tip: "tip1", merge: "", reason: "merge commit is not known"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := DetectStranded(context.Background(), trees, repo, tc.tip, tc.merge)
			if err != nil {
				t.Fatalf("DetectStranded: %v", err)
			}
			if v.Landed != tc.landed {
				t.Fatalf("Landed = %v, want %v (%s)", v.Landed, tc.landed, v.Reason)
			}
			if v.Reason == "" || !strings.Contains(v.Reason, tc.reason) {
				t.Fatalf("Reason = %q, want it to mention %q", v.Reason, tc.reason)
			}
		})
	}
}

func TestSF_MR_05_DetectStrandedNoReader(t *testing.T) {
	v, err := DetectStranded(context.Background(), nil, RepoRef{}, "tip1", "merge1")
	if err != nil || v.Landed {
		t.Fatalf("verdict = %+v, err = %v; want stranded with no reader", v, err)
	}
}

func TestSF_MR_05_DetectStrandedCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	trees := &fakeTrees{fail: map[string]error{"tip1": context.Canceled}}
	v, err := DetectStranded(ctx, trees, RepoRef{}, "tip1", "merge1")
	if !errors.Is(err, context.Canceled) || v.Landed {
		t.Fatalf("verdict = %+v, err = %v; want the cancellation", v, err)
	}
}

func TestSF_MR_05_DeleteLandedBranch(t *testing.T) {
	repo := RepoRef{Owner: "acme", Repo: "api"}
	t.Run("landed deletes", func(t *testing.T) {
		d := &recordingDeleter{}
		if err := DeleteLandedBranch(context.Background(), d, repo, "row/1", StrandedVerdict{Landed: true}); err != nil {
			t.Fatalf("DeleteLandedBranch: %v", err)
		}
		if len(d.deleted) != 1 || d.deleted[0] != "row/1" {
			t.Fatalf("deleted %v, want [row/1]", d.deleted)
		}
	})
	t.Run("stranded keeps the branch", func(t *testing.T) {
		d := &recordingDeleter{}
		err := DeleteLandedBranch(context.Background(), d, repo, "row/2",
			StrandedVerdict{Reason: "the branch carries work the merge does not"})
		if !errors.Is(err, ErrBranchNotLanded) || !strings.Contains(err.Error(), "carries work") {
			t.Fatalf("err = %v, want ErrBranchNotLanded with the reason", err)
		}
		if len(d.deleted) != 0 {
			t.Fatalf("DeleteBranch called for a stranded branch: %v", d.deleted)
		}
	})
	t.Run("zero verdict keeps the branch", func(t *testing.T) {
		d := &recordingDeleter{}
		if err := DeleteLandedBranch(context.Background(), d, repo, "row/3", StrandedVerdict{}); !errors.Is(err, ErrBranchNotLanded) {
			t.Fatalf("err = %v, want ErrBranchNotLanded", err)
		}
		if len(d.deleted) != 0 {
			t.Fatalf("DeleteBranch called on a zero verdict: %v", d.deleted)
		}
	})
	t.Run("delete error returned", func(t *testing.T) {
		boom := errors.New("forge refused")
		d := &recordingDeleter{err: boom}
		if err := DeleteLandedBranch(context.Background(), d, repo, "row/4", StrandedVerdict{Landed: true}); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want the forge's error", err)
		}
	})
	t.Run("detector then guard", func(t *testing.T) {
		trees := &fakeTrees{trees: map[string]string{"tip": "tree-b", "merge": "tree-a"}}
		v, err := DetectStranded(context.Background(), trees, repo, "tip", "merge")
		if err != nil {
			t.Fatalf("DetectStranded: %v", err)
		}
		d := &recordingDeleter{}
		if err := DeleteLandedBranch(context.Background(), d, repo, "row/5", v); err == nil || len(d.deleted) != 0 {
			t.Fatalf("stranded branch deleted: err = %v, deleted = %v", err, d.deleted)
		}
	})
}
