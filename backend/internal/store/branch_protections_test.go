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

// del returns a rule for branch with only restrict_deletions on.
func del(branch string) protect.Rule {
	return protect.Rule{Branch: branch, RestrictDeletions: true}
}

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

	main, err := st.CreateBranchProtection(ctx, repo.ID, del("main"))
	if err != nil {
		t.Fatalf("create main: %v", err)
	}
	if main.Rule != del("main") || main.RepoID != repo.ID || main.BypassUsers == nil || main.CreatedAt == "" || main.UpdatedAt == "" {
		t.Fatalf("unexpected rule: %+v", main)
	}
	allOn := protect.Rule{
		Branch: "release/1", RestrictCreations: true, RestrictUpdates: true, RestrictDeletions: true,
		RequireLinearHistory: true, BlockForcePushes: true, RequirePullRequest: true,
	}
	rel, err := st.CreateBranchProtection(ctx, repo.ID, allOn)
	if err != nil {
		t.Fatalf("create release: %v", err)
	}
	if rel.Rule != allOn {
		t.Fatalf("options not stored: %+v", rel.Rule)
	}

	// Duplicate branch in the same repo conflicts with a clean message.
	_, err = st.CreateBranchProtection(ctx, repo.ID, protect.Rule{Branch: "main", RequirePullRequest: true})
	if !errors.Is(err, store.ErrConflict) || !strings.HasSuffix(err.Error(), ": this branch is already protected") {
		t.Fatalf("duplicate: %v", err)
	}

	// Invalid names are ErrInvalidInput with the validation message.
	for _, p := range []string{"", "refs/heads/main", "../x", "a//b", "[", "release/*", "a..b", "x.lock", "ma in", "-x"} {
		_, err := st.CreateBranchProtection(ctx, repo.ID, del(p))
		if !errors.Is(err, store.ErrInvalidInput) || !strings.Contains(err.Error(), "branch") {
			t.Fatalf("create %q: %v", p, err)
		}
	}
	// A rule with no option on is rejected.
	_, err = st.CreateBranchProtection(ctx, repo.ID, protect.Rule{Branch: "dev"})
	if !errors.Is(err, store.ErrInvalidInput) || !strings.HasSuffix(err.Error(), ": select at least one rule") {
		t.Fatalf("no option: %v", err)
	}

	// Missing repo.
	if _, err := st.CreateBranchProtection(ctx, repo.ID+100, del("main")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing repo: %v", err)
	}

	list, err = st.ListBranchProtections(ctx, repo.ID)
	if err != nil || len(list) != 2 || list[0].Branch != "main" || list[1].Branch != "release/1" {
		t.Fatalf("list = %+v, %v", list, err)
	}

	got, err := st.GetBranchProtection(ctx, repo.ID, rel.ID)
	if err != nil || got.Rule != allOn {
		t.Fatalf("get = %+v, %v", got, err)
	}

	// Update: nil options stay the same.
	upd, err := st.UpdateBranchProtection(ctx, repo.ID, main.ID, store.BranchProtectionOptions{RequirePullRequest: boolPtr(true)})
	want := protect.Rule{Branch: "main", RestrictDeletions: true, RequirePullRequest: true}
	if err != nil || upd.Rule != want {
		t.Fatalf("update require PR = %+v, %v", upd, err)
	}
	upd, err = st.UpdateBranchProtection(ctx, repo.ID, main.ID, store.BranchProtectionOptions{
		RestrictDeletions:    boolPtr(false),
		RestrictCreations:    boolPtr(true),
		RestrictUpdates:      boolPtr(true),
		RequireLinearHistory: boolPtr(true),
		BlockForcePushes:     boolPtr(true),
	})
	want = protect.Rule{Branch: "main", RestrictCreations: true, RestrictUpdates: true, RequireLinearHistory: true, BlockForcePushes: true, RequirePullRequest: true}
	if err != nil || upd.Rule != want {
		t.Fatalf("update all = %+v, %v", upd, err)
	}
	if upd.UpdatedAt == "" || upd.CreatedAt != main.CreatedAt {
		t.Fatalf("timestamps: %+v", upd)
	}
	// Turning every option off is rejected and changes nothing.
	off := boolPtr(false)
	_, err = st.UpdateBranchProtection(ctx, repo.ID, main.ID, store.BranchProtectionOptions{
		RestrictCreations: off, RestrictUpdates: off, RestrictDeletions: off,
		RequireLinearHistory: off, BlockForcePushes: off, RequirePullRequest: off,
	})
	if !errors.Is(err, store.ErrInvalidInput) || !strings.HasSuffix(err.Error(), ": select at least one rule") {
		t.Fatalf("update all off: %v", err)
	}
	if got, err := st.GetBranchProtection(ctx, repo.ID, main.ID); err != nil || got.Rule != want {
		t.Fatalf("after rejected update = %+v, %v", got, err)
	}
	if _, err := st.UpdateBranchProtection(ctx, repo.ID, main.ID+100, store.BranchProtectionOptions{RestrictDeletions: boolPtr(true)}); !errors.Is(err, store.ErrNotFound) {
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
	// The branch is free again after delete.
	if _, err := st.CreateBranchProtection(ctx, repo.ID, del("main")); err != nil {
		t.Fatalf("recreate: %v", err)
	}
}

func TestBranchProtectionsSchemaRejectsBadOptions(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	repo, err := st.CreateRepo(ctx, alice.ID, "app", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	// The CHECK constraints keep options to 0 or 1 even if a write skips
	// the store.
	_, err = st.DB().Exec(`
		INSERT INTO protected_branches (repo_id, branch, restrict_deletions, created_at, updated_at)
		VALUES (?, 'main', 2, 'now', 'now')`, repo.ID)
	if err == nil {
		t.Fatal("insert with option 2 succeeded")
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
	rule, err := st.CreateBranchProtection(ctx, repoA.ID, del("main"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddBranchProtectionBypass(ctx, repoA.ID, rule.ID, alice.ID); err != nil {
		t.Fatal(err)
	}

	// The same branch in another repo is not a conflict.
	if _, err := st.CreateBranchProtection(ctx, repoB.ID, del("main")); err != nil {
		t.Fatalf("same branch other repo: %v", err)
	}

	if _, err := st.GetBranchProtection(ctx, repoB.ID, rule.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if _, err := st.UpdateBranchProtection(ctx, repoB.ID, rule.ID, store.BranchProtectionOptions{RequirePullRequest: boolPtr(true)}); !errors.Is(err, store.ErrNotFound) {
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
	if err != nil || got.Rule != del("main") || len(got.BypassUsers) != 1 || got.BypassUsers[0].ID != alice.ID {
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
	mainRule := protect.Rule{Branch: "main", RequirePullRequest: true, RequireLinearHistory: true}
	main, err := st.CreateBranchProtection(ctx, repo.ID, mainRule)
	if err != nil {
		t.Fatal(err)
	}
	relRule := protect.Rule{Branch: "release/1", RestrictCreations: true, RestrictUpdates: true, BlockForcePushes: true}
	rel, err := st.CreateBranchProtection(ctx, repo.ID, relRule)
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
	both := []protect.Rule{mainRule, relRule}
	onlyRelease := []protect.Rule{relRule}
	// The owner is not exempt automatically.
	wantRules(owner.ID, both)
	wantRules(amy.ID, onlyRelease)
	wantRules(zed.ID, onlyRelease)

	// Bypass on one rule does not leak to the same user on another rule.
	if _, err := st.AddBranchProtectionBypass(ctx, repo.ID, rel.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	wantRules(owner.ID, []protect.Rule{mainRule})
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
	rule, err := st.CreateBranchProtection(ctx, repo.ID, del("main"))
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
