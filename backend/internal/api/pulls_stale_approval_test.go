package api_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// staleSetup builds an approval fixture with one branch, feat1, turns on
// required approvals at 100%, opens a PR from feat1 as olivia and requests
// wanda as the only reviewer. It returns the fixture and the PR number.
func staleSetup(t *testing.T) (*approvalFixture, int) {
	t.Helper()
	f := newApprovalFixture(t, false, 1)
	resp, data := f.patchRepo(t, "olivia", map[string]any{"require_approvals": true, "required_approval_pct": 100})
	expectStatus(t, "enable approvals", resp, data, http.StatusOK, "")
	number := f.openPR(t, "olivia", "feat1", "Stale approvals")
	resp, data = f.setReviewers(t, "olivia", number, "wanda")
	expectStatus(t, "set reviewers", resp, data, http.StatusOK, "")
	return f, number
}

// staleRepoPath returns the bare repo directory of olivia/proj.
func staleRepoPath(t *testing.T, f *approvalFixture) string {
	t.Helper()
	repo, err := f.env.store.GetRepoByOwnerAndName(context.Background(), "olivia", "proj", nil)
	if err != nil {
		t.Fatal(err)
	}
	return f.env.engine.RepoPath(repo.ID)
}

// stalePush adds a commit to feat1 and pushes it. With direct set, it pushes
// straight into the bare repo, so no post-push hook runs and the stored
// head_sha is not updated. It returns the new commit SHA.
func stalePush(t *testing.T, f *approvalFixture, name string, direct bool) string {
	t.Helper()
	workDir := t.TempDir()
	remote := strings.Replace(f.env.srv.URL, "http://", "http://olivia:Password123!@", 1) + "/olivia/proj.git"
	runGitCmd(t, workDir, "clone", "-q", remote, "proj")
	repoDir := filepath.Join(workDir, "proj")
	runGitCmd(t, repoDir, "checkout", "-q", "-B", "feat1", "origin/feat1")
	if err := os.WriteFile(filepath.Join(repoDir, name), []byte(name+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoDir, "add", name)
	runGitCmd(t, repoDir, "commit", "-q", "-m", "Add "+name)
	sha := strings.TrimSpace(runGitCmd(t, repoDir, "rev-parse", "HEAD"))
	target := "origin"
	if direct {
		target = staleRepoPath(t, f)
	}
	runGitCmd(t, repoDir, "push", "-q", target, "feat1")
	f.env.mailer.Wait()
	return sha
}

func staleMainSHA(t *testing.T, f *approvalFixture) string {
	t.Helper()
	return strings.TrimSpace(runGitCmd(t, staleRepoPath(t, f), "rev-parse", "refs/heads/main"))
}

// staleReviewerState returns the state of the named reviewer on the PR.
func staleReviewerState(t *testing.T, f *approvalFixture, number int, username string) string {
	t.Helper()
	pull := f.getPull(t, number)
	reviewers, _ := pull["reviewers"].([]any)
	for _, r := range reviewers {
		rv := r.(map[string]any)
		if rv["user"].(map[string]any)["username"] == username {
			return rv["state"].(string)
		}
	}
	t.Fatalf("reviewer %s not on PR %d: %v", username, number, pull["reviewers"])
	return ""
}

func TestStaleApprovalBlocksMergeAfterPush(t *testing.T) {
	f, number := staleSetup(t)
	headA := f.getPull(t, number)["head_sha"].(string)

	resp, data := f.review(t, "wanda", number, "approved")
	expectStatus(t, "approve at A", resp, data, http.StatusCreated, "")
	if got := staleReviewerState(t, f, number, "wanda"); got != "approved" {
		t.Fatalf("state at A: %s", got)
	}

	headB := stalePush(t, f, "b.txt", false)
	if headB == headA {
		t.Fatal("push did not create a new commit")
	}

	// After the push the approval is stale and the reviewer is pending.
	pull := f.getPull(t, number)
	if pull["head_sha"] != headB {
		t.Fatalf("head_sha after push: %v, want %s", pull["head_sha"], headB)
	}
	if got := staleReviewerState(t, f, number, "wanda"); got != "pending" {
		t.Fatalf("state after push: %s, want pending", got)
	}
	status := pull["approval_status"].(map[string]any)
	if status["satisfied"] != false || status["approvals"] != float64(0) {
		t.Fatalf("approval_status after push: %v", status)
	}
	if summary := pull["reviews_summary"].(map[string]any); summary["approved"] != float64(0) {
		t.Fatalf("reviews_summary after push: %v", summary)
	}

	mainBefore := staleMainSHA(t, f)
	resp, data = f.merge(t, "olivia", number, false)
	expectStatus(t, "merge with stale approval", resp, data, http.StatusConflict, "0 of 1 required approvals")
	if got := staleMainSHA(t, f); got != mainBefore {
		t.Fatalf("main moved on refused merge: %s -> %s", mainBefore, got)
	}

	// Re-approving at B lets the merge through, and B is what gets merged.
	resp, data = f.review(t, "wanda", number, "approved")
	expectStatus(t, "approve at B", resp, data, http.StatusCreated, "")
	if got := staleReviewerState(t, f, number, "wanda"); got != "approved" {
		t.Fatalf("state after re-approval: %s", got)
	}
	resp, data = f.merge(t, "olivia", number, false)
	expectStatus(t, "merge after re-approval", resp, data, http.StatusOK, "")
	merged := decodeMap(t, data)["pull"].(map[string]any)
	if merged["state"] != "merged" || merged["head_sha"] != headB {
		t.Fatalf("merged PR: state %v head %v, want merged %s", merged["state"], merged["head_sha"], headB)
	}
	runGitCmd(t, staleRepoPath(t, f), "merge-base", "--is-ancestor", headB, "refs/heads/main")
}

func TestStaleChangesRequestedBlocksAfterPush(t *testing.T) {
	f, number := staleSetup(t)

	resp, data := f.review(t, "wanda", number, "changes_requested")
	expectStatus(t, "request changes at A", resp, data, http.StatusCreated, "")
	stalePush(t, f, "b.txt", false)

	if got := staleReviewerState(t, f, number, "wanda"); got != "changes_requested" {
		t.Fatalf("state after push: %s, want changes_requested", got)
	}
	resp, data = f.merge(t, "olivia", number, false)
	expectStatus(t, "merge with changes requested", resp, data, http.StatusConflict, "changes requested")
}

// The gate must run against the head it merges. The push goes straight into
// the bare repo, so the stored head_sha still says A when the merge starts.
// No GET runs in between, so only the merge itself can notice the new head.
func TestStaleGateUsesSyncedHead(t *testing.T) {
	f, number := staleSetup(t)

	resp, data := f.review(t, "wanda", number, "approved")
	expectStatus(t, "approve at A", resp, data, http.StatusCreated, "")
	headB := stalePush(t, f, "sneaky.txt", true)

	mainBefore := staleMainSHA(t, f)
	resp, data = f.merge(t, "olivia", number, false)
	expectStatus(t, "merge after unsynced push", resp, data, http.StatusConflict, "0 of 1 required approvals")
	if got := staleMainSHA(t, f); got != mainBefore {
		t.Fatalf("main moved on refused merge: %s -> %s", mainBefore, got)
	}

	// The merge synced the head, so the PR now shows B and a pending reviewer.
	pull := f.getPull(t, number)
	if pull["head_sha"] != headB {
		t.Fatalf("head_sha after merge attempt: %v, want %s", pull["head_sha"], headB)
	}
	if got := staleReviewerState(t, f, number, "wanda"); got != "pending" {
		t.Fatalf("state after merge attempt: %s, want pending", got)
	}
}

// The owner may still bypass a stale approval, and the merge then uses the
// synced head.
func TestStaleOwnerBypassMergesSyncedHead(t *testing.T) {
	f, number := staleSetup(t)

	resp, data := f.review(t, "wanda", number, "approved")
	expectStatus(t, "approve at A", resp, data, http.StatusCreated, "")
	headB := stalePush(t, f, "b.txt", true)

	resp, data = f.merge(t, "wanda", number, true)
	expectStatus(t, "writer bypass", resp, data, http.StatusForbidden, "only the repository owner can bypass required approvals")

	resp, data = f.merge(t, "olivia", number, true)
	expectStatus(t, "owner bypass", resp, data, http.StatusOK, "")
	merged := decodeMap(t, data)["pull"].(map[string]any)
	if merged["head_sha"] != headB {
		t.Fatalf("merged head: %v, want %s", merged["head_sha"], headB)
	}
	runGitCmd(t, staleRepoPath(t, f), "merge-base", "--is-ancestor", headB, "refs/heads/main")
}
