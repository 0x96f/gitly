package backup

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gitly/internal/auth"
	"gitly/internal/config"
	"gitly/internal/store"
)

func TestRestoreIntoEmptyDataDir(t *testing.T) {
	cfg, root := emptyConfig(t)
	repo := filepath.Join(t.TempDir(), "1.git")
	sha := makeRepo(t, repo, "hello")
	key := hostKey(t)
	// The key and the files of a repo may come before the entries for the
	// database and the repos directory.
	entries := []entry{file(archiveKey, key)}
	entries = append(entries, treeEntries(t, repo, "repos/1.git")[1:]...)
	entries = append(entries, dir("repos/1.git"), dir("repos"), entry{name: archiveDB, body: reposDB(t, 1), typ: '0', mode: 0o666})

	rep, err := runRestore(cfg, archive(t, entries...), false)
	if err != nil {
		t.Fatalf("restore without --force into nothing: %v", err)
	}
	if rep.Users != 1 || rep.Repos != 1 || len(rep.Warnings) != 0 || len(rep.SavedPaths) != 0 || len(rep.DroppedOrphans) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	if got := gitCmd(t, "", "--git-dir="+filepath.Join(cfg.ReposDir(), "1.git"), "show", "main:file.txt"); got != "hello" {
		t.Fatalf("file.txt = %q", got)
	}
	if got := gitCmd(t, "", "--git-dir="+filepath.Join(cfg.ReposDir(), "1.git"), "rev-parse", "main"); got != sha {
		t.Fatalf("main = %s, want %s", got, sha)
	}
	if string(readFile(t, cfg.SSHHostKeyPath())) != key {
		t.Fatal("host key was not restored")
	}
	for p, v := range snapshot(t, root) {
		if p == "." {
			continue
		}
		mode, _, _ := strings.Cut(v, " ")
		if mode != "drwx------" && mode != "-rw-------" {
			t.Errorf("%s has mode %s", p, mode)
		}
		if strings.Contains(p, "gitly-restore") || strings.Contains(p, markerName) || strings.HasSuffix(p, "-wal") || strings.HasSuffix(p, "-shm") {
			t.Errorf("%s was left behind", p)
		}
	}
}

func TestRestoreKeepsOldData(t *testing.T) {
	cfg, _ := liveConfig(t)
	r := restorer{now: fixedNow, rename: os.Rename}
	raw := archive(t, file(archiveDB, string(reposDB(t))), dir("repos"), file(archiveKey, hostKey(t)))

	if _, err := r.restore(context.Background(), cfg, bytes.NewReader(raw), false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("restore over data without --force: %v", err)
	}
	rep, err := r.restore(context.Background(), cfg, bytes.NewReader(raw), true)
	if err != nil {
		t.Fatal(err)
	}
	const suffix = ".pre-restore-20260102T030405Z"
	saved := map[string]string{
		cfg.DBPath() + suffix:          "old db",
		cfg.DBPath() + suffix + "-wal": "old wal",
		cfg.DBPath() + suffix + "-shm": "old shm",
		cfg.ReposDir() + suffix:        "",
		cfg.SSHHostKeyPath() + suffix:  "old key",
	}
	for p, want := range saved {
		if !slices.Contains(rep.SavedPaths, p) {
			t.Errorf("%s is not in the report", p)
		}
		if want != "" && string(readFile(t, p)) != want {
			t.Errorf("%s has the wrong content", p)
		}
	}
	if len(rep.SavedPaths) != len(saved) {
		t.Errorf("saved paths = %v", rep.SavedPaths)
	}
	if got := readFile(t, filepath.Join(cfg.ReposDir()+suffix, "1.git", "HEAD")); string(got) != "old head" {
		t.Errorf("old repo HEAD = %q", got)
	}
	if got := readFile(t, filepath.Join(cfg.DataDir, "attachments", "a")); string(got) != "attachment" {
		t.Errorf("attachment = %q", got)
	}
	if empty, err := dirEmpty(cfg.ReposDir()); err != nil || !empty {
		t.Errorf("repos dir still holds old repositories (%v)", err)
	}
	st, _ := openLive(t, cfg)
	if users, err := st.ListUsers(context.Background(), true); err != nil || len(users) != 1 {
		t.Errorf("users = %v, %v", users, err)
	}

	// The same second again must not overwrite what was saved.
	rep, err = r.restore(context.Background(), cfg, bytes.NewReader(raw), true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rep.SavedPaths, cfg.DBPath()+".pre-restore-20260102T030406Z") {
		t.Errorf("second restore saved to %v", rep.SavedPaths)
	}
	if string(readFile(t, cfg.DBPath()+suffix)) != "old db" {
		t.Error("the first saved database was overwritten")
	}
}

func TestRestoreWithoutKeyOrRepos(t *testing.T) {
	cfg, _ := liveConfig(t)
	rep := mustRestore(t, cfg, archive(t, file(archiveDB, string(reposDB(t, 4)))))
	if string(readFile(t, cfg.SSHHostKeyPath())) != "old key" {
		t.Error("the live host key was replaced")
	}
	for _, w := range []string{"current one was kept", "no repos directory", "(IDs): 4"} {
		if !hasWarning(rep, w) {
			t.Errorf("no warning with %q in %q", w, rep.Warnings)
		}
	}
	if empty, err := dirEmpty(cfg.ReposDir()); err != nil || !empty {
		t.Errorf("repos dir is not empty (%v)", err)
	}

	cfg, _ = emptyConfig(t)
	if rep := mustRestore(t, cfg, archive(t, file(archiveDB, string(reposDB(t))), dir("repos"))); !hasWarning(rep, "makes a new one") {
		t.Errorf("warnings = %q", rep.Warnings)
	}
}

// Renames must move the real files, not a symlink to them.
func TestRestoreFollowsSymlinks(t *testing.T) {
	cfg, root := emptyConfig(t)
	writeFile(t, filepath.Join(root, "real", "the.db"), "old db")
	writeFile(t, filepath.Join(root, "real", "code", "1.git", "HEAD"), "old head")
	writeFile(t, cfg.SSHHostKeyPath(), "old key")
	if err := os.MkdirAll(filepath.Dir(cfg.DBPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{cfg.DBPath(): "../real/the.db", cfg.ReposDir(): filepath.Join(root, "real", "code")} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	mustRestore(t, cfg, archive(t, file(archiveDB, string(reposDB(t))), dir("repos")))
	for _, link := range []string{cfg.DBPath(), cfg.ReposDir()} {
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s is no longer a symlink (%v)", link, err)
		}
	}
	for _, pattern := range []string{"the.db.pre-restore-*", "code.pre-restore-*"} {
		if m, _ := filepath.Glob(filepath.Join(root, "real", pattern)); len(m) != 1 {
			t.Errorf("%s matches %v", pattern, m)
		}
	}
	st, _ := openLive(t, cfg)
	if users, err := st.ListUsers(context.Background(), true); err != nil || len(users) != 1 {
		t.Errorf("users = %v, %v", users, err)
	}
}

// The archive comes from the script that makes the real backups.
func TestRestoreArchiveFromBackupScript(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	deployDir, err := filepath.Abs("../../../deploy")
	if err != nil {
		t.Fatal(err)
	}
	src, _ := emptyConfig(t)
	if err := src.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	// The source database stays open, as on a live server.
	srcStore, srcConn := openLive(t, src)
	addRepos(t, srcStore, srcConn, 1, 2)
	sha := makeRepo(t, filepath.Join(src.ReposDir(), "1.git"), "from the backup")
	makeRepo(t, filepath.Join(src.ReposDir(), "2.git"), "second")
	// tar stores the second name of a file as a hard link entry.
	if err := os.Link(filepath.Join(src.ReposDir(), "1.git", "config"), filepath.Join(src.ReposDir(), "2.git", "linked")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, src.SSHHostKeyPath(), hostKey(t))

	const script = `
import sys
from pathlib import Path
sys.path.insert(0, sys.argv[1])
import backup
print(backup.create_backup_archive(Path(sys.argv[2]), Path(sys.argv[3]), Path(sys.argv[4])))`
	out, err := exec.Command(python, "-I", "-B", "-c", script, deployDir, src.DBPath(), src.DataDir, t.TempDir()).CombinedOutput()
	if err != nil {
		t.Fatalf("backup.py: %v\n%s", err, out)
	}
	raw := readFile(t, strings.TrimSpace(string(out)))

	cfg, _ := liveConfig(t)
	rep := mustRestore(t, cfg, raw)
	if rep.Repos != 2 || len(rep.Warnings) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	repo := "--git-dir=" + filepath.Join(cfg.ReposDir(), "1.git")
	if got := gitCmd(t, "", repo, "rev-parse", "main"); got != sha {
		t.Errorf("main = %s, want %s", got, sha)
	}
	if got := gitCmd(t, "", repo, "show", "main:file.txt"); got != "from the backup" {
		t.Errorf("file.txt = %q", got)
	}
	if got, want := readFile(t, filepath.Join(cfg.ReposDir(), "2.git", "linked")), readFile(t, filepath.Join(src.ReposDir(), "1.git", "config")); !bytes.Equal(got, want) {
		t.Error("the hard-linked file has the wrong content")
	}
	if !bytes.Equal(readFile(t, cfg.SSHHostKeyPath()), readFile(t, src.SSHHostKeyPath())) {
		t.Error("the host key differs")
	}
}

func TestRestoreCleansRepos(t *testing.T) {
	cfg, _ := emptyConfig(t)
	good := filepath.Join(t.TempDir(), "good.git")
	makeRepo(t, good, "x")
	entries := []entry{file(archiveDB, string(reposDB(t, 1, 2, 3, 4))), dir("repos")}
	entries = append(entries, treeEntries(t, good, "repos/1.git")...)
	entries = append(entries,
		file("repos/1.git/refs/heads/main.lock", ""),
		file("repos/1.git/packed-refs.lock", ""),
		entry{name: "repos/1.git/hooks/post-update", body: []byte("#!/bin/sh\n"), typ: '0', mode: 0o4777},
		// Repo 2 is broken. Repo 3 is only in the trash. Repo 4 is missing.
		dir("repos/2.git"), file("repos/2.git/HEAD", "ref: refs/heads/main\n"),
		file("repos/3.git.deleting-0a1b/HEAD", "x"),
		// No database row.
		file("repos/9.git/HEAD", "secret"),
		file("repos/8.git.deleting-ff/HEAD", "secret"),
		// Not names that Gitly uses.
		dir("repos/01.git"), dir("repos/0.git"), dir("repos/-1.git"), dir("repos/99999999999999999999.git"),
		dir("repos/evil\x1b[31m\n.git"), file("repos/4.git", "a file"), file("repos/notes.txt", "x"),
		dir("repos/3.git.deleting-XYZ"),
	)
	rep := mustRestore(t, cfg, archive(t, entries...))

	names, err := os.ReadDir(cfg.ReposDir())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range names {
		got = append(got, n.Name())
	}
	if want := []string{"1.git", "2.git", "3.git.deleting-0a1b"}; !slices.Equal(got, want) {
		t.Errorf("repos dir = %q, want %q", got, want)
	}
	if want := []string{`"8.git.deleting-ff"`, `"9.git"`}; !slices.Equal(rep.DroppedOrphans, want) {
		t.Errorf("orphans = %q, want %q", rep.DroppedOrphans, want)
	}
	if rep.Repos != 2 || rep.RemovedLocks != 2 {
		t.Errorf("repos = %d, locks = %d", rep.Repos, rep.RemovedLocks)
	}
	for _, w := range []string{"8 unexpected entries", "(IDs): 4", "repository 2 is damaged"} {
		if !hasWarning(rep, w) {
			t.Errorf("no warning with %q in %q", w, rep.Warnings)
		}
	}
	if hasWarning(rep, "repository 1 is") || hasWarning(rep, "\x1b") {
		t.Errorf("warnings = %q", rep.Warnings)
	}
	info, err := os.Stat(filepath.Join(cfg.ReposDir(), "1.git", "hooks", "post-update"))
	if err != nil || info.Mode() != 0o600 {
		t.Errorf("planted hook: %v, %v", info, err)
	}
}

func TestRestoreEndsSignIns(t *testing.T) {
	ctx := context.Background()
	key := strings.Repeat("k", 32)
	soon := time.Now().Add(time.Hour)
	raw := archive(t, dir("repos"), file(archiveDB, string(dbBytes(t, func(st *store.Store, conn *sql.DB) {
		u := addRepos(t, st, conn)
		if _, err := st.CreateSession(ctx, u.ID, "session", soon); err != nil {
			t.Fatal(err)
		}
		mustExec(t, conn, `INSERT INTO invite_tokens (user_id, token_hash, expires_at, created_at) VALUES (?, 'link', 'x', 'x')`, u.ID)
		if err := st.CreateTwoFactorChallenge(ctx, u.ID, "login", "challenge", soon); err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreatePAT(ctx, u.ID, "token", "gly_", "pat", nil, nil); err != nil {
			t.Fatal(err)
		}
		mustExec(t, conn, `INSERT INTO ssh_keys (user_id, title, public_key, fingerprint, created_at) VALUES (?, 'k', 'k', 'f', 'x')`, u.ID)
		box, err := auth.NewSecretBox(key)
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := box.Seal([]byte("secret"), auth.TOTPContext(u.ID))
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, conn, `INSERT INTO user_two_factor (user_id, totp_secret, totp_enabled_at, updated_at) VALUES (?, ?, 'x', 'x')`, u.ID, sealed)
	}))))

	for name, tc := range map[string]struct{ key, warning string }{
		"right key": {key, ""},
		"wrong key": {strings.Repeat("w", 32), "not the key they were made with"},
		"no key":    {"", "not set or too short"},
		"short key": {"short", "not set or too short"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _ := emptyConfig(t)
			cfg.SecretKey = tc.key
			rep := mustRestore(t, cfg, raw)
			if rep.Ended != (store.AuthCleanupResult{Sessions: 1, AuthTokens: 1, Challenges: 1}) {
				t.Errorf("ended = %+v", rep.Ended)
			}
			if tc.warning == "" && hasWarning(rep, "reset-2fa") {
				t.Errorf("warnings = %q", rep.Warnings)
			}
			if tc.warning != "" && !(hasWarning(rep, "1 authenticator") && hasWarning(rep, tc.warning) && hasWarning(rep, "gitly admin reset-2fa")) {
				t.Errorf("warnings = %q, want %q", rep.Warnings, tc.warning)
			}
			_, conn := openLive(t, cfg)
			for table, want := range map[string]int{"sessions": 0, "invite_tokens": 0, "two_factor_challenges": 0,
				"personal_access_tokens": 1, "ssh_keys": 1, "user_two_factor": 1} {
				var n int
				if err := conn.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != want {
					t.Errorf("%s has %d rows (%v), want %d", table, n, err, want)
				}
			}
		})
	}
}

func TestRestoreMigratesOlderDatabase(t *testing.T) {
	// Migration 001 alone is the first release.
	first := readFile(t, "../db/migrations/001_initial.sql")
	path := filepath.Join(t.TempDir(), "old.db")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, string(first))
	mustExec(t, conn, `CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`)
	mustExec(t, conn, `INSERT INTO schema_migrations VALUES ('001_initial.sql', 'x')`)
	mustExec(t, conn, `INSERT INTO users (username, email, created_at, updated_at) VALUES ('old', 'old@example.com', 'x', 'x')`)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	cfg, _ := emptyConfig(t)
	rep := mustRestore(t, cfg, archive(t, file(archiveDB, string(readFile(t, path))), dir("repos")))
	if rep.Users != 1 {
		t.Errorf("users = %d", rep.Users)
	}
	_, live := openLive(t, cfg)
	var n int
	if err := live.QueryRow(`SELECT COUNT(*) FROM user_two_factor`).Scan(&n); err != nil {
		t.Errorf("a table from a later migration is missing: %v", err)
	}
}

// Rows with a broken foreign key were live before the backup, so they must
// not stop a recovery.
func TestRestoreWarnsAboutForeignKeys(t *testing.T) {
	raw := archive(t, dir("repos"), file(archiveDB, string(dbBytes(t, func(_ *store.Store, conn *sql.DB) {
		mustExec(t, conn, `PRAGMA foreign_keys = OFF`)
		mustExec(t, conn, `INSERT INTO ssh_keys (user_id, title, public_key, fingerprint, created_at) VALUES (77, 'k', 'k', 'f', 'x')`)
	}))))
	cfg, _ := emptyConfig(t)
	if rep := mustRestore(t, cfg, raw); !hasWarning(rep, "1 database rows point to a row that does not exist") {
		t.Errorf("warnings = %q", rep.Warnings)
	}
}

func TestRestoreRefusesWhileLocked(t *testing.T) {
	cfg, root := liveConfig(t)
	before := snapshot(t, root)
	lock, err := AcquireLock(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runRestore(cfg, nil, true); !errors.Is(err, ErrLocked) {
		t.Fatalf("restore while locked: %v", err)
	}
	checkSame(t, before, snapshot(t, root))
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	mustRestore(t, cfg, archive(t, file(archiveDB, string(reposDB(t)))))
	if _, err := os.Stat(filepath.Join(cfg.DataDir, lockName)); err != nil {
		t.Errorf("the lock file was deleted: %v", err)
	}
}

func TestAcquireLockRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Symlink(target, filepath.Join(dir, lockName)); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireLock(dir); err == nil {
		t.Fatal("locked through a symlink")
	}
	if _, err := os.Lstat(target); err == nil {
		t.Fatal("the symlink target was created")
	}
}

func TestOwnerError(t *testing.T) {
	if err := ownerError("/data", 7, 7); err != nil {
		t.Fatalf("own directory: %v", err)
	}
	err := ownerError("/data", 3999999, 0)
	if err == nil || !strings.Contains(err.Error(), "run it as uid 3999999") {
		t.Fatalf("directory of another user: %v", err)
	}
}

// Each way the target can be unfit is found before the archive is read.
func TestRestoreRefusesBadTargets(t *testing.T) {
	for name, setup := range map[string]func(cfg config.Config){
		"is not a regular file": func(cfg config.Config) { _ = os.MkdirAll(cfg.DBPath(), 0o700) },
		"is not a directory":    func(cfg config.Config) { writeFile(t, cfg.ReposDir(), "x") },
	} {
		cfg, _ := emptyConfig(t)
		setup(cfg)
		if _, err := runRestore(cfg, nil, true); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("want %q, got %v", name, err)
		}
	}
}

func TestRestoreReportsLeftoverStaging(t *testing.T) {
	cfg, _ := liveConfig(t)
	old := filepath.Join(cfg.DataDir, ".gitly-restore-repos-0123456789abcdef")
	writeFile(t, filepath.Join(old, "x"), "x")
	rep := mustRestore(t, cfg, archive(t, file(archiveDB, string(reposDB(t)))))
	if !hasWarning(rep, old) {
		t.Errorf("warnings = %q", rep.Warnings)
	}
	if _, err := os.Stat(filepath.Join(old, "x")); err != nil {
		t.Errorf("the old staging directory was changed: %v", err)
	}
}

func TestSameDevice(t *testing.T) {
	dir := t.TempDir()
	if same, err := sameDevice(dir, filepath.Dir(dir)); err != nil || !same {
		t.Errorf("a plain directory: %v, %v", same, err)
	}
	// /dev is a mount of its own on Linux and macOS.
	if same, err := sameDevice("/dev", "/"); err != nil || same {
		t.Errorf("a mount point: %v, %v", same, err)
	}
}
