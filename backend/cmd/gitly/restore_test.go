package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitly/internal/backup"
	"gitly/internal/config"
	"gitly/internal/db"
	"gitly/internal/store"
)

const markerFile = "gitly.restore-in-progress"

// restoreEnv points the CLI at a data dir that does not exist yet.
func restoreEnv(t *testing.T) config.Config {
	t.Helper()
	clearMethodEnv(t)
	t.Setenv("GITLY_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("GITLY_STORAGE_TYPE", "local")
	t.Setenv("GITLY_TRUSTED_PROXIES", "")
	// A serve that wrongly starts fails fast instead of blocking the test.
	t.Setenv("GITLY_HTTP_ADDR", "256.0.0.1:bad")
	t.Setenv("GITLY_SSH_ADDR", "256.0.0.1:bad")
	return config.Load()
}

// writeBackup makes an archive with an empty database and an orphan repo.
func writeBackup(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "gitly.db")
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		name string
		body []byte
	}{{"gitly.db", raw}, {"repos/7.git/HEAD", []byte("x")}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(f.body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(f.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "backup.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCmdRestoreFlags(t *testing.T) {
	cfg := restoreEnv(t)
	for want, args := range map[string][]string{
		"--from is required":    {"restore", "--force"},
		"unexpected argument":   {"restore", "--from", "x", "extra"},
		"flag provided but not": {"restore", "--bogus"},
		"open archive":          {"restore", "--from", filepath.Join(t.TempDir(), "missing.tar.gz")},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("args %v: err = %v, want %q", args, err, want)
		}
	}
	if _, err := os.Stat(cfg.DataDir); err == nil {
		t.Error("a bad command line created the data directory")
	}
}

func TestCmdRestore(t *testing.T) {
	cfg := restoreEnv(t)
	path := writeBackup(t)
	if err := run([]string{"restore", "--from", path}); err != nil {
		t.Fatalf("restore into nothing: %v", err)
	}
	if err := run([]string{"restore", "--from", path}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("restore over data without --force: %v", err)
	}

	// "-" reads standard input.
	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	stdin := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = stdin }()
	if err := run([]string{"restore", "--from", "-", "--force"}); err != nil {
		t.Fatalf("restore from stdin: %v", err)
	}
	if m, _ := filepath.Glob(cfg.DBPath() + ".pre-restore-*"); len(m) != 1 {
		t.Errorf("saved databases = %v", m)
	}
}

func TestPrintRestoreReport(t *testing.T) {
	var out strings.Builder
	printRestoreReport(&out, &backup.Report{
		Users: 3, Repos: 2, DroppedOrphans: []string{`"8.git"`, `"9.git"`}, RemovedLocks: 1,
		Ended:      store.AuthCleanupResult{Sessions: 4, AuthTokens: 5, Challenges: 6},
		Warnings:   []string{"careful"},
		SavedPaths: []string{"/data/gitly.db.pre-restore-x"},
	})
	want := `Restore finished.
  users: 3
  repositories: 2
  repositories dropped, not in the database: 2 ("8.git", "9.git")
  stale lock files removed: 1
  sessions ended: 4
  invite and reset links ended: 5
  two-factor challenges ended: 6
Warning: careful
The old data was kept. You may delete it once the restored server works:
  /data/gitly.db.pre-restore-x
Access tokens, SSH keys and passwords are back to their state at backup time. Any that were revoked or changed since then are valid again, so review them.
`
	if out.String() != want {
		t.Errorf("report:\n%s\nwant:\n%s", out.String(), want)
	}
}

// While files are being moved, no command may open the database or create
// the directories: empty ones would take the place of the real data.
func TestCommandsRefuseInterruptedRestore(t *testing.T) {
	cfg := restoreEnv(t)
	t.Setenv("GITLY_SECRET_KEY", strings.Repeat("k", 32))
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.DataDir, markerFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"serve"},
		{"migrate"},
		{"admin", "create", "--username", "boss", "--email", "boss@example.com", "--password", "AdminPass123!"},
		{"admin", "set-email", "--username", "boss", "--email", "boss@example.com"},
		{"admin", "reset-2fa", "--username", "boss"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "run gitly restore again") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	for _, p := range []string{cfg.DBPath(), cfg.ReposDir()} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s was created", p)
		}
	}
}

func TestServeAndRestoreShareTheLock(t *testing.T) {
	cfg := restoreEnv(t)
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	lock, err := backup.AcquireLock(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"serve"}); !errors.Is(err, backup.ErrLocked) {
		t.Errorf("serve while locked: %v", err)
	}
	if _, err := os.Stat(cfg.DBPath()); err == nil {
		t.Error("serve opened the database without the lock")
	}
	if err := run([]string{"restore", "--from", writeBackup(t)}); !errors.Is(err, backup.ErrLocked) {
		t.Errorf("restore while locked: %v", err)
	}
	// migrate runs next to a live server.
	if err := run([]string{"migrate"}); err != nil {
		t.Errorf("migrate while locked: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}

	// serve gets past the lock now, fails on its addresses, and lets go.
	if err := run([]string{"serve"}); err == nil || errors.Is(err, backup.ErrLocked) {
		t.Errorf("serve with bad addresses: %v", err)
	}
	lock, err = backup.AcquireLock(cfg.DataDir)
	if err != nil {
		t.Fatalf("lock after serve ended: %v", err)
	}
	_ = lock.Release()
}
