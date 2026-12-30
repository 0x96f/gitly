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

// TestCrossForkPRHeadStopsSyncingAfterAuthorLosesAccess checks that an open
// cross-fork PR stops copying commits from its head repo once the PR author
// can no longer read that repo. Otherwise readers of the base repo could see
// private commits the author was never allowed to share.
func TestCrossForkPRHeadStopsSyncingAfterAuthorLosesAccess(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	createUserViaAdmin(t, boss, "olivia", "olivia@example.com", "Password123!", "user")
	createUserViaAdmin(t, boss, "mallory", "mallory@example.com", "Password123!", "user")
	olivia := env.newClient()
	olivia.login("olivia", "Password123!")
	mallory := env.newClient()
	mallory.login("mallory", "Password123!")
	anon := env.newClient()

	// Olivia owns private repo X and lets mallory read it.
	resp, data := olivia.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "x", "init_readme": true, "is_private": true}, nil)
	expectStatus(t, "create x", resp, data, http.StatusCreated, "")
	resp, data = olivia.do(http.MethodPost, "/api/v1/repos/olivia/x/collaborators", map[string]string{"username": "mallory", "permission": "read"}, nil)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("add collaborator: %d %s", resp.StatusCode, data)
	}

	// Olivia pushes a feature branch to X.
	workDir := t.TempDir()
	remote := strings.Replace(env.srv.URL, "http://", "http://olivia:Password123!@", 1) + "/olivia/x.git"
	runGitCmd(t, workDir, "clone", remote, "x")
	xDir := filepath.Join(workDir, "x")
	runGitCmd(t, xDir, "checkout", "-b", "feat")
	commit := func(content, msg string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(xDir, "notes.txt"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitCmd(t, xDir, "add", "notes.txt")
		runGitCmd(t, xDir, "commit", "-m", msg)
		runGitCmd(t, xDir, "push", "origin", "feat")
		return strings.TrimSpace(runGitCmd(t, xDir, "rev-parse", "HEAD"))
	}
	commit("shared line\n", "Shared commit")

	// Mallory owns public repo Y and opens a PR into it with head olivia/x.
	resp, data = mallory.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "y", "init_readme": true, "is_private": false}, nil)
	expectStatus(t, "create y", resp, data, http.StatusCreated, "")
	yID := int64(decodeMap(t, data)["repo"].(map[string]any)["id"].(float64))
	resp, data = mallory.do(http.MethodPost, "/api/v1/repos/mallory/y/pulls", map[string]any{
		"title": "Mirror", "base_branch": "main", "head_branch": "feat", "head_repo": "olivia/x",
	}, nil)
	expectStatus(t, "open PR", resp, data, http.StatusCreated, "")
	number := int(decodeMap(t, data)["pull"].(map[string]any)["number"].(float64))
	prRef := fmt.Sprintf("refs/pull/%d/head", number)
	pullHead := func() string {
		t.Helper()
		sha, err := env.engine.ResolveRef(context.Background(), yID, prRef)
		if err != nil {
			t.Fatalf("resolve %s: %v", prRef, err)
		}
		return sha
	}

	// Normal case: while mallory can read X, a push to X syncs the PR head.
	allowed := commit("shared line\nallowed line\n", "Allowed commit")
	if got := pullHead(); got != allowed {
		t.Fatalf("PR head did not sync while author had access: got %s, want %s", got, allowed)
	}

	// Olivia removes mallory, then pushes a private commit.
	resp, data = olivia.do(http.MethodDelete, "/api/v1/repos/olivia/x/collaborators/mallory", nil, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove collaborator: %d %s", resp.StatusCode, data)
	}
	secret := commit("shared line\nallowed line\nSECRET-AFTER-REVOKE\n", "Private commit")

	if got := pullHead(); got != allowed {
		t.Fatalf("PR head moved to a commit the author cannot read: got %s, want %s (secret %s)", got, allowed, secret)
	}

	diffPath := fmt.Sprintf("/api/v1/repos/mallory/y/pulls/%d/diff", number)
	checkDiff := func(step string) {
		t.Helper()
		resp, data := anon.do(http.MethodGet, diffPath, nil, nil)
		expectStatus(t, step, resp, data, http.StatusOK, "")
		if strings.Contains(string(data), "SECRET-AFTER-REVOKE") || strings.Contains(string(data), secret) {
			t.Fatalf("%s: anonymous PR diff leaks the private commit: %s", step, data)
		}
		if head, _ := decodeMap(t, data)["head_sha"].(string); head != allowed {
			t.Fatalf("%s: diff head_sha = %q, want %q", step, head, allowed)
		}
	}
	checkDiff("anonymous diff after revoke")

	resp, data = anon.do(http.MethodGet, fmt.Sprintf("/api/v1/repos/mallory/y/pulls/%d", number), nil, nil)
	expectStatus(t, "anonymous get PR", resp, data, http.StatusOK, "")
	if strings.Contains(string(data), secret) {
		t.Fatalf("anonymous PR view leaks the private commit SHA: %s", data)
	}

	// Hostile: with refs/pull/<n>/head gone, the diff must not re-fetch from X.
	runGitCmd(t, env.engine.RepoPath(yID), "update-ref", "-d", prRef)
	resp, data = anon.do(http.MethodGet, diffPath, nil, nil)
	if strings.Contains(string(data), "SECRET-AFTER-REVOKE") || strings.Contains(string(data), secret) {
		t.Fatalf("diff after ref deletion leaks the private commit: %d %s", resp.StatusCode, data)
	}
	if sha, err := env.engine.ResolveRef(context.Background(), yID, prRef); err == nil && sha == secret {
		t.Fatalf("diff re-synced %s from the head repo after access was lost", prRef)
	}

	// Merge is refused before any sync.
	resp, data = mallory.do(http.MethodPost, fmt.Sprintf("/api/v1/repos/mallory/y/pulls/%d/merge", number), map[string]any{"strategy": "merge"}, nil)
	expectStatus(t, "merge after revoke", resp, data, http.StatusConflict, "the pull request author can no longer read the head repository or the base repository")
	if sha, err := env.engine.ResolveRef(context.Background(), yID, prRef); err == nil && sha == secret {
		t.Fatalf("merge synced %s from the head repo after access was lost", prRef)
	}
	if strings.Contains(runGitCmd(t, env.engine.RepoPath(yID), "log", "--all", "--format=%H"), secret) {
		t.Fatalf("base repo contains the private commit %s", secret)
	}
}
