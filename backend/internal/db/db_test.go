package db

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenAndMigrate(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sub", "gitly.db")
	conn, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer conn.Close()

	// Check file permissions are 0600.
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("Stat(%q) error = %v", dbPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("db perm = %o, want 0600", perm)
	}

	// Check pragmas.
	var journalMode string
	if err := conn.QueryRow(`PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode error = %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var fk int
	if err := conn.QueryRow(`PRAGMA foreign_keys;`).Scan(&fk); err != nil {
		t.Fatalf("PRAGMA foreign_keys error = %v", err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fk)
	}

	var busy int
	if err := conn.QueryRow(`PRAGMA busy_timeout;`).Scan(&busy); err != nil {
		t.Fatalf("PRAGMA busy_timeout error = %v", err)
	}
	if busy != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", busy)
	}

	// Verify all expected tables exist.
	expectedTables := []string{
		"schema_migrations",
		"users",
		"invite_tokens",
		"sessions",
		"ssh_keys",
		"personal_access_tokens",
		"repositories",
		"repo_collaborators",
		"stars",
		"watches",
		"labels",
		"issues",
		"issue_comments",
		"issue_labels",
		"issue_assignees",
		"pull_requests",
		"pr_comments",
		"pr_reviews",
		"pr_inline_comments",
		"pr_labels",
		"pr_assignees",
		"attachments",
		"pinned_repos",
	}
	for _, tbl := range expectedTables {
		var name string
		err := conn.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name)
		if err != nil {
			t.Fatalf("table %q missing: %v", tbl, err)
		}
	}

	// Idempotent migration re-run.
	if err := Migrate(conn); err != nil {
		t.Fatalf("second Migrate() error = %v", err)
	}
}

func TestConstraintsAndCascades(t *testing.T) {
	conn, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) error = %v", err)
	}
	defer conn.Close()

	now := time.Now().UTC().Format(time.RFC3339)

	// Insert user.
	res, err := conn.Exec(`INSERT INTO users (username, email, display_name, role, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"Alice", "Alice@Example.com", "Alice", "admin", now, now)
	if err != nil {
		t.Fatalf("insert user error = %v", err)
	}
	userID, _ := res.LastInsertId()

	// Case-insensitive unique username constraint.
	if _, err := conn.Exec(`INSERT INTO users (username, email, display_name, role, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"alice", "other@example.com", "Alice2", "user", now, now); err == nil {
		t.Fatalf("expected case-insensitive username uniqueness error")
	}

	// Invalid role check constraint.
	if _, err := conn.Exec(`INSERT INTO users (username, email, display_name, role, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"bob", "bob@example.com", "Bob", "superadmin", now, now); err == nil {
		t.Fatalf("expected role CHECK constraint error")
	}

	// Insert repo + session + ssh key, then delete user and check cascade.
	if _, err := conn.Exec(`INSERT INTO sessions (user_id, token_hash, expires_at, last_seen_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		userID, "hash1", now, now, now); err != nil {
		t.Fatalf("insert session error = %v", err)
	}
	repoRes, err := conn.Exec(`INSERT INTO repositories (owner_id, name, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		userID, "demo", now, now)
	if err != nil {
		t.Fatalf("insert repo error = %v", err)
	}
	repoID, _ := repoRes.LastInsertId()

	// A user cannot have two pins at the same position.
	if _, err := conn.Exec(`INSERT INTO pinned_repos (user_id, repo_id, position, created_at) VALUES (?, ?, ?, ?)`,
		userID, repoID, 0, now); err != nil {
		t.Fatalf("insert pinned repo error = %v", err)
	}
	otherRes, err := conn.Exec(`INSERT INTO repositories (owner_id, name, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		userID, "other", now, now)
	if err != nil {
		t.Fatalf("insert second repo error = %v", err)
	}
	otherID, _ := otherRes.LastInsertId()
	if _, err := conn.Exec(`INSERT INTO pinned_repos (user_id, repo_id, position, created_at) VALUES (?, ?, ?, ?)`,
		userID, otherID, 0, now); err == nil {
		t.Fatalf("expected UNIQUE(user_id, position) error for pinned_repos")
	}

	if _, err := conn.Exec(`DELETE FROM users WHERE id = ?`, userID); err != nil {
		t.Fatalf("delete user error = %v", err)
	}

	var count int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("sessions count = %d, err = %v; want 0", count, err)
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM repositories`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("repositories count = %d, err = %v; want 0", count, err)
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM pinned_repos`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("pinned_repos count = %d, err = %v; want 0", count, err)
	}
}
