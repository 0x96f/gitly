package store_test

import (
	"context"
	"errors"
	"testing"

	"gitly/internal/store"
)

func TestMarkPullRequestMergedThenRunsApplyInsideTransaction(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	repo, err := st.CreateRepo(ctx, alice.ID, "demo", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}
	pr, err := st.CreatePullRequest(ctx, repo.ID, alice.ID, "T", "", "main", repo.ID, "feat", "1111111", "2222222", nil, nil)
	if err != nil {
		t.Fatalf("create pr: %v", err)
	}

	// apply fails: the PR stays open and the apply error is returned.
	gitErr := errors.New("update-ref failed")
	_, _, err = st.MarkPullRequestMergedThen(ctx, pr.ID, alice.ID, store.PRMergeInput{
		HeadSHA:  "2222222",
		MergeSHA: "3333333",
		Strategy: "merge",
	}, func() error { return gitErr })
	if !errors.Is(err, gitErr) {
		t.Fatalf("MarkPullRequestMergedThen apply error = %v, want wrapping %v", err, gitErr)
	}
	if errors.Is(err, store.ErrCommitFailed) {
		t.Fatalf("apply failure must not report ErrCommitFailed: %v", err)
	}
	loaded, _, _, _, err := st.GetPullRequest(ctx, repo.ID, pr.Number)
	if err != nil || loaded.State != "open" || loaded.MergeCommitSHA != nil {
		t.Fatalf("PR changed after failed apply: %+v, %v", loaded, err)
	}

	// apply succeeds: the PR is merged.
	calls := 0
	merged, bypassReason, err := st.MarkPullRequestMergedThen(ctx, pr.ID, alice.ID, store.PRMergeInput{
		HeadSHA:  "2222222",
		MergeSHA: "3333333",
		Strategy: "merge",
	}, func() error {
		calls++
		return nil
	})
	if err != nil || bypassReason != "" || calls != 1 || merged.State != "merged" {
		t.Fatalf("MarkPullRequestMergedThen = %+v, bypass=%q, %v (apply calls %d)", merged, bypassReason, err, calls)
	}

	// PR not open: apply never runs.
	_, _, err = st.MarkPullRequestMergedThen(ctx, pr.ID, alice.ID, store.PRMergeInput{
		HeadSHA:  "2222222",
		MergeSHA: "4444444",
		Strategy: "merge",
	}, func() error {
		t.Fatalf("apply called for a PR that is not open")
		return nil
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("merging a merged PR = %v, want ErrConflict", err)
	}

	// Missing PR: apply never runs.
	_, _, err = st.MarkPullRequestMergedThen(ctx, pr.ID+1000, alice.ID, store.PRMergeInput{
		HeadSHA:  "2222222",
		MergeSHA: "4444444",
		Strategy: "merge",
	}, func() error {
		t.Fatalf("apply called for a missing PR")
		return nil
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("merging a missing PR = %v, want ErrNotFound", err)
	}

	// Invalid input: apply never runs.
	_, _, err = st.MarkPullRequestMergedThen(ctx, pr.ID, alice.ID, store.PRMergeInput{
		HeadSHA:  "2222222",
		MergeSHA: "4444444",
		Strategy: "octopus",
	}, func() error {
		t.Fatalf("apply called for an invalid strategy")
		return nil
	})
	if !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("invalid strategy = %v, want ErrInvalidInput", err)
	}
}

func TestUpdateRepoThenRollsBackWhenApplyFails(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	repo, err := st.CreateRepo(ctx, alice.ID, "demo", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}
	if _, err := st.CreateRepo(ctx, alice.ID, "taken", "", "", false, "main", nil); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	gitErr := errors.New("symbolic-ref failed")
	_, err = st.UpdateRepoThen(ctx, repo.ID, nil, strPtr("changed"), nil, nil, strPtr("develop"), store.ApprovalSettingsUpdate{}, func() error { return gitErr })
	if !errors.Is(err, gitErr) {
		t.Fatalf("UpdateRepoThen apply error = %v, want wrapping %v", err, gitErr)
	}
	loaded, err := st.GetRepoByID(ctx, repo.ID, &alice.ID)
	if err != nil || loaded.DefaultBranch != "main" || loaded.Description != "" {
		t.Fatalf("repo changed after failed apply: %+v, %v", loaded, err)
	}

	// A name conflict is caught before apply runs.
	_, err = st.UpdateRepoThen(ctx, repo.ID, strPtr("taken"), nil, nil, nil, strPtr("develop"), store.ApprovalSettingsUpdate{}, func() error {
		t.Fatalf("apply called despite a name conflict")
		return nil
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("name conflict = %v, want ErrConflict", err)
	}

	// Missing repo: apply never runs.
	_, err = st.UpdateRepoThen(ctx, repo.ID+1000, nil, nil, nil, nil, strPtr("develop"), store.ApprovalSettingsUpdate{}, func() error {
		t.Fatalf("apply called for a missing repo")
		return nil
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing repo = %v, want ErrNotFound", err)
	}

	calls := 0
	updated, err := st.UpdateRepoThen(ctx, repo.ID, nil, nil, nil, nil, strPtr("develop"), store.ApprovalSettingsUpdate{}, func() error {
		calls++
		return nil
	})
	if err != nil || calls != 1 || updated.DefaultBranch != "develop" {
		t.Fatalf("UpdateRepoThen = %+v, %v (apply calls %d)", updated, err, calls)
	}
}
