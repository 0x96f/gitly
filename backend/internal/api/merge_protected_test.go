package api_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

// Merging with delete_branch keeps a head branch that is protected for the
// merger, and still deletes an unprotected one.
func TestMergeDeleteBranchKeepsProtectedHeadBranch(t *testing.T) {
	f := newApprovalFixture(t, false, 3)
	olivia := f.clients["olivia"]
	repo, err := f.env.store.GetRepoByOwnerAndName(context.Background(), "olivia", "proj", nil)
	if err != nil {
		t.Fatal(err)
	}
	exists := func(branch string) bool {
		_, err := f.env.engine.ResolveRef(context.Background(), repo.ID, "refs/heads/"+branch)
		return err == nil
	}
	merge := func(n int) {
		t.Helper()
		resp, data := olivia.do(http.MethodPost, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/merge", n),
			map[string]any{"strategy": "merge", "delete_branch": true}, nil)
		expectStatus(t, "merge", resp, data, http.StatusOK, "")
	}

	bpCreate(t, olivia, "feat1", map[string]any{"restrict_deletions": true, "require_pull_request": false, "block_force_pushes": false})
	merge(f.openPR(t, "olivia", "feat1", "protected head"))
	if !exists("feat1") {
		t.Fatal("protected head branch was deleted")
	}

	merge(f.openPR(t, "olivia", "feat2", "unprotected head"))
	if exists("feat2") {
		t.Fatal("unprotected head branch was not deleted")
	}

	// A bypass entry lets the merger delete the branch again.
	id := bpCreate(t, olivia, "feat3", nil)
	resp, data := olivia.do(http.MethodPost, fmt.Sprintf("%s/%d/bypass", bpBase, id), map[string]any{"username": "olivia"}, nil)
	expectStatus(t, "bypass", resp, data, http.StatusOK, "")
	merge(f.openPR(t, "olivia", "feat3", "bypassed head"))
	if exists("feat3") {
		t.Fatal("head branch was kept although the merger bypasses the rule")
	}
}

// pullBaseRules returns base_branch_rules of PR number as user, or nil when
// the response has none.
func pullBaseRules(t *testing.T, f *approvalFixture, user string, number int) map[string]any {
	t.Helper()
	resp, data := f.clients[user].do(http.MethodGet, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d", number), nil, nil)
	expectStatus(t, user+" get PR", resp, data, http.StatusOK, "")
	body := decodeMap(t, data)
	raw, ok := body["base_branch_rules"]
	if !ok {
		return nil
	}
	rules, _ := raw.(map[string]any)
	if rules == nil || len(rules) != 2 {
		t.Fatalf("base_branch_rules = %v", raw)
	}
	return rules
}

func wantBaseRules(t *testing.T, got map[string]any, restrictUpdates, linear bool) {
	t.Helper()
	if got == nil || got["restrict_updates"] != restrictUpdates || got["require_linear_history"] != linear {
		t.Fatalf("base_branch_rules = %v, want restrict_updates %v require_linear_history %v", got, restrictUpdates, linear)
	}
}

func mergeAs(f *approvalFixture, user string, number int, strategy string) (*http.Response, []byte) {
	return f.clients[user].do(http.MethodPost, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/merge", number),
		map[string]any{"strategy": strategy}, nil)
}

// The merge endpoint applies the base branch rules of the merger:
// restrict_updates blocks every merge, require_linear_history blocks the
// merge strategy, and bypass users skip both.
func TestMergeRespectsBaseBranchRules(t *testing.T) {
	f := newApprovalFixture(t, false, 3)
	olivia := f.clients["olivia"]
	ctx := context.Background()
	repo, err := f.env.store.GetRepoByOwnerAndName(ctx, "olivia", "proj", nil)
	if err != nil {
		t.Fatal(err)
	}
	mainSHA := func() string {
		sha, err := f.env.engine.ResolveRef(ctx, repo.ID, "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		return sha
	}

	pr1 := f.openPR(t, "olivia", "feat1", "one")
	// Writers see the rules even when none apply. Readers and anonymous
	// users never see them.
	wantBaseRules(t, pullBaseRules(t, f, "wanda", pr1), false, false)
	if got := pullBaseRules(t, f, "rita", pr1); got != nil {
		t.Fatalf("reader sees base_branch_rules: %v", got)
	}

	id := bpCreate(t, olivia, "main", map[string]any{"restrict_updates": true})
	wantBaseRules(t, pullBaseRules(t, f, "wanda", pr1), true, false)
	wantBaseRules(t, pullBaseRules(t, f, "olivia", pr1), true, false)
	if got := pullBaseRules(t, f, "rita", pr1); got != nil {
		t.Fatalf("reader sees base_branch_rules: %v", got)
	}
	anon := f.env.newClient()
	resp, data := anon.do(http.MethodGet, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d", pr1), nil, nil)
	expectStatus(t, "anonymous get PR", resp, data, http.StatusOK, "")
	if _, ok := decodeMap(t, data)["base_branch_rules"]; ok {
		t.Fatalf("anonymous viewer sees base_branch_rules: %s", data)
	}

	before := mainSHA()
	const updating = `branch "main" is protected: updating this branch is not allowed`
	for _, user := range []string{"wanda", "olivia"} {
		for _, strategy := range []string{"merge", "squash", "rebase"} {
			resp, data := mergeAs(f, user, pr1, strategy)
			expectStatus(t, user+" "+strategy+" restricted", resp, data, http.StatusForbidden, updating)
		}
	}
	if got := mainSHA(); got != before {
		t.Fatalf("main moved after refused merges: %s -> %s", before, got)
	}
	if pr := f.getPull(t, pr1); pr["state"] != "open" {
		t.Fatalf("PR state = %v after refused merges", pr["state"])
	}

	// A bypass user may merge. Other writers still see the rule.
	resp, data = olivia.do(http.MethodPost, fmt.Sprintf("%s/%d/bypass", bpBase, id), map[string]any{"username": "wanda"}, nil)
	expectStatus(t, "bypass wanda", resp, data, http.StatusOK, "")
	wantBaseRules(t, pullBaseRules(t, f, "wanda", pr1), false, false)
	wantBaseRules(t, pullBaseRules(t, f, "olivia", pr1), true, false)
	resp, data = mergeAs(f, "wanda", pr1, "merge")
	expectStatus(t, "bypass user merge", resp, data, http.StatusOK, "")

	// Linear history: merge is refused, squash and rebase work.
	resp, data = olivia.do(http.MethodPatch, fmt.Sprintf("%s/%d", bpBase, id),
		map[string]any{"restrict_updates": false, "require_linear_history": true}, nil)
	expectStatus(t, "switch to linear history", resp, data, http.StatusOK, "")
	pr2 := f.openPR(t, "olivia", "feat2", "two")
	pr3 := f.openPR(t, "olivia", "feat3", "three")
	wantBaseRules(t, pullBaseRules(t, f, "olivia", pr2), false, true)
	// wanda bypasses the rule, so a merge commit is fine for her.
	wantBaseRules(t, pullBaseRules(t, f, "wanda", pr2), false, false)

	before = mainSHA()
	resp, data = mergeAs(f, "olivia", pr2, "merge")
	expectStatus(t, "merge strategy with linear history", resp, data, http.StatusForbidden,
		`branch "main" is protected: merge commits are not allowed; use squash or rebase`)
	resp, data = mergeAs(f, "wes", pr2, "")
	expectStatus(t, "default strategy with linear history", resp, data, http.StatusForbidden,
		`branch "main" is protected: merge commits are not allowed; use squash or rebase`)
	if got := mainSHA(); got != before {
		t.Fatalf("main moved after refused merge: %s -> %s", before, got)
	}
	resp, data = mergeAs(f, "olivia", pr2, "squash")
	expectStatus(t, "squash with linear history", resp, data, http.StatusOK, "")
	resp, data = mergeAs(f, "olivia", pr3, "rebase")
	expectStatus(t, "rebase with linear history", resp, data, http.StatusOK, "")
}
