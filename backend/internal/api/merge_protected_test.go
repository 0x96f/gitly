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

	bpCreate(t, olivia, "feat1", false)
	merge(f.openPR(t, "olivia", "feat1", "protected head"))
	if !exists("feat1") {
		t.Fatal("protected head branch was deleted")
	}

	merge(f.openPR(t, "olivia", "feat2", "unprotected head"))
	if exists("feat2") {
		t.Fatal("unprotected head branch was not deleted")
	}

	// A bypass entry lets the merger delete the branch again.
	id := bpCreate(t, olivia, "feat3", false)
	resp, data := olivia.do(http.MethodPost, fmt.Sprintf("%s/%d/bypass", bpBase, id), map[string]any{"username": "olivia"}, nil)
	expectStatus(t, "bypass", resp, data, http.StatusOK, "")
	merge(f.openPR(t, "olivia", "feat3", "bypassed head"))
	if exists("feat3") {
		t.Fatal("head branch was kept although the merger bypasses the rule")
	}
}
