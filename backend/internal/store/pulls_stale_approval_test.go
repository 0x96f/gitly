package store_test

import (
	"context"
	"testing"

	"gitly/internal/store"
)

const (
	staleBaseSHA = "1111111111111111111111111111111111111111"
	staleSHAA    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	staleSHAB    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// staleFixture is a repo with require_approvals at 100%, an open PR by
// author at head staleSHAA, and the write collaborators rev1 and rev2
// requested as reviewers.
type staleFixture struct {
	st         *store.Store
	repo       *store.Repo
	pr         *store.PullRequest
	rev1, rev2 *store.User
}

func newStaleFixture(t *testing.T) *staleFixture {
	t.Helper()
	ctx := context.Background()
	st := newTestStore(t)
	owner := mustCreateUser(t, st, "owner", "owner@example.com", "Owner", "user")
	author := mustCreateUser(t, st, "author", "author@example.com", "Author", "user")
	rev1 := mustCreateUser(t, st, "rev1", "rev1@example.com", "Rev1", "user")
	rev2 := mustCreateUser(t, st, "rev2", "rev2@example.com", "Rev2", "user")
	repo, err := st.CreateRepo(ctx, owner.ID, "core", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []*store.User{rev1, rev2, author} {
		if _, _, err := st.UpsertCollaborator(ctx, repo.ID, u.ID, "write"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.UpdateRepo(ctx, repo.ID, nil, nil, nil, nil, nil, store.ApprovalSettingsUpdate{RequireApprovals: boolPtr(true), RequiredApprovalPct: intPtr(100)}); err != nil {
		t.Fatal(err)
	}
	pr, err := st.CreatePullRequest(ctx, repo.ID, author.ID, "T", "", "main", repo.ID, "feat", staleBaseSHA, staleSHAA, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{rev1.ID, rev2.ID}, owner.ID); err != nil {
		t.Fatal(err)
	}
	return &staleFixture{st: st, repo: repo, pr: pr, rev1: rev1, rev2: rev2}
}

func (f *staleFixture) review(t *testing.T, u *store.User, state, sha string) {
	t.Helper()
	if _, _, err := f.st.CreatePRReview(context.Background(), f.pr.ID, u.ID, state, "", sha, nil); err != nil {
		t.Fatalf("review %s %s: %v", u.Username, state, err)
	}
}

func (f *staleFixture) push(t *testing.T, sha string) {
	t.Helper()
	if err := f.st.UpdatePRSHAs(context.Background(), f.pr.ID, staleBaseSHA, sha); err != nil {
		t.Fatal(err)
	}
}

func (f *staleFixture) get(t *testing.T) *store.PullRequest {
	t.Helper()
	pr, _, _, _, err := f.st.GetPullRequest(context.Background(), f.repo.ID, f.pr.Number)
	if err != nil {
		t.Fatal(err)
	}
	return pr
}

func staleStates(pr *store.PullRequest) map[string]string {
	out := map[string]string{}
	for _, r := range pr.Reviewers {
		out[r.User.Username] = r.State
	}
	return out
}

func TestStaleApprovalDroppedAfterPush(t *testing.T) {
	f := newStaleFixture(t)
	f.review(t, f.rev1, "approved", staleSHAA)
	f.review(t, f.rev2, "approved", staleSHAA)
	if st := f.get(t).ApprovalStatus; !st.Satisfied || st.Approvals != 2 {
		t.Fatalf("before push: %+v", st)
	}

	f.push(t, staleSHAB)
	pr := f.get(t)
	if s := staleStates(pr); s["rev1"] != "pending" || s["rev2"] != "pending" {
		t.Fatalf("states after push: %+v", s)
	}
	if pr.ApprovalStatus.Satisfied || pr.ApprovalStatus.Approvals != 0 || pr.ApprovalStatus.Reason != "0 of 2 required approvals" {
		t.Fatalf("status after push: %+v", pr.ApprovalStatus)
	}
	if pr.ReviewsSummary.Approved != 0 || pr.ReviewsSummary.ChangesRequested != 0 {
		t.Fatalf("summary after push: %+v", pr.ReviewsSummary)
	}
	if st, err := f.st.PRApprovalStatus(context.Background(), f.repo.ID, f.pr.ID); err != nil || st.Satisfied {
		t.Fatalf("PRApprovalStatus after push: %+v %v", st, err)
	}

	// A comment at the new head does not revive the old approval.
	f.review(t, f.rev1, "commented", staleSHAB)
	if s := staleStates(f.get(t)); s["rev1"] != "pending" {
		t.Fatalf("comment revived approval: %+v", s)
	}

	// Re-approving at the new head counts again.
	f.review(t, f.rev1, "approved", staleSHAB)
	f.review(t, f.rev2, "approved", staleSHAB)
	pr = f.get(t)
	if s := staleStates(pr); s["rev1"] != "approved" || s["rev2"] != "approved" {
		t.Fatalf("states after re-approval: %+v", s)
	}
	if !pr.ApprovalStatus.Satisfied || pr.ReviewsSummary.Approved != 2 {
		t.Fatalf("status after re-approval: %+v %+v", pr.ApprovalStatus, pr.ReviewsSummary)
	}
}

func TestStaleChangesRequestedKeepsBlocking(t *testing.T) {
	f := newStaleFixture(t)
	f.review(t, f.rev1, "changes_requested", staleSHAA)
	f.review(t, f.rev2, "approved", staleSHAA)
	f.push(t, staleSHAB)
	f.review(t, f.rev2, "approved", staleSHAB)

	pr := f.get(t)
	if s := staleStates(pr); s["rev1"] != "changes_requested" || s["rev2"] != "approved" {
		t.Fatalf("states: %+v", s)
	}
	if pr.ApprovalStatus.Satisfied || pr.ApprovalStatus.Reason != "changes requested" || pr.ReviewsSummary.ChangesRequested != 1 {
		t.Fatalf("status: %+v %+v", pr.ApprovalStatus, pr.ReviewsSummary)
	}
}

// The latest verdict decides. A stale approval does not fall back to an
// earlier verdict, not even an earlier changes_requested.
func TestStaleApprovalDoesNotFallBack(t *testing.T) {
	f := newStaleFixture(t)
	f.review(t, f.rev1, "changes_requested", staleSHAA)
	f.review(t, f.rev1, "approved", staleSHAA)
	f.push(t, staleSHAB)
	if s := staleStates(f.get(t)); s["rev1"] != "pending" {
		t.Fatalf("rev1 state: %+v", s)
	}
}

// Hostile: an approval recorded with no commit SHA never counts, even when
// the stored head SHA is empty too.
func TestStaleApprovalWithoutCommitSHA(t *testing.T) {
	f := newStaleFixture(t)
	f.review(t, f.rev1, "approved", "")
	f.review(t, f.rev2, "approved", staleSHAA)
	if s := staleStates(f.get(t)); s["rev1"] != "pending" || s["rev2"] != "approved" {
		t.Fatalf("states: %+v", s)
	}

	f.push(t, "")
	st, err := f.st.PRApprovalStatusAt(context.Background(), f.repo.ID, f.pr.ID, "")
	if err != nil || st.Approvals != 0 || st.Satisfied {
		t.Fatalf("empty head: %+v %v", st, err)
	}
}

func TestStalePRApprovalStatusAt(t *testing.T) {
	ctx := context.Background()
	f := newStaleFixture(t)
	f.review(t, f.rev1, "approved", staleSHAA)
	f.review(t, f.rev2, "approved", staleSHAA)

	// Stored head is A, but the gate asks about B.
	st, err := f.st.PRApprovalStatusAt(ctx, f.repo.ID, f.pr.ID, staleSHAB)
	if err != nil || st.Satisfied || st.Approvals != 0 {
		t.Fatalf("at B: %+v %v", st, err)
	}
	st, err = f.st.PRApprovalStatusAt(ctx, f.repo.ID, f.pr.ID, staleSHAA)
	if err != nil || !st.Satisfied || st.Approvals != 2 {
		t.Fatalf("at A: %+v %v", st, err)
	}
	if _, err := f.st.PRApprovalStatusAt(ctx, f.repo.ID+100, f.pr.ID, staleSHAA); err != store.ErrNotFound {
		t.Fatalf("wrong repo: expected ErrNotFound, got %v", err)
	}
}
