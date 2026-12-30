package api_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitly/internal/db"
)

// countRows runs a COUNT query on a second handle to the test database.
func countRows(t *testing.T, env *testEnv, query string, args ...any) int {
	t.Helper()
	conn, err := db.Open(env.cfg.DBPath())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer conn.Close()
	var n int
	if err := conn.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

// moveToTrash renames a repo directory to a trash name, as a delete that
// crashed after TrashRepo would leave it.
func moveToTrash(t *testing.T, env *testEnv, repoID int64, suffix string) string {
	t.Helper()
	trash := env.engine.RepoPath(repoID) + ".deleting-" + suffix
	if err := os.Rename(env.engine.RepoPath(repoID), trash); err != nil {
		t.Fatalf("rename to trash: %v", err)
	}
	return trash
}

// Maintenance deletes expired sessions, removes trash of deleted repos, and
// restores trash of repos whose row survived a crash during delete.
func TestRunMaintenanceCleansSessionsAndTrash(t *testing.T) {
	env := newTestEnv(t)
	boss := env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	c := env.newClient()
	c.loginAdmin("boss", "AdminPass123!")
	ctx := context.Background()

	if _, err := env.store.CreateSession(ctx, boss.ID, "expired-hash", time.Now().Add(-time.Hour)); err != nil {
		t.Fatalf("CreateSession expired: %v", err)
	}
	if _, err := env.store.CreateSession(ctx, boss.ID, "live-hash", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("CreateSession live: %v", err)
	}

	liveID := createRepoForPush(t, env, c, "live", true)
	mainBefore, err := env.engine.ResolveRef(ctx, liveID, "refs/heads/main")
	if err != nil {
		t.Fatalf("ResolveRef: %v", err)
	}
	goneID := createRepoForPush(t, env, c, "gone", true)

	// "live": the process crashed after moving the files aside, so the
	// row is still there.
	liveTrash := moveToTrash(t, env, liveID, "0a1b")
	// "gone": the row was deleted, but removing the files failed.
	goneTrash := moveToTrash(t, env, goneID, "2c3d")
	if err := env.store.DeleteRepo(ctx, goneID); err != nil {
		t.Fatalf("DeleteRepo: %v", err)
	}

	logs := captureLog(t)
	env.apiSrv.RunMaintenance(ctx)

	if n := countRows(t, env, `SELECT COUNT(*) FROM sessions WHERE token_hash = 'expired-hash'`); n != 0 {
		t.Fatalf("expired session not deleted")
	}
	if n := countRows(t, env, `SELECT COUNT(*) FROM sessions WHERE token_hash = 'live-hash'`); n != 1 {
		t.Fatalf("live session deleted")
	}
	if _, err := os.Stat(goneTrash); !os.IsNotExist(err) {
		t.Fatalf("trash of deleted repo still exists: %v", err)
	}
	if _, err := os.Stat(liveTrash); !os.IsNotExist(err) {
		t.Fatalf("trash of live repo not restored: %v", err)
	}
	if got, err := env.engine.ResolveRef(ctx, liveID, "refs/heads/main"); err != nil || got != mainBefore {
		t.Fatalf("live repo main after maintenance = %q, %v; want %q", got, err, mainBefore)
	}
	resp, data := c.do(http.MethodGet, "/api/v1/repos/boss/live/branches", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list branches of restored repo: %d %s", resp.StatusCode, data)
	}
	out := logs.String()
	for _, want := range []string{"maintenance: deleted 1 expired sessions", "maintenance: restored repository files from " + liveTrash} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %q:\n%s", want, out)
		}
	}
}

// Trash of a live repo whose directory exists is left alone, so a sweep can
// never remove the only copy of a repo's data.
func TestRunMaintenanceLeavesTrashOfPresentRepo(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	c := env.newClient()
	c.loginAdmin("boss", "AdminPass123!")
	id := createRepoForPush(t, env, c, "app", true)

	stray := env.engine.RepoPath(id) + ".deleting-ab"
	if err := os.MkdirAll(filepath.Join(stray, "objects"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	logs := captureLog(t)
	env.apiSrv.RunMaintenance(context.Background())
	if _, err := os.Stat(stray); err != nil {
		t.Fatalf("trash of present repo removed: %v", err)
	}
	if !strings.Contains(logs.String(), "maintenance: left "+stray+" in place") {
		t.Fatalf("no log line for kept trash:\n%s", logs.String())
	}
}

// BackfillRepoSizes records the size of repos created before sizes were
// recorded, and skips a repo row with no directory.
func TestBackfillRepoSizes(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	c := env.newClient()
	c.loginAdmin("boss", "AdminPass123!")
	ctx := context.Background()
	id := createRepoForPush(t, env, c, "app", true)
	missingID := createRepoForPush(t, env, c, "missing", false)
	if err := os.RemoveAll(env.engine.RepoPath(missingID)); err != nil {
		t.Fatalf("remove repo dir: %v", err)
	}
	for _, rid := range []int64{id, missingID} {
		if err := env.store.SetRepoDiskSize(ctx, rid, 0); err != nil {
			t.Fatalf("SetRepoDiskSize: %v", err)
		}
	}

	env.apiSrv.BackfillRepoSizes(ctx)

	if size, err := env.store.RepoDiskSize(ctx, id); err != nil || size <= 0 {
		t.Fatalf("disk_size after backfill = %d, %v; want > 0", size, err)
	}
	if size, err := env.store.RepoDiskSize(ctx, missingID); err != nil || size != 0 {
		t.Fatalf("disk_size of repo without directory = %d, %v; want 0", size, err)
	}
}

// StartMaintenance runs the cleanup and the size backfill in the background
// at start, and Stop ends the loop.
func TestStartMaintenanceRunsAtStartAndStops(t *testing.T) {
	env := newTestEnv(t)
	boss := env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	c := env.newClient()
	c.loginAdmin("boss", "AdminPass123!")
	ctx := context.Background()
	id := createRepoForPush(t, env, c, "app", true)
	if err := env.store.SetRepoDiskSize(ctx, id, 0); err != nil {
		t.Fatalf("SetRepoDiskSize: %v", err)
	}
	if _, err := env.store.CreateSession(ctx, boss.ID, "expired-hash", time.Now().Add(-time.Hour)); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	m := env.apiSrv.StartMaintenance(ctx, time.Hour)
	deadline := time.Now().Add(10 * time.Second)
	for {
		size, err := env.store.RepoDiskSize(ctx, id)
		if err != nil {
			t.Fatalf("RepoDiskSize: %v", err)
		}
		if size > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("size backfill did not run")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := m.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if n := countRows(t, env, `SELECT COUNT(*) FROM sessions WHERE token_hash = 'expired-hash'`); n != 0 {
		t.Fatalf("expired session not deleted at start")
	}
}
