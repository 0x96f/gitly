package store_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"gitly/internal/protect"
	"gitly/internal/store"
)

func TestBranchProtectionsCRUD(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	repo, err := st.CreateRepo(ctx, alice.ID, "app", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}

	list, err := st.ListBranchProtections(ctx, repo.ID)
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("empty list = %#v, %v", list, err)
	}

	main, err := st.CreateBranchProtection(ctx, repo.ID, "main", false)
	if err != nil {
		t.Fatalf("create main: %v", err)
	}
	if main.Pattern != "main" || main.RequirePullRequest || main.RepoID != repo.ID || main.BypassUsers == nil || main.CreatedAt == "" || main.UpdatedAt == "" {
		t.Fatalf("unexpected rule: %+v", main)
	}
	rel, err := st.CreateBranchProtection(ctx, repo.ID, "release/*", true)
	if err != nil {
		t.Fatalf("create release: %v", err)
	}
	if !rel.RequirePullRequest {
		t.Fatalf("require PR not stored: %+v", rel)
	}

	// Duplicate pattern in the same repo conflicts with a clean message.
	_, err = st.CreateBranchProtection(ctx, repo.ID, "main", true)
	if !errors.Is(err, store.ErrConflict) || !strings.HasSuffix(err.Error(), ": a rule for this pattern already exists") {
		t.Fatalf("duplicate: %v", err)
	}

	// Invalid patterns are ErrInvalidInput with the validation message.
	for _, p := range []string{"", "refs/heads/main", "../x", "a//b", "[", "ma in", "-x"} {
		_, err := st.CreateBranchProtection(ctx, repo.ID, p, false)
		if !errors.Is(err, store.ErrInvalidInput) || !strings.Contains(err.Error(), "pattern") {
			t.Fatalf("create %q: %v", p, err)
		}
	}

	// Missing repo.
	if _, err := st.CreateBranchProtection(ctx, repo.ID+100, "main", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing repo: %v", err)
	}

	list, err = st.ListBranchProtections(ctx, repo.ID)
	if err != nil || len(list) != 2 || list[0].Pattern != "main" || list[1].Pattern != "release/*" {
		t.Fatalf("list = %+v, %v", list, err)
	}

	got, err := st.GetBranchProtection(ctx, repo.ID, rel.ID)
	if err != nil || got.Pattern != "release/*" {
		t.Fatalf("get = %+v, %v", got, err)
	}

	// Update: nil fields stay the same.
	upd, err := st.UpdateBranchProtection(ctx, repo.ID, main.ID, nil, boolPtr(true))
	if err != nil || upd.Pattern != "main" || !upd.RequirePullRequest {
		t.Fatalf("update require PR = %+v, %v", upd, err)
	}
	upd, err = st.UpdateBranchProtection(ctx, repo.ID, main.ID, strPtr("trunk"), nil)
	if err != nil || upd.Pattern != "trunk" || !upd.RequirePullRequest {
		t.Fatalf("update pattern = %+v, %v", upd, err)
	}
	if upd.UpdatedAt == "" || upd.CreatedAt != main.CreatedAt {
		t.Fatalf("timestamps: %+v", upd)
	}
	if _, err := st.UpdateBranchProtection(ctx, repo.ID, main.ID, strPtr("release/*"), nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("update to duplicate: %v", err)
	}
	if _, err := st.UpdateBranchProtection(ctx, repo.ID, main.ID, strPtr("refs/heads/x"), nil); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("update invalid: %v", err)
	}
	if _, err := st.UpdateBranchProtection(ctx, repo.ID, main.ID+100, nil, boolPtr(false)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}

	if err := st.DeleteBranchProtection(ctx, repo.ID, main.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := st.DeleteBranchProtection(ctx, repo.ID, main.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete again: %v", err)
	}
	if _, err := st.GetBranchProtection(ctx, repo.ID, main.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get deleted: %v", err)
	}
	// The pattern is free again after delete.
	if _, err := st.CreateBranchProtection(ctx, repo.ID, "trunk", false); err != nil {
		t.Fatalf("recreate: %v", err)
	}
}

func TestBranchProtectionsOtherRepoIsNotFound(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")
	repoA, err := st.CreateRepo(ctx, alice.ID, "a", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	repoB, err := st.CreateRepo(ctx, bob.ID, "b", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	rule, err := st.CreateBranchProtection(ctx, repoA.ID, "main", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddBranchProtectionBypass(ctx, repoA.ID, rule.ID, alice.ID); err != nil {
		t.Fatal(err)
	}

	// The same pattern in another repo is not a conflict.
	if _, err := st.CreateBranchProtection(ctx, repoB.ID, "main", false); err != nil {
		t.Fatalf("same pattern other repo: %v", err)
	}

	if _, err := st.GetBranchProtection(ctx, repoB.ID, rule.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if _, err := st.UpdateBranchProtection(ctx, repoB.ID, rule.ID, strPtr("x"), boolPtr(true)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("update: %v", err)
	}
	if err := st.DeleteBranchProtection(ctx, repoB.ID, rule.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete: %v", err)
	}
	if _, err := st.AddBranchProtectionBypass(ctx, repoB.ID, rule.ID, bob.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("add bypass: %v", err)
	}
	if _, err := st.RemoveBranchProtectionBypass(ctx, repoB.ID, rule.ID, alice.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("remove bypass: %v", err)
	}

	// Nothing changed in repo A.
	got, err := st.GetBranchProtection(ctx, repoA.ID, rule.ID)
	if err != nil || got.Pattern != "main" || got.RequirePullRequest || len(got.BypassUsers) != 1 || got.BypassUsers[0].ID != alice.ID {
		t.Fatalf("rule changed: %+v, %v", got, err)
	}
}

func TestBranchProtectionBypass(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	owner := mustCreateUser(t, st, "owner", "owner@example.com", "Owner", "user")
	zed := mustCreateUser(t, st, "zed", "zed@example.com", "Zed", "user")
	amy := mustCreateUser(t, st, "amy", "amy@example.com", "Amy", "user")
	repo, err := st.CreateRepo(ctx, owner.ID, "app", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	main, err := st.CreateBranchProtection(ctx, repo.ID, "main", true)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := st.CreateBranchProtection(ctx, repo.ID, "release/*", false)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.AddBranchProtectionBypass(ctx, repo.ID, main.ID, zed.ID); err != nil {
		t.Fatalf("add zed: %v", err)
	}
	got, err := st.AddBranchProtectionBypass(ctx, repo.ID, main.ID, amy.ID)
	if err != nil {
		t.Fatalf("add amy: %v", err)
	}
	// Idempotent.
	got, err = st.AddBranchProtectionBypass(ctx, repo.ID, main.ID, amy.ID)
	if err != nil {
		t.Fatalf("add amy again: %v", err)
	}
	if len(got.BypassUsers) != 2 || got.BypassUsers[0].Username != "amy" || got.BypassUsers[1].Username != "zed" {
		t.Fatalf("bypass users = %+v", got.BypassUsers)
	}
	// Embedded users carry public fields only.
	if got.BypassUsers[0].Email != "" {
		t.Fatalf("bypass user has email: %+v", got.BypassUsers[0])
	}
	assertNoEmailInJSON(t, got)

	// Missing user or rule.
	if _, err := st.AddBranchProtectionBypass(ctx, repo.ID, main.ID, 9999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("add missing user: %v", err)
	}
	if _, err := st.AddBranchProtectionBypass(ctx, repo.ID, 9999, amy.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("add missing rule: %v", err)
	}

	list, err := st.ListBranchProtections(ctx, repo.ID)
	if err != nil || len(list) != 2 || len(list[0].BypassUsers) != 2 || list[1].BypassUsers == nil || len(list[1].BypassUsers) != 0 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	wantRules := func(userID int64, want []protect.Rule) {
		t.Helper()
		rules, err := st.PushRulesForUser(ctx, repo.ID, userID)
		if err != nil {
			t.Fatalf("push rules: %v", err)
		}
		if !reflect.DeepEqual(rules, want) {
			t.Fatalf("push rules for %d = %+v, want %+v", userID, rules, want)
		}
	}
	both := []protect.Rule{{Pattern: "main", RequirePullRequest: true}, {Pattern: "release/*"}}
	onlyRelease := []protect.Rule{{Pattern: "release/*"}}
	// The owner is not exempt automatically.
	wantRules(owner.ID, both)
	wantRules(amy.ID, onlyRelease)
	wantRules(zed.ID, onlyRelease)

	// Bypass on one rule does not leak to the same user on another rule.
	if _, err := st.AddBranchProtectionBypass(ctx, repo.ID, rel.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	wantRules(owner.ID, []protect.Rule{{Pattern: "main", RequirePullRequest: true}})
	wantRules(amy.ID, onlyRelease)

	got, err = st.RemoveBranchProtectionBypass(ctx, repo.ID, main.ID, amy.ID)
	if err != nil || len(got.BypassUsers) != 1 || got.BypassUsers[0].ID != zed.ID {
		t.Fatalf("remove amy = %+v, %v", got, err)
	}
	if _, err := st.RemoveBranchProtectionBypass(ctx, repo.ID, main.ID, amy.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("remove amy again: %v", err)
	}
	if _, err := st.RemoveBranchProtectionBypass(ctx, repo.ID, 9999, zed.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("remove missing rule: %v", err)
	}
	wantRules(amy.ID, both)

	// A repo with no rules returns an empty, non-nil list.
	empty, err := st.PushRulesForUser(ctx, repo.ID+100, amy.ID)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("no rules = %#v, %v", empty, err)
	}

	// Deleting the rule drops its bypass rows.
	if err := st.DeleteBranchProtection(ctx, repo.ID, main.ID); err != nil {
		t.Fatal(err)
	}
	wantRules(zed.ID, onlyRelease)
}

func TestBranchProtectionsCascadeOnRepoDelete(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	repo, err := st.CreateRepo(ctx, alice.ID, "app", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	rule, err := st.CreateBranchProtection(ctx, repo.ID, "main", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddBranchProtectionBypass(ctx, repo.ID, rule.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteRepo(ctx, repo.ID); err != nil {
		t.Fatalf("delete repo: %v", err)
	}

	var rules, bypass int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM protected_branches`).Scan(&rules); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM protected_branch_bypass`).Scan(&bypass); err != nil {
		t.Fatal(err)
	}
	if rules != 0 || bypass != 0 {
		t.Fatalf("after repo delete: %d rules, %d bypass rows", rules, bypass)
	}
}
