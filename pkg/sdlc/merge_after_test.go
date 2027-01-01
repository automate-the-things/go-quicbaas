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
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	afterPull   = 12
	afterBranch = "row-12"
	afterHead   = "aaaa000000000000000000000000000000000000"
	afterMerge  = "bbbb000000000000000000000000000000000000"
	afterMain   = "cccc000000000000000000000000000000000000"
	afterFile   = "kept.go"
)

// errAfterStopped is what every write answers once a pass was stopped.
var errAfterStopped = errors.New("the pass was stopped here")

// afterWrites counts the writes of a pass, and refuses each one past limit;
// limit below zero lets every write through.
type afterWrites struct {
	limit int
	done  []string
}

// do runs one write under the limit.
func (w *afterWrites) do(name string, write func() error) error {
	if w.limit >= 0 && len(w.done) >= w.limit {
		return errAfterStopped
	}
	w.done = append(w.done, name)
	return write()
}

// afterForge is the fake forge with a tree for each commit and its writes
// counted.
type afterForge struct {
	*fakeForge
	writes *afterWrites

	// trees are the root listings of the commits.
	trees map[string][]ForgeFile

	// ignoreClose makes CloseIssue succeed and close nothing.
	ignoreClose bool
}

func (f *afterForge) RepoFiles(_ context.Context, _ RepoRef, ref, dir string) ([]ForgeFile, error) {
	if dir != "" {
		return nil, nil
	}
	return f.trees[ref], nil
}

func (f *afterForge) DeleteBranch(ctx context.Context, repo RepoRef, name string) error {
	return f.writes.do("DeleteBranch", func() error { return f.fakeForge.DeleteBranch(ctx, repo, name) })
}

func (f *afterForge) CommentOnIssue(ctx context.Context, repo RepoRef, number int, body string) (comment *ForgeComment, err error) {
	err = f.writes.do("CommentOnIssue", func() error {
		comment, err = f.fakeForge.CommentOnIssue(ctx, repo, number, body)
		return err
	})
	return comment, err
}

func (f *afterForge) CommentOnPullRequest(ctx context.Context, repo RepoRef, number int, body string) (comment *ForgeComment, err error) {
	err = f.writes.do("CommentOnPullRequest", func() error {
		comment, err = f.fakeForge.CommentOnPullRequest(ctx, repo, number, body)
		return err
	})
	return comment, err
}

func (f *afterForge) CloseIssue(ctx context.Context, repo RepoRef, number int) error {
	return f.writes.do("CloseIssue", func() error {
		if f.ignoreClose {
			return nil
		}
		return f.fakeForge.CloseIssue(ctx, repo, number)
	})
}

func (f *afterForge) AddIssueLabels(ctx context.Context, repo RepoRef, number int, labels []string) error {
	return f.writes.do("AddIssueLabels", func() error { return f.fakeForge.AddIssueLabels(ctx, repo, number, labels) })
}

func (f *afterForge) RemoveIssueLabel(ctx context.Context, repo RepoRef, number int, label string) error {
	return f.writes.do("RemoveIssueLabel", func() error { return f.fakeForge.RemoveIssueLabel(ctx, repo, number, label) })
}

// afterStore is the store with the step's writes counted.
type afterStore struct {
	*Store
	writes *afterWrites

	// beforeDelete, when set, runs before a record is deleted.
	beforeDelete func()
}

func (s *afterStore) SaveMainHealth(ctx context.Context, tenantID string, health *MainHealth) error {
	return s.writes.do("SaveMainHealth", func() error { return s.Store.SaveMainHealth(ctx, tenantID, health) })
}

func (s *afterStore) DeleteMergeRecord(ctx context.Context, tenantID string, record *MergeRecord) error {
	return s.writes.do("DeleteMergeRecord", func() error {
		if s.beforeDelete != nil {
			s.beforeDelete()
		}
		return s.Store.DeleteMergeRecord(ctx, tenantID, record)
	})
}

// afterRig is one project with the merged pull request afterPull, which closes
// issues 25 and 26. The forge closed 25 and left 26 open; both carry the
// claim, the branch stands at the merged head, and nothing was lost.
type afterRig struct {
	t      *testing.T
	forge  *afterForge
	store  *afterStore
	writes *afterWrites
	step   MergeAfterStep
}

func newAfterRig(t *testing.T) *afterRig {
	t.Helper()
	writes := &afterWrites{limit: -1}
	fake := newFakeForge()
	fake.onlyKnownBranches = true
	fake.branchSHA = afterMain
	fake.branches = map[string]string{}
	rig := &afterRig{
		t: t, writes: writes,
		forge: &afterForge{fakeForge: fake, writes: writes, trees: map[string][]ForgeFile{
			afterHead:  {{Path: afterFile, Name: afterFile, ID: "blob-1"}},
			afterMerge: {{Path: afterFile, Name: afterFile, ID: "blob-1"}},
		}},
		store: &afterStore{Store: newTestStore(t), writes: writes},
	}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	rig.step = MergeAfterStep{
		TenantID: testTenant, Binding: testBinding(), Forge: rig.forge, Store: rig.store, DefaultBranch: "main",
		Now: func() time.Time {
			now = now.Add(time.Minute)
			return now
		},
	}
	fake.putIssue(25, "first", "factory:in-progress").State = "closed"
	fake.putIssue(26, "second", "factory:in-progress")
	rig.addPull(afterPull, afterBranch, "Closes #25\nCloses #26")
	return rig
}

// addPull seeds a merged pull request with its branch, its changed file and
// its armed merge record.
func (r *afterRig) addPull(number int, branch, body string) *ForgePullRequest {
	r.t.Helper()
	pull := &ForgePullRequest{
		Number: number, Title: "A change", Body: body, State: "closed", Merged: true,
		BaseRef: "main", HeadRef: branch, HeadSHA: afterHead, HeadRepo: testRepoRef, MergeSHA: afterMerge,
		URL: "http://forge.test/acme/api/pulls/" + strconv.Itoa(number),
	}
	r.forge.prs[number] = pull
	r.forge.branches[branch] = afterHead
	r.forge.files[number] = []ForgeChangedFile{{Path: afterFile, Status: "modified"}}
	record := &MergeRecord{ProjectID: testProject, Number: number, Head: afterHead, Branch: branch}
	if err := r.store.SaveArmedMerge(context.Background(), testTenant, record); err != nil {
		r.t.Fatalf("SaveArmedMerge: %v", err)
	}
	return pull
}

// loseWork makes the merge commit hold another version of the file.
func (r *afterRig) loseWork() {
	r.forge.trees[afterMerge] = []ForgeFile{{Path: afterFile, Name: afterFile, ID: "blob-0"}}
}

// run does one pass that must succeed, finishing with the pull requests want.
func (r *afterRig) run(want ...int) {
	r.t.Helper()
	finished, err := r.step.Run(context.Background())
	if err != nil {
		r.t.Fatalf("Run: %v", err)
	}
	if !reflect.DeepEqual(finished, want) {
		r.t.Fatalf("finished = %v, want %v", finished, want)
	}
}

// runFails does one pass that must finish with no pull request and fail with
// target.
func (r *afterRig) runFails(target error) error {
	r.t.Helper()
	finished, err := r.step.Run(context.Background())
	if !errors.Is(err, target) {
		r.t.Fatalf("Run error = %v, want %v", err, target)
	}
	if len(finished) != 0 {
		r.t.Fatalf("finished = %v, want none", finished)
	}
	return err
}

// records are the numbers of the merge records left.
func (r *afterRig) records() []int {
	r.t.Helper()
	records, err := r.store.ListMergeRecords(context.Background(), testTenant, testProject)
	if err != nil {
		r.t.Fatalf("ListMergeRecords: %v", err)
	}
	numbers := []int{}
	for _, record := range records {
		numbers = append(numbers, record.Number)
	}
	return numbers
}

func (r *afterRig) wantRecords(want ...int) {
	r.t.Helper()
	if got := r.records(); !reflect.DeepEqual(got, append([]int{}, want...)) {
		r.t.Errorf("merge records = %v, want %v", got, want)
	}
}

func (r *afterRig) wantBranch(kept bool) {
	r.t.Helper()
	if _, stands := r.forge.branches[afterBranch]; stands != kept {
		r.t.Errorf("branch stands = %v, want %v (deleted: %v)", stands, kept, r.forge.deletedBranches)
	}
}

func (r *afterRig) wantLabels(number int, want ...string) {
	r.t.Helper()
	if got := r.forge.issueLabels(number); !reflect.DeepEqual(got, want) {
		r.t.Errorf("issue %d labels = %v, want %v", number, got, want)
	}
}

// wantSettled asserts everything a finished merge leaves behind.
func (r *afterRig) wantSettled() {
	r.t.Helper()
	health, err := r.store.GetMainHealth(context.Background(), testTenant, testProject)
	if err != nil {
		r.t.Fatalf("GetMainHealth: %v", err)
	}
	if health.HeadSHA != afterMain {
		r.t.Errorf("recorded head of main = %q, want %q", health.HeadSHA, afterMain)
	}
	r.wantBranch(false)
	for _, number := range []int{25, 26} {
		if state := r.forge.issues[number].State; state != "closed" {
			r.t.Errorf("issue %d is %q, want closed", number, state)
		}
		r.wantLabels(number, "factory:merged")
	}
	if got := issueClosedComments(r.forge.fakeForge, 25); len(got) != 0 {
		r.t.Errorf("issue 25 was closed by the forge, yet carries %q", got)
	}
	if got := issueClosedComments(r.forge.fakeForge, 26); len(got) != 1 {
		r.t.Errorf("issue 26 carries %d closing comments, want 1", len(got))
	}
	r.wantRecords()
}

func TestSF_MR_03_MergeAfterStep_RecordsTheNewHeadOfMain(t *testing.T) {
	rig := newAfterRig(t)
	rig.run(afterPull)
	health, err := rig.store.GetMainHealth(context.Background(), testTenant, testProject)
	if err != nil {
		t.Fatalf("GetMainHealth: %v", err)
	}
	if health.Branch != "main" || health.HeadSHA != afterMain {
		t.Errorf("recorded %q at %q, want main at %q", health.Branch, health.HeadSHA, afterMain)
	}
	if first := rig.writes.done[0]; first != "SaveMainHealth" {
		t.Errorf("first write = %s, want SaveMainHealth", first)
	}
}

func TestMergeAfterStep_AnUnreadableMainStopsTheRecord(t *testing.T) {
	rig := newAfterRig(t)
	rig.forge.getBranchErr = errAfterStopped
	rig.runFails(errAfterStopped)
	if len(rig.writes.done) != 0 {
		t.Errorf("writes = %v, want none", rig.writes.done)
	}
	rig.wantRecords(afterPull)
}

func TestSF_MR_05_MergeAfterStep_DeletesTheBranchOnACleanCheck(t *testing.T) {
	rig := newAfterRig(t)
	rig.run(afterPull)
	if got := rig.forge.deletedBranches; !reflect.DeepEqual(got, []string{afterBranch}) {
		t.Errorf("deleted branches = %v, want %s", got, afterBranch)
	}
	if got := rig.forge.commentsOn(afterPull); len(got) != 0 {
		t.Errorf("a clean merge was commented on: %+v", got)
	}
	rig.wantSettled()
}

func TestSF_MR_05_MergeAfterStep_AFindKeepsTheBranchAndCommentsOnce(t *testing.T) {
	rig := newAfterRig(t)
	rig.loseWork()
	for range 3 {
		err := rig.runFails(ErrLostWorkFound)
		var found *LostWorkFoundError
		if !errors.As(err, &found) || found.Branch != afterBranch || len(found.Finds) != 1 || found.Finds[0].Path != afterFile {
			t.Fatalf("Run error = %#v, want the find on %s", err, afterFile)
		}
		var after *MergeAfterError
		if !errors.As(err, &after) || after.Subject != "acme/api#12" {
			t.Fatalf("Run error = %v, want it to name acme/api#12", err)
		}
	}
	rig.wantBranch(true)
	rig.wantRecords(afterPull)
	comments := rig.forge.commentsOn(afterPull)
	if len(comments) != 1 {
		t.Fatalf("the pull request carries %d comments, want 1", len(comments))
	}
	for _, want := range []string{lostWorkMarker, shortSHA(afterMerge), `differs "kept.go"`} {
		if !strings.Contains(comments[0].Body, want) {
			t.Errorf("comment %q does not hold %q", comments[0].Body, want)
		}
	}
	if len(rig.forge.pullRequestDiscussions) == 0 || len(rig.forge.issueDiscussions) != 0 {
		t.Errorf("discussions: pull request %v, issue %v; want only the pull request's",
			rig.forge.pullRequestDiscussions, rig.forge.issueDiscussions)
	}

	// It ends when the branch is gone.
	delete(rig.forge.branches, afterBranch)
	rig.run(afterPull)
	rig.wantSettled()
}

func TestSF_MR_05_MergeAfterStep_AFindReopensNoIssue(t *testing.T) {
	rig := newAfterRig(t)
	rig.loseWork()
	rig.runFails(ErrLostWorkFound)
	for number, want := range map[int]string{25: "closed", 26: "open"} {
		if state := rig.forge.issues[number].State; state != want {
			t.Errorf("issue %d is %q, want %q as before the pass", number, state, want)
		}
		rig.wantLabels(number, "factory:in-progress")
	}
}

func TestMergeAfterStep_AFindWhoseCommentFailsIsCommentedOnTheNextPass(t *testing.T) {
	rig := newAfterRig(t)
	rig.loseWork()
	rig.forge.commentErr = errAfterStopped
	if err := rig.runFails(ErrLostWorkFound); !errors.Is(err, errAfterStopped) {
		t.Errorf("Run error = %v, want the failed comment as well", err)
	}
	rig.forge.commentErr = nil
	rig.runFails(ErrLostWorkFound)
	if got := rig.forge.commentsOn(afterPull); len(got) != 1 {
		t.Errorf("the pull request carries %d comments, want 1", len(got))
	}
}

func TestLostWorkComment_BoundsAndQuotesThePaths(t *testing.T) {
	hostile := "a\n```\n@someone"
	finds := []LostWork{{Path: hostile, Kind: LostWorkMissing}}
	for i := range 2000 {
		finds = append(finds, LostWork{Path: "dir/file-" + strconv.Itoa(i), Kind: LostWorkMissing})
	}
	body := lostWorkComment(&ForgePullRequest{Number: afterPull, HeadSHA: afterHead, MergeSHA: afterMerge}, finds)
	if len(body) > lostWorkListingBytes+1024 {
		t.Errorf("the comment is %d bytes", len(body))
	}
	if !strings.Contains(body, strconv.Quote(hostile)) || strings.Contains(body, hostile) {
		t.Errorf("the path is not quoted: %q", body[:400])
	}
	if !strings.Contains(body, "more path(s) are not listed") {
		t.Error("the comment does not say that paths were left out")
	}
}

func TestSF_MR_05_MergeAfterStep_AForkBranchIsLeftAlone(t *testing.T) {
	rig := newAfterRig(t)
	rig.forge.prs[afterPull].HeadRepo = RepoRef{Owner: "someone", Repo: "api"}
	rig.loseWork()
	rig.run(afterPull)
	rig.wantBranch(true)
	rig.wantRecords()
	rig.wantLabels(26, "factory:merged")
}

func TestMergeAfterStep_ABranchThatMovedOnIsLeftAlone(t *testing.T) {
	rig := newAfterRig(t)
	rig.forge.branches[afterBranch] = "dddd000000000000000000000000000000000000"
	rig.run(afterPull)
	rig.wantBranch(true)
	rig.wantRecords()
	rig.wantLabels(26, "factory:merged")
}

func TestMergeAfterStep_AnUndecidedCheckKeepsTheBranchAndTheRecord(t *testing.T) {
	cases := map[string]func(*afterRig){
		"the forge lists no changed file": func(r *afterRig) { r.forge.files[afterPull] = nil },
		"the merge commit is not named":   func(r *afterRig) { r.forge.prs[afterPull].MergeSHA = "" },
		"the head is not named":           func(r *afterRig) { r.forge.prs[afterPull].HeadSHA = "" },
	}
	for name, doubt := range cases {
		t.Run(name, func(t *testing.T) {
			rig := newAfterRig(t)
			doubt(rig)
			_, err := rig.step.Run(context.Background())
			var undecided *LostWorkUndecidedError
			if !errors.As(err, &undecided) {
				t.Fatalf("Run error = %v, want a LostWorkUndecidedError", err)
			}
			rig.wantBranch(true)
			rig.wantRecords(afterPull)
			rig.wantLabels(25, "factory:in-progress")
			if got := rig.forge.commentsOn(afterPull); len(got) != 0 {
				t.Errorf("a doubt was commented on: %+v", got)
			}
		})
	}
}

func TestMergeAfterStep_AFailedCheckKeepsTheBranchAndTheRecord(t *testing.T) {
	rig := newAfterRig(t)
	rig.forge.listFilesErr = errAfterStopped
	rig.runFails(errAfterStopped)
	rig.wantBranch(true)
	rig.wantRecords(afterPull)
}

func TestSF_MR_06_MergeAfterStep_ClosesAnIssueTheForgeLeftOpen(t *testing.T) {
	rig := newAfterRig(t)
	rig.run(afterPull)
	if got := rig.forge.closed; !reflect.DeepEqual(got, []int{26}) {
		t.Errorf("closed issues = %v, want only 26", got)
	}
	comments := issueClosedComments(rig.forge.fakeForge, 26)
	if len(comments) != 1 {
		t.Fatalf("issue 26 carries %d closing comments, want 1", len(comments))
	}
	for _, want := range []string{"#12", shortSHA(afterMerge)} {
		if !strings.Contains(comments[0], want) {
			t.Errorf("comment %q does not name %s", comments[0], want)
		}
	}
}

func TestSF_MR_06_MergeAfterStep_ClosesAnIssueNamedInTheTitleOrByItsAddress(t *testing.T) {
	rig := newAfterRig(t)
	pull := rig.forge.prs[afterPull]
	pull.Title = "Fixes #25"
	pull.Body = "Closes http://forge.test/acme/api/issues/26"
	rig.run(afterPull)
	rig.wantSettled()
}

func TestSF_MR_06_MergeAfterStep_ClaimIsReleasedWhenEveryIssueIsClosed(t *testing.T) {
	cases := map[string]struct {
		hold, free func(*afterRig)
	}{
		"the close fails": {
			hold: func(r *afterRig) { r.forge.closeIssueErr = errAfterStopped },
			free: func(r *afterRig) { r.forge.closeIssueErr = nil },
		},
		"the close does nothing": {
			hold: func(r *afterRig) { r.forge.ignoreClose = true },
			free: func(r *afterRig) { r.forge.ignoreClose = false },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rig := newAfterRig(t)
			tc.hold(rig)
			for range 2 {
				finished, err := rig.step.Run(context.Background())
				if err == nil || len(finished) != 0 {
					t.Fatalf("Run = %v, %v; want the open issue reported", finished, err)
				}
				rig.wantLabels(25, "factory:in-progress")
				rig.wantLabels(26, "factory:in-progress")
				rig.wantRecords(afterPull)
			}
			tc.free(rig)
			rig.run(afterPull)
			rig.wantSettled()
		})
	}
}

// GitHub and Gitea number pull requests and issues in one sequence and answer
// a pull request on the issue route; closing that would close a pull request.
func TestMergeAfterStep_AClosingWordOnAPullRequestClosesNothing(t *testing.T) {
	rig := newAfterRig(t)
	rig.forge.putIssue(40, "an open pull request").URL = "http://forge.test/acme/api/pulls/40"
	rig.forge.prs[afterPull].Body += "\nCloses #40"
	rig.run(afterPull)
	if state := rig.forge.issues[40].State; state != "open" {
		t.Errorf("pull request 40 is %q, want open", state)
	}
	if got := rig.forge.issueLabels(40); len(got) != 0 {
		t.Errorf("pull request 40 carries %v", got)
	}
	rig.wantSettled()
}

func TestMergeAfterStep_ASecondRunChangesNothing(t *testing.T) {
	rig := newAfterRig(t)
	rig.run(afterPull)
	rig.wantSettled()
	before := len(rig.writes.done)
	rig.run()
	if extra := rig.writes.done[before:]; len(extra) != 0 {
		t.Errorf("the second pass wrote %v", extra)
	}
	rig.wantSettled()
}

// Every write of a pass is a place it can stop. Whatever was done before the
// stop, the next pass leaves what an undisturbed one leaves.
func TestMergeAfterStep_APassStoppedAfterAnyActIsFinishedByTheNext(t *testing.T) {
	whole := newAfterRig(t)
	whole.run(afterPull)
	acts := whole.writes.done
	for _, want := range []string{"SaveMainHealth", "DeleteBranch", "CommentOnIssue", "CloseIssue", "AddIssueLabels",
		"RemoveIssueLabel", "DeleteMergeRecord"} {
		if !strings.Contains(strings.Join(acts, " "), want) {
			t.Fatalf("a whole pass wrote %v, without %s", acts, want)
		}
	}
	for stop := range acts {
		name := "before any act"
		if stop > 0 {
			name = "after " + strconv.Itoa(stop) + " " + acts[stop-1]
		}
		t.Run(name, func(t *testing.T) {
			rig := newAfterRig(t)
			rig.writes.limit = stop
			rig.runFails(errAfterStopped)
			rig.wantRecords(afterPull)
			rig.writes.limit = -1
			rig.run(afterPull)
			rig.wantSettled()
		})
	}
}

func TestMergeAfterStep_AClosedUnmergedPullDropsItsRecord(t *testing.T) {
	rig := newAfterRig(t)
	rig.forge.prs[afterPull].Merged = false
	rig.run(afterPull)
	if got := rig.writes.done; !reflect.DeepEqual(got, []string{"DeleteMergeRecord"}) {
		t.Errorf("writes = %v, want only the record's deletion", got)
	}
	rig.wantBranch(true)
	rig.wantRecords()
}

func TestMergeAfterStep_AnOpenPullIsLeftAlone(t *testing.T) {
	rig := newAfterRig(t)
	rig.forge.prs[afterPull].Merged = false
	rig.forge.prs[afterPull].State = "open"
	rig.run()
	if got := rig.writes.done; len(got) != 0 {
		t.Errorf("writes = %v, want none", got)
	}
	rig.wantRecords(afterPull)
}

func TestMergeAfterStep_ARecordWrittenSinceStaysForTheNextPass(t *testing.T) {
	rig := newAfterRig(t)
	rig.store.beforeDelete = func() {
		rig.store.beforeDelete = nil
		records, err := rig.store.ListMergeRecords(context.Background(), testTenant, testProject)
		if err != nil || len(records) != 1 {
			t.Fatalf("ListMergeRecords = %v, %v", records, err)
		}
		if err := rig.store.SaveArmedMerge(context.Background(), testTenant, records[0]); err != nil {
			t.Fatalf("SaveArmedMerge: %v", err)
		}
	}
	rig.run()
	rig.wantRecords(afterPull)
	rig.run(afterPull)
	rig.wantSettled()
}

func TestMergeAfterStep_OneFailureDoesNotStopTheOthers(t *testing.T) {
	rig := newAfterRig(t)
	rig.forge.putIssue(27, "third", "factory:in-progress")
	rig.addPull(13, "row-13", "Closes #27")
	rig.addPull(14, "row-14", "No issue.")
	rig.forge.files[afterPull] = nil
	delete(rig.forge.prs, 14)

	finished, err := rig.step.Run(context.Background())
	if !reflect.DeepEqual(finished, []int{13}) {
		t.Errorf("finished = %v, want 13", finished)
	}
	var undecided *LostWorkUndecidedError
	if !errors.As(err, &undecided) || !errors.Is(err, ErrNotFound) {
		t.Fatalf("Run error = %v, want both failures", err)
	}
	for _, subject := range []string{"acme/api#12", "acme/api#14"} {
		if !strings.Contains(err.Error(), subject) {
			t.Errorf("Run error %q does not name %s", err, subject)
		}
	}
	rig.wantLabels(27, "factory:merged")
	rig.wantRecords(afterPull, 14)
}

func TestMergeAfterStep_ACancelledPassVisitsNothing(t *testing.T) {
	rig := newAfterRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := rig.step.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Run error = %v, want context.Canceled", err)
	}
	if len(rig.writes.done) != 0 {
		t.Errorf("writes = %v, want none", rig.writes.done)
	}
}

func TestMergeAfterStep_RefusesAMissingCollaborator(t *testing.T) {
	cases := map[string]func(*MergeAfterStep){
		"binding": func(s *MergeAfterStep) { s.Binding = nil },
		"forge":   func(s *MergeAfterStep) { s.Forge = nil },
		"store":   func(s *MergeAfterStep) { s.Store = nil },
	}
	for field, drop := range cases {
		t.Run(field, func(t *testing.T) {
			step := newAfterRig(t).step
			drop(&step)
			_, err := step.Run(context.Background())
			var invalid *InvalidInputError
			if !errors.As(err, &invalid) || invalid.Field != field {
				t.Errorf("Run error = %v, want an InvalidInputError on %s", err, field)
			}
		})
	}
}
