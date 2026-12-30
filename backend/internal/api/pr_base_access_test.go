package api_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// prBaseCommit writes notes.txt in dir, commits it, pushes branch to origin,
// and returns the new commit SHA.
func prBaseCommit(t *testing.T, dir, branch, content, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, dir, "add", "notes.txt")
	runGitCmd(t, dir, "commit", "-m", msg)
	runGitCmd(t, dir, "push", "origin", branch)
	return strings.TrimSpace(runGitCmd(t, dir, "rev-parse", "HEAD"))
}

// TestCrossForkPRStopsSyncingAfterAuthorLosesBaseAccess checks that an open
// cross-fork PR into a private base repo stops copying commits from the fork
// once the PR author is removed from the base repo. The author still owns the
// fork, so only a check on the base repo stops new commits from reaching it.
func TestCrossForkPRStopsSyncingAfterAuthorLosesBaseAccess(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	createUserViaAdmin(t, boss, "olivia", "olivia@example.com", "Password123!", "user")
	createUserViaAdmin(t, boss, "carl", "carl@example.com", "Password123!", "user")
	olivia := env.newClient()
	olivia.login("olivia", "Password123!")
	carl := env.newClient()
	carl.login("carl", "Password123!")
	ctx := context.Background()

	// Olivia owns private repo b and adds carl as a write collaborator.
	resp, data := olivia.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "b", "init_readme": true, "is_private": true}, nil)
	expectStatus(t, "create b", resp, data, http.StatusCreated, "")
	bID := int64(decodeMap(t, data)["repo"].(map[string]any)["id"].(float64))
	resp, data = olivia.do(http.MethodPost, "/api/v1/repos/olivia/b/collaborators", map[string]string{"username": "carl", "permission": "write"}, nil)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("add collaborator: %d %s", resp.StatusCode, data)
	}

	// Carl forks b and pushes a feature branch to his fork.
	resp, data = carl.do(http.MethodPost, "/api/v1/repos/olivia/b/fork", nil, nil)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("fork: %d %s", resp.StatusCode, data)
	}
	workDir := t.TempDir()
	remote := strings.Replace(env.srv.URL, "http://", "http://carl:Password123!@", 1) + "/carl/b.git"
	runGitCmd(t, workDir, "clone", remote, "f")
	fDir := filepath.Join(workDir, "f")
	runGitCmd(t, fDir, "checkout", "-b", "feat")
	prBaseCommit(t, fDir, "feat", "first\n", "First commit")

	resp, data = carl.do(http.MethodPost, "/api/v1/repos/olivia/b/pulls", map[string]any{
		"title": "Feature", "base_branch": "main", "head_branch": "feat", "head_repo": "carl/b",
	}, nil)
	expectStatus(t, "open PR", resp, data, http.StatusCreated, "")
	number := int(decodeMap(t, data)["pull"].(map[string]any)["number"].(float64))
	prRef := fmt.Sprintf("refs/pull/%d/head", number)
	pullRef := func() string {
		t.Helper()
		sha, err := env.engine.ResolveRef(ctx, bID, prRef)
		if err != nil {
			t.Fatalf("resolve %s: %v", prRef, err)
		}
		return sha
	}
	pullHeadSHA := func(step string) string {
		t.Helper()
		resp, data := olivia.do(http.MethodGet, fmt.Sprintf("/api/v1/repos/olivia/b/pulls/%d", number), nil, nil)
		expectStatus(t, step, resp, data, http.StatusOK, "")
		return decodeMap(t, data)["pull"].(map[string]any)["head_sha"].(string)
	}

	// Dana can read b but not write to it.
	createUserViaAdmin(t, boss, "dana", "dana@example.com", "Password123!", "user")
	dana := env.newClient()
	dana.login("dana", "Password123!")
	resp, data = olivia.do(http.MethodPost, "/api/v1/repos/olivia/b/collaborators", map[string]string{"username": "dana", "permission": "read"}, nil)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("add reader: %d %s", resp.StatusCode, data)
	}
	checkBlocked := func(step string, viewer *apiClient, mergeable bool, reason string) {
		t.Helper()
		resp, data := viewer.do(http.MethodGet, fmt.Sprintf("/api/v1/repos/olivia/b/pulls/%d/diff", number), nil, nil)
		expectStatus(t, step, resp, data, http.StatusOK, "")
		body := decodeMap(t, data)
		if got, ok := body["merge_blocked_reason"].(string); !ok || got != reason {
			t.Fatalf("%s: merge_blocked_reason = %#v, want %q", step, body["merge_blocked_reason"], reason)
		}
		if got := body["mergeable"]; got != mergeable {
			t.Fatalf("%s: mergeable = %v, want %v", step, got, mergeable)
		}
	}

	// Control: while carl can read b, a push to the fork syncs the PR.
	allowed := prBaseCommit(t, fDir, "feat", "first\nallowed\n", "Allowed commit")
	if got := pullRef(); got != allowed {
		t.Fatalf("PR ref did not sync while author had access: got %s, want %s", got, allowed)
	}
	if got := pullHeadSHA("get PR before removal"); got != allowed {
		t.Fatalf("PR head_sha did not sync while author had access: got %s, want %s", got, allowed)
	}

	checkBlocked("writer diff of ordinary PR", olivia, true, "")

	// Olivia removes carl. Carl keeps his fork and pushes another commit.
	resp, data = olivia.do(http.MethodDelete, "/api/v1/repos/olivia/b/collaborators/carl", nil, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove collaborator: %d %s", resp.StatusCode, data)
	}
	late := prBaseCommit(t, fDir, "feat", "first\nallowed\nAFTER-REMOVAL\n", "Commit after removal")

	if got := pullRef(); got != allowed {
		t.Fatalf("PR ref moved after author lost base access: got %s, want %s (late %s)", got, allowed, late)
	}
	if got := pullHeadSHA("get PR after removal"); got != allowed {
		t.Fatalf("PR head_sha moved after author lost base access: got %s, want %s (late %s)", got, allowed, late)
	}

	// Only writers learn why the PR cannot be merged.
	checkBlocked("writer diff after removal", olivia, false, "author_access_lost")
	checkBlocked("reader diff after removal", dana, false, "")

	// The owner's merge is refused before any sync.
	resp, data = olivia.do(http.MethodPost, fmt.Sprintf("/api/v1/repos/olivia/b/pulls/%d/merge", number), map[string]any{"strategy": "merge"}, nil)
	expectStatus(t, "merge after removal", resp, data, http.StatusConflict, "the pull request author can no longer read the head repository or the base repository")
	if got := pullRef(); got != allowed {
		t.Fatalf("merge synced %s after author lost base access: got %s", prRef, got)
	}
	if strings.Contains(runGitCmd(t, env.engine.RepoPath(bID), "log", "--all", "--format=%H"), late) {
		t.Fatalf("base repo contains the commit pushed after removal %s", late)
	}
}
