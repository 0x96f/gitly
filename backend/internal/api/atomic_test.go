package api_test

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitly/internal/db"
)

// atomicFixture is a repo "boss/atomic" with branches main and feat, created
// through the API and pushed over Git HTTP.
type atomicFixture struct {
	env    *testEnv
	boss   *apiClient
	repoID int64
	// sql is a second handle on the server's database file. Tests use it to
	// install triggers that make a store write fail.
	sql *sql.DB
}

func newAtomicFixture(t *testing.T) *atomicFixture {
	t.Helper()
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	resp, data := boss.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "atomic", "init_readme": true}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}
	repoID := int64(decodeMap(t, data)["repo"].(map[string]any)["id"].(float64))

	workDir := t.TempDir()
	remote := strings.Replace(env.srv.URL, "http://", "http://boss:"+boss.gitToken()+"@", 1) + "/boss/atomic.git"
	runGitCmd(t, workDir, "clone", remote, "repo")
	repoDir := filepath.Join(workDir, "repo")
	runGitCmd(t, repoDir, "checkout", "-b", "feat")
	if err := os.WriteFile(filepath.Join(repoDir, "feat.txt"), []byte("feat\n"), 0o600); err != nil {
		t.Fatalf("write feat.txt: %v", err)
	}
	runGitCmd(t, repoDir, "add", "feat.txt")
	runGitCmd(t, repoDir, "commit", "-m", "Add feat.txt")
	runGitCmd(t, repoDir, "push", "origin", "feat")

	conn, err := db.Open(env.cfg.DBPath())
	if err != nil {
		t.Fatalf("open second db handle: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return &atomicFixture{env: env, boss: boss, repoID: repoID, sql: conn}
}

func (f *atomicFixture) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := f.sql.Exec(query); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func (f *atomicFixture) branchSHA(t *testing.T, branch string) (string, bool) {
	t.Helper()
	sha, err := f.env.engine.ResolveRef(context.Background(), f.repoID, "refs/heads/"+branch)
	if err != nil {
		return "", false
	}
	return sha, true
}

// A failed database write during a merge must leave Git untouched: the base
// branch stays where it was and the head branch is not deleted.
func TestMergeLeavesGitUnchangedWhenDatabaseFails(t *testing.T) {
	f := newAtomicFixture(t)

	resp, data := f.boss.do(http.MethodPost, "/api/v1/repos/boss/atomic/pulls", map[string]any{
		"title": "Feat", "base_branch": "main", "head_branch": "feat",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create PR: %d %s", resp.StatusCode, data)
	}
	mainBefore, _ := f.branchSHA(t, "main")

	f.exec(t, `CREATE TRIGGER fail_merge BEFORE UPDATE OF state ON pull_requests
		WHEN NEW.state = 'merged' BEGIN SELECT RAISE(ABORT, 'boom'); END`)

	resp, data = f.boss.do(http.MethodPost, "/api/v1/repos/boss/atomic/pulls/1/merge", map[string]any{
		"strategy": "merge", "delete_branch": true,
	}, nil)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("merge succeeded despite database failure: %s", data)
	}
	if got, _ := f.branchSHA(t, "main"); got != mainBefore {
		t.Fatalf("main moved to %s after failed merge, want %s", got, mainBefore)
	}
	if _, ok := f.branchSHA(t, "feat"); !ok {
		t.Fatalf("head branch deleted after failed merge")
	}
	resp, data = f.boss.do(http.MethodGet, "/api/v1/repos/boss/atomic/pulls/1", nil, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["pull"].(map[string]any)["state"] != "open" {
		t.Fatalf("PR not open after failed merge: %d %s", resp.StatusCode, data)
	}

	// With the database working again, the same merge succeeds.
	f.exec(t, `DROP TRIGGER fail_merge`)
	resp, data = f.boss.do(http.MethodPost, "/api/v1/repos/boss/atomic/pulls/1/merge", map[string]any{
		"strategy": "merge", "delete_branch": true,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("merge after fix: %d %s", resp.StatusCode, data)
	}
	if got, _ := f.branchSHA(t, "main"); got == mainBefore {
		t.Fatalf("main did not move after a successful merge")
	}
	if _, ok := f.branchSHA(t, "feat"); ok {
		t.Fatalf("head branch kept after merge with delete_branch")
	}
}

// When Git cannot move HEAD, the default branch in the database must not change.
func TestUpdateDefaultBranchLeavesDatabaseUnchangedWhenGitFails(t *testing.T) {
	f := newAtomicFixture(t)
	ctx := context.Background()

	lockPath := filepath.Join(f.env.engine.RepoPath(f.repoID), "HEAD.lock")
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatalf("create HEAD.lock: %v", err)
	}

	resp, data := f.boss.do(http.MethodPatch, "/api/v1/repos/boss/atomic", map[string]any{
		"default_branch": "feat", "description": "changed",
	}, nil)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("update succeeded despite Git failure: %s", data)
	}
	resp, data = f.boss.do(http.MethodGet, "/api/v1/repos/boss/atomic", nil, nil)
	repo := decodeMap(t, data)["repo"].(map[string]any)
	if resp.StatusCode != http.StatusOK || repo["default_branch"] != "main" || repo["description"] != "" {
		t.Fatalf("repo changed after failed update: %d %s", resp.StatusCode, data)
	}
	if head, err := f.env.engine.DefaultBranch(ctx, f.repoID); err != nil || head != "main" {
		t.Fatalf("HEAD = %q, %v; want main", head, err)
	}

	if err := os.Remove(lockPath); err != nil {
		t.Fatalf("remove HEAD.lock: %v", err)
	}
	resp, data = f.boss.do(http.MethodPatch, "/api/v1/repos/boss/atomic", map[string]any{"default_branch": "feat"}, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["repo"].(map[string]any)["default_branch"] != "feat" {
		t.Fatalf("update after fix: %d %s", resp.StatusCode, data)
	}
	if head, err := f.env.engine.DefaultBranch(ctx, f.repoID); err != nil || head != "feat" {
		t.Fatalf("HEAD = %q, %v; want feat", head, err)
	}
}

// When the files of a deleted repo cannot be removed, the repo must still be
// gone from its path, and the trash janitor must remove the leftovers later.
func TestDeleteRepoMovesFilesAsideWhenRemovalFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	f := newAtomicFixture(t)
	reposDir := f.env.cfg.ReposDir()
	repoPath := f.env.engine.RepoPath(f.repoID)

	if err := os.Chmod(filepath.Join(repoPath, "objects"), 0o555); err != nil {
		t.Fatalf("chmod objects: %v", err)
	}
	restorePerms := func() {
		matches, _ := filepath.Glob(filepath.Join(reposDir, "*", "objects"))
		for _, m := range matches {
			_ = os.Chmod(m, 0o755)
		}
	}
	t.Cleanup(restorePerms)

	resp, data := f.boss.do(http.MethodDelete, "/api/v1/repos/boss/atomic", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete repo: %d %s", resp.StatusCode, data)
	}
	if _, err := os.Stat(repoPath); !os.IsNotExist(err) {
		t.Fatalf("repo dir still at %s after delete: %v", repoPath, err)
	}
	trash, _ := filepath.Glob(filepath.Join(reposDir, "*.git.deleting-*"))
	if len(trash) != 1 {
		t.Fatalf("want one trash dir after failed purge, got %v", trash)
	}

	restorePerms()
	f.env.apiSrv.RunMaintenance(context.Background())
	if _, err := os.Stat(trash[0]); !os.IsNotExist(err) {
		t.Fatalf("trash dir %s still exists after maintenance: %v", trash[0], err)
	}
}

// When the database delete fails, the repo files go back to their path and
// the repo keeps working.
func TestDeleteRepoRestoresFilesWhenDatabaseFails(t *testing.T) {
	f := newAtomicFixture(t)
	reposDir := f.env.cfg.ReposDir()
	repoPath := f.env.engine.RepoPath(f.repoID)
	mainBefore, _ := f.branchSHA(t, "main")

	f.exec(t, `CREATE TRIGGER fail_repo_delete BEFORE DELETE ON repositories
		BEGIN SELECT RAISE(ABORT, 'boom'); END`)

	resp, data := f.boss.do(http.MethodDelete, "/api/v1/repos/boss/atomic", nil, nil)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("delete succeeded despite database failure: %s", data)
	}
	if _, err := os.Stat(repoPath); err != nil {
		t.Fatalf("repo dir not back at %s: %v", repoPath, err)
	}
	if trash, _ := filepath.Glob(filepath.Join(reposDir, "*.git.deleting-*")); len(trash) != 0 {
		t.Fatalf("trash left after restore: %v", trash)
	}
	if got, _ := f.branchSHA(t, "main"); got != mainBefore {
		t.Fatalf("main = %s after restore, want %s", got, mainBefore)
	}
	resp, data = f.boss.do(http.MethodGet, "/api/v1/repos/boss/atomic/branches", nil, nil)
	if resp.StatusCode != http.StatusOK || len(decodeMap(t, data)["branches"].([]any)) != 2 {
		t.Fatalf("repo not readable after failed delete: %d %s", resp.StatusCode, data)
	}
}
