package api_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitly/internal/db"
)

// failRepoUpdates makes every UPDATE of the repositories table fail, through
// a second connection to the test database.
func failRepoUpdates(t *testing.T, env *testEnv) {
	t.Helper()
	conn, err := db.Open(env.cfg.DBPath())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TRIGGER fail_repo_update BEFORE UPDATE ON repositories BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
}

// createRepoForPush creates owner/name through the API and returns its ID.
func createRepoForPush(t *testing.T, env *testEnv, c *apiClient, name string, initReadme bool) int64 {
	t.Helper()
	resp, data := c.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": name, "init_readme": initReadme}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}
	return int64(decodeMap(t, data)["repo"].(map[string]any)["id"].(float64))
}

// A store error after a push is logged with the repo ID. The push itself
// still succeeds, since OnPush has no way to fail it.
func TestOnPushLogsStoreErrors(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	repoID := createRepoForPush(t, env, boss, "app", true)

	failRepoUpdates(t, env)
	logs := captureLog(t)
	env.apiSrv.Transport().OnPush(context.Background(), repoID, 1)

	want := fmt.Sprintf("post-push: repo %d: touch updated_at:", repoID)
	if !strings.Contains(logs.String(), want) || !strings.Contains(logs.String(), "boom") {
		t.Fatalf("expected log line %q with the store error, got:\n%s", want, logs.String())
	}
}

// When the first push uses a branch other than the default, OnPush adopts
// it. If saving that to the database fails, Git HEAD must point back at the
// old default branch, so Git and the database agree.
func TestOnPushRestoresHeadWhenDefaultBranchSaveFails(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	repoID := createRepoForPush(t, env, boss, "empty", false)

	before, err := env.engine.DefaultBranch(context.Background(), repoID)
	if err != nil {
		t.Fatalf("DefaultBranch: %v", err)
	}

	// Push a branch with another name straight into the bare repository.
	work := t.TempDir()
	runGitCmd(t, work, "init", "-q", "-b", "trunk")
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, work, "add", "a.txt")
	runGitCmd(t, work, "commit", "-q", "-m", "first")
	runGitCmd(t, work, "push", "-q", env.engine.RepoPath(repoID), "trunk")
	if before == "trunk" {
		t.Fatalf("test needs a default branch other than trunk")
	}

	failRepoUpdates(t, env)
	logs := captureLog(t)
	env.apiSrv.Transport().OnPush(context.Background(), repoID, 1)

	if want := fmt.Sprintf("post-push: repo %d: save default branch \"trunk\":", repoID); !strings.Contains(logs.String(), want) {
		t.Fatalf("expected log line %q, got:\n%s", want, logs.String())
	}
	after, err := env.engine.DefaultBranch(context.Background(), repoID)
	if err != nil {
		t.Fatalf("DefaultBranch: %v", err)
	}
	if after != before {
		t.Fatalf("HEAD: expected %q after a failed save, got %q", before, after)
	}
}
