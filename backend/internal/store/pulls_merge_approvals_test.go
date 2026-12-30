package store_test

import (
	"context"
	"errors"
	"testing"

	"gitly/internal/store"
)

const (
	mergeBaseSHA  = "1111111111111111111111111111111111111111"
	mergeHeadA    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	mergeHeadB    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	mergeCommitOK = "cccccccccccccccccccccccccccccccccccccccc"
)

type mergeApprovalFixture struct {
	st     *store.Store
	owner  *store.User
	author *store.User
	writer *store.User
	repo   *store.Repo
}

func newMergeApprovalFixture(t *testing.T, settings store.ApprovalSettingsUpdate) *mergeApprovalFixture {
	t.Helper()
	ctx := context.Background()
	st := newTestStore(t)
	owner := mustCreateUser(t, st, "owner", "owner@example.com", "Owner", "user")
	author := mustCreateUser(t, st, "author", "author@example.com", "Author", "user")
	writer := mustCreateUser(t, st, "writer", "writer@example.com", "Writer", "user")
	repo, err := st.CreateRepo(ctx, owner.ID, "core", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}
	for _, u := range []*store.User{author, writer} {
		if _, _, err := st.UpsertCollaborator(ctx, repo.ID, u.ID, "write"); err != nil {
			t.Fatalf("add collaborator %s: %v", u.Username, err)
		}
	}
	repo, err = st.UpdateRepo(ctx, repo.ID, nil, nil, nil, nil, nil, settings)
	if err != nil {
		t.Fatalf("update approval settings: %v", err)
	}
	return &mergeApprovalFixture{st: st, owner: owner, author: author, writer: writer, repo: repo}
}

func (f *mergeApprovalFixture) newPR(t *testing.T, branch, headSHA string) *store.PullRequest {
	t.Helper()
	pr, err := f.st.CreatePullRequest(context.Background(), f.repo.ID, f.author.ID, "PR "+branch, "", "main", f.repo.ID, branch, mergeBaseSHA, headSHA, nil, nil)
	if err != nil {
		t.Fatalf("create pr %s: %v", branch, err)
	}
	return pr
}

func (f *mergeApprovalFixture) assertPROpen(t *testing.T, pr *store.PullRequest) {
	t.Helper()
	got, _, _, _, err := f.st.GetPullRequest(context.Background(), f.repo.ID, pr.Number)
	if err != nil {
		t.Fatalf("get pr: %v", err)
	}
	if got.State != "open" || got.MergeCommitSHA != nil {
		t.Fatalf("expected PR #%d to remain open, got state=%q merge_sha=%v", pr.Number, got.State, got.MergeCommitSHA)
	}
}

func failIfApplyCalled(t *testing.T) func() error {
	t.Helper()
	return func() error {
		t.Fatalf("apply should not have been called")
		return nil
	}
}

func TestMarkPullRequestMergedThenBlocksUnmetApprovals(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name       string
		setup      func(t *testing.T, f *mergeApprovalFixture, pr *store.PullRequest)
		headSHA    string
		wantReason string
	}{
		{
			name:       "no reviewers requested",
			setup:      func(t *testing.T, f *mergeApprovalFixture, pr *store.PullRequest) {},
			headSHA:    mergeHeadA,
			wantReason: "no reviewers requested",
		},
		{
			name: "pending reviewer",
			setup: func(t *testing.T, f *mergeApprovalFixture, pr *store.PullRequest) {
				if _, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, pr.ID, []int64{f.writer.ID}, f.owner.ID); err != nil {
					t.Fatal(err)
				}
			},
			headSHA:    mergeHeadA,
			wantReason: "0 of 1 required approvals",
		},
		{
			name: "changes requested",
			setup: func(t *testing.T, f *mergeApprovalFixture, pr *store.PullRequest) {
				if _, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, pr.ID, []int64{f.writer.ID}, f.owner.ID); err != nil {
					t.Fatal(err)
				}
				if _, _, err := f.st.CreatePRReview(ctx, pr.ID, f.writer.ID, "changes_requested", "fix it", mergeHeadA, nil); err != nil {
					t.Fatal(err)
				}
			},
			headSHA:    mergeHeadA,
			wantReason: "changes requested",
		},
		{
			name: "stale approval on older commit",
			setup: func(t *testing.T, f *mergeApprovalFixture, pr *store.PullRequest) {
				if _, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, pr.ID, []int64{f.writer.ID}, f.owner.ID); err != nil {
					t.Fatal(err)
				}
				if _, _, err := f.st.CreatePRReview(ctx, pr.ID, f.writer.ID, "approved", "lgtm", mergeHeadA, nil); err != nil {
					t.Fatal(err)
				}
				if err := f.st.UpdatePRSHAs(ctx, pr.ID, mergeBaseSHA, mergeHeadB); err != nil {
					t.Fatal(err)
				}
			},
			headSHA:    mergeHeadB,
			wantReason: "0 of 1 required approvals",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMergeApprovalFixture(t, store.ApprovalSettingsUpdate{
				RequireApprovals:    boolPtr(true),
				RequiredApprovalPct: intPtr(100),
			})
			pr := f.newPR(t, "feat", mergeHeadA)
			tc.setup(t, f, pr)

			_, bypassReason, err := f.st.MarkPullRequestMergedThen(ctx, pr.ID, f.owner.ID, store.PRMergeInput{
				HeadSHA:  tc.headSHA,
				MergeSHA: mergeCommitOK,
				Strategy: "merge",
			}, failIfApplyCalled(t))
			wantErr := store.ErrConflict.Error() + ": " + tc.wantReason
			if !errors.Is(err, store.ErrConflict) || err.Error() != wantErr {
				t.Fatalf("err = %v, want %q", err, wantErr)
			}
			if bypassReason != "" {
				t.Fatalf("bypassReason = %q, want empty", bypassReason)
			}
			f.assertPROpen(t, pr)
		})
	}
}

// Hostile: empty HeadSHA with an approval recorded with commit_sha = "" must
// fail closed and never call apply.
func TestMarkPullRequestMergedThenEmptyHeadSHAFailsClosed(t *testing.T) {
	ctx := context.Background()
	f := newMergeApprovalFixture(t, store.ApprovalSettingsUpdate{
		RequireApprovals:    boolPtr(true),
		RequiredApprovalPct: intPtr(100),
	})
	pr := f.newPR(t, "feat-empty", "")
	if _, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, pr.ID, []int64{f.writer.ID}, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.CreatePRReview(ctx, pr.ID, f.writer.ID, "approved", "lgtm", "", nil); err != nil {
		t.Fatal(err)
	}

	_, bypassReason, err := f.st.MarkPullRequestMergedThen(ctx, pr.ID, f.owner.ID, store.PRMergeInput{
		HeadSHA:  "",
		MergeSHA: mergeCommitOK,
		Strategy: "merge",
	}, failIfApplyCalled(t))
	wantErr := store.ErrConflict.Error() + ": 0 of 1 required approvals"
	if !errors.Is(err, store.ErrConflict) || err.Error() != wantErr {
		t.Fatalf("err = %v, want %q", err, wantErr)
	}
	if bypassReason != "" {
		t.Fatalf("bypassReason = %q, want empty", bypassReason)
	}
	f.assertPROpen(t, pr)
}

func TestMarkPullRequestMergedThenBypassPermissionsAndRecording(t *testing.T) {
	ctx := context.Background()

	t.Run("non-owner writer cannot bypass unmet approvals", func(t *testing.T) {
		f := newMergeApprovalFixture(t, store.ApprovalSettingsUpdate{
			RequireApprovals:     boolPtr(true),
			RequiredApprovalPct:  intPtr(100),
			RecordApprovalBypass: boolPtr(true),
		})
		pr := f.newPR(t, "feat", mergeHeadA)

		_, bypassReason, err := f.st.MarkPullRequestMergedThen(ctx, pr.ID, f.writer.ID, store.PRMergeInput{
			HeadSHA:         mergeHeadA,
			MergeSHA:        mergeCommitOK,
			Strategy:        "merge",
			BypassApprovals: true,
		}, failIfApplyCalled(t))
		wantErr := store.ErrForbidden.Error() + ": only the repository owner can bypass required approvals"
		if !errors.Is(err, store.ErrForbidden) || err.Error() != wantErr {
			t.Fatalf("err = %v, want %q", err, wantErr)
		}
		if bypassReason != "" {
			t.Fatalf("bypassReason = %q, want empty", bypassReason)
		}
		f.assertPROpen(t, pr)
	})

	t.Run("owner bypass with record_approval_bypass enabled", func(t *testing.T) {
		f := newMergeApprovalFixture(t, store.ApprovalSettingsUpdate{
			RequireApprovals:     boolPtr(true),
			RequiredApprovalPct:  intPtr(100),
			RecordApprovalBypass: boolPtr(true),
		})
		pr := f.newPR(t, "feat", mergeHeadA)
		if _, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, pr.ID, []int64{f.writer.ID}, f.owner.ID); err != nil {
			t.Fatal(err)
		}

		calls := 0
		merged, bypassReason, err := f.st.MarkPullRequestMergedThen(ctx, pr.ID, f.owner.ID, store.PRMergeInput{
			HeadSHA:         mergeHeadA,
			MergeSHA:        mergeCommitOK,
			Strategy:        "merge",
			BypassApprovals: true,
		}, func() error {
			calls++
			return nil
		})
		if err != nil {
			t.Fatalf("owner bypass failed: %v", err)
		}
		if calls != 1 {
			t.Fatalf("apply calls = %d, want 1", calls)
		}
		if bypassReason != "0 of 1 required approvals" {
			t.Fatalf("bypassReason = %q, want %q", bypassReason, "0 of 1 required approvals")
		}
		if merged.State != "merged" || merged.ApprovalsBypassedBy == nil || merged.ApprovalsBypassedBy.ID != f.owner.ID {
			t.Fatalf("unexpected merged PR: state=%q bypassedBy=%+v", merged.State, merged.ApprovalsBypassedBy)
		}
	})

	t.Run("owner bypass with record_approval_bypass disabled", func(t *testing.T) {
		f := newMergeApprovalFixture(t, store.ApprovalSettingsUpdate{
			RequireApprovals:     boolPtr(true),
			RequiredApprovalPct:  intPtr(100),
			RecordApprovalBypass: boolPtr(false),
		})
		pr := f.newPR(t, "feat", mergeHeadA)

		calls := 0
		merged, bypassReason, err := f.st.MarkPullRequestMergedThen(ctx, pr.ID, f.owner.ID, store.PRMergeInput{
			HeadSHA:         mergeHeadA,
			MergeSHA:        mergeCommitOK,
			Strategy:        "squash",
			BypassApprovals: true,
		}, func() error {
			calls++
			return nil
		})
		if err != nil {
			t.Fatalf("owner bypass failed: %v", err)
		}
		if calls != 1 {
			t.Fatalf("apply calls = %d, want 1", calls)
		}
		if bypassReason != "no reviewers requested" {
			t.Fatalf("bypassReason = %q, want %q", bypassReason, "no reviewers requested")
		}
		if merged.State != "merged" || merged.ApprovalsBypassedBy != nil {
			t.Fatalf("expected ApprovalsBypassedBy nil, got state=%q bypassedBy=%+v", merged.State, merged.ApprovalsBypassedBy)
		}
	})

	t.Run("satisfied PR with BypassApprovals true does not record bypass", func(t *testing.T) {
		for _, actorName := range []string{"owner", "writer"} {
			t.Run(actorName, func(t *testing.T) {
				f := newMergeApprovalFixture(t, store.ApprovalSettingsUpdate{
					RequireApprovals:     boolPtr(true),
					RequiredApprovalPct:  intPtr(100),
					RecordApprovalBypass: boolPtr(true),
				})
				pr := f.newPR(t, "feat-"+actorName, mergeHeadA)
				if _, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, pr.ID, []int64{f.writer.ID}, f.owner.ID); err != nil {
					t.Fatal(err)
				}
				if _, _, err := f.st.CreatePRReview(ctx, pr.ID, f.writer.ID, "approved", "lgtm", mergeHeadA, nil); err != nil {
					t.Fatal(err)
				}

				actorID := f.owner.ID
				if actorName == "writer" {
					actorID = f.writer.ID
				}
				calls := 0
				merged, bypassReason, err := f.st.MarkPullRequestMergedThen(ctx, pr.ID, actorID, store.PRMergeInput{
					HeadSHA:         mergeHeadA,
					MergeSHA:        mergeCommitOK,
					Strategy:        "merge",
					BypassApprovals: true,
				}, func() error {
					calls++
					return nil
				})
				if err != nil {
					t.Fatalf("%s merge failed: %v", actorName, err)
				}
				if calls != 1 || bypassReason != "" || merged.ApprovalsBypassedBy != nil {
					t.Fatalf("%s satisfied merge: calls=%d bypassReason=%q bypassedBy=%+v", actorName, calls, bypassReason, merged.ApprovalsBypassedBy)
				}
			})
		}
	})

	t.Run("require_approvals false succeeds regardless of BypassApprovals", func(t *testing.T) {
		for _, bypass := range []bool{false, true} {
			f := newMergeApprovalFixture(t, store.ApprovalSettingsUpdate{
				RequireApprovals:     boolPtr(false),
				RecordApprovalBypass: boolPtr(true),
			})
			pr := f.newPR(t, "feat", mergeHeadA)
			if _, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, pr.ID, []int64{f.writer.ID}, f.owner.ID); err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.st.CreatePRReview(ctx, pr.ID, f.writer.ID, "approved", "lgtm", mergeHeadA, nil); err != nil {
				t.Fatal(err)
			}
			// Verify PRApprovalStatus and PRApprovalStatusAt still populate counts when required is false.
			st1, err := f.st.PRApprovalStatus(ctx, f.repo.ID, pr.ID)
			if err != nil || st1.Required || !st1.Satisfied || st1.ReviewersCount != 1 || st1.Approvals != 1 {
				t.Fatalf("PRApprovalStatus with required=false: %+v %v", st1, err)
			}
			st2, err := f.st.PRApprovalStatusAt(ctx, f.repo.ID, pr.ID, mergeHeadA)
			if err != nil || st2.Required || !st2.Satisfied || st2.ReviewersCount != 1 || st2.Approvals != 1 {
				t.Fatalf("PRApprovalStatusAt with required=false: %+v %v", st2, err)
			}

			merged, bypassReason, err := f.st.MarkPullRequestMergedThen(ctx, pr.ID, f.writer.ID, store.PRMergeInput{
				HeadSHA:         mergeHeadB, // even unapproved head passes when approvals are not required
				MergeSHA:        mergeCommitOK,
				Strategy:        "rebase",
				BypassApprovals: bypass,
			}, nil)
			if err != nil {
				t.Fatalf("bypass=%v merge failed: %v", bypass, err)
			}
			if bypassReason != "" || merged.ApprovalsBypassedBy != nil || merged.State != "merged" {
				t.Fatalf("bypass=%v unexpected result: state=%q bypassReason=%q bypassedBy=%+v", bypass, merged.State, bypassReason, merged.ApprovalsBypassedBy)
			}
		}
	})
}

func TestMarkPullRequestMergedThenChecksPinnedHeadSHA(t *testing.T) {
	ctx := context.Background()
	f := newMergeApprovalFixture(t, store.ApprovalSettingsUpdate{
		RequireApprovals:    boolPtr(true),
		RequiredApprovalPct: intPtr(100),
	})
	pr := f.newPR(t, "feat", mergeHeadA)
	if _, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, pr.ID, []int64{f.writer.ID}, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.CreatePRReview(ctx, pr.ID, f.writer.ID, "approved", "lgtm", mergeHeadA, nil); err != nil {
		t.Fatal(err)
	}
	// Stored head_sha moves to headB after headA was approved.
	if err := f.st.UpdatePRSHAs(ctx, pr.ID, mergeBaseSHA, mergeHeadB); err != nil {
		t.Fatal(err)
	}

	// Merging headB (unapproved) is rejected and never runs apply.
	_, _, err := f.st.MarkPullRequestMergedThen(ctx, pr.ID, f.owner.ID, store.PRMergeInput{
		HeadSHA:  mergeHeadB,
		MergeSHA: mergeCommitOK,
		Strategy: "merge",
	}, failIfApplyCalled(t))
	wantErr := store.ErrConflict.Error() + ": 0 of 1 required approvals"
	if !errors.Is(err, store.ErrConflict) || err.Error() != wantErr {
		t.Fatalf("merging unapproved headB: err = %v, want %q", err, wantErr)
	}
	f.assertPROpen(t, pr)

	// Merging pinned headA (which was approved) succeeds.
	calls := 0
	merged, bypassReason, err := f.st.MarkPullRequestMergedThen(ctx, pr.ID, f.owner.ID, store.PRMergeInput{
		HeadSHA:  mergeHeadA,
		MergeSHA: mergeCommitOK,
		Strategy: "merge",
	}, func() error {
		calls++
		return nil
	})
	if err != nil || calls != 1 || bypassReason != "" || merged.State != "merged" {
		t.Fatalf("merging approved headA: pr=%+v bypass=%q calls=%d err=%v", merged, bypassReason, calls, err)
	}
}

func TestMarkPullRequestMergedThenErrorPrecedence(t *testing.T) {
	ctx := context.Background()
	f := newMergeApprovalFixture(t, store.ApprovalSettingsUpdate{
		RequireApprovals:    boolPtr(true),
		RequiredApprovalPct: intPtr(100),
	})

	// Missing PR -> ErrNotFound.
	_, _, err := f.st.MarkPullRequestMergedThen(ctx, 999999, f.owner.ID, store.PRMergeInput{
		HeadSHA:  mergeHeadA,
		MergeSHA: mergeCommitOK,
		Strategy: "merge",
	}, failIfApplyCalled(t))
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing PR: err = %v, want ErrNotFound", err)
	}

	// Closed PR with unmet approvals -> ErrConflict: pull request is not open (not approval reason).
	closedPR := f.newPR(t, "feat-closed", mergeHeadA)
	if _, err := f.st.UpdatePullRequest(ctx, f.repo.ID, closedPR.Number, nil, nil, strPtr("closed")); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.st.MarkPullRequestMergedThen(ctx, closedPR.ID, f.writer.ID, store.PRMergeInput{
		HeadSHA:         mergeHeadA,
		MergeSHA:        mergeCommitOK,
		Strategy:        "merge",
		BypassApprovals: true,
	}, failIfApplyCalled(t))
	wantNotOpen := store.ErrConflict.Error() + ": pull request is not open"
	if !errors.Is(err, store.ErrConflict) || err.Error() != wantNotOpen {
		t.Fatalf("closed PR: err = %v, want %q", err, wantNotOpen)
	}

	// Merged PR with unmet approvals -> ErrConflict: pull request is not open (not approval reason).
	mergedPR := f.newPR(t, "feat-merged", mergeHeadA)
	if _, _, err := f.st.MarkPullRequestMerged(ctx, mergedPR.ID, f.owner.ID, store.PRMergeInput{
		HeadSHA:         mergeHeadA,
		MergeSHA:        mergeCommitOK,
		Strategy:        "merge",
		BypassApprovals: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.st.MarkPullRequestMergedThen(ctx, mergedPR.ID, f.writer.ID, store.PRMergeInput{
		HeadSHA:         mergeHeadA,
		MergeSHA:        mergeCommitOK,
		Strategy:        "merge",
		BypassApprovals: true,
	}, failIfApplyCalled(t))
	if !errors.Is(err, store.ErrConflict) || err.Error() != wantNotOpen {
		t.Fatalf("merged PR: err = %v, want %q", err, wantNotOpen)
	}

	// Invalid strategy / empty MergeSHA -> ErrInvalidInput (checked before DB lookups).
	_, _, err = f.st.MarkPullRequestMergedThen(ctx, 999999, f.owner.ID, store.PRMergeInput{
		HeadSHA:  mergeHeadA,
		MergeSHA: mergeCommitOK,
		Strategy: "octopus",
	}, failIfApplyCalled(t))
	if !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("invalid strategy: err = %v, want ErrInvalidInput", err)
	}
	_, _, err = f.st.MarkPullRequestMergedThen(ctx, 999999, f.owner.ID, store.PRMergeInput{
		HeadSHA:  mergeHeadA,
		MergeSHA: "   ",
		Strategy: "merge",
	}, failIfApplyCalled(t))
	if !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("empty MergeSHA: err = %v, want ErrInvalidInput", err)
	}
}
