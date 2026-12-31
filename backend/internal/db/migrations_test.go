package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// openAtVersion opens a new database with only the migrations up to and
// including the numbered one applied, as an older release left it.
func openAtVersion(t *testing.T, last string) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetMaxOpenConns(1)
	mustExec(t, conn, `PRAGMA foreign_keys = ON`)
	mustExec(t, conn, `CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`)
	files, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	for _, f := range files {
		name := strings.TrimPrefix(f, "migrations/")
		if name[:3] > last {
			break
		}
		raw, err := fs.ReadFile(migrationsFS, f)
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, conn, string(raw))
		mustExec(t, conn, `INSERT INTO schema_migrations VALUES (?, 'x')`, name)
	}
	return conn
}

func mustExec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatalf("exec %.80s: %v", query, err)
	}
}

// dump returns every row of query as strings, NULL included.
func dump(t *testing.T, conn *sql.DB, query string) []string {
	t.Helper()
	rows, err := conn.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%#v", vals))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func addUser(t *testing.T, conn *sql.DB, id int, role string) {
	t.Helper()
	mustExec(t, conn, `INSERT INTO users (id, username, email, display_name, role, created_at, updated_at)
		VALUES (?, ?, ?, 'x', ?, 'x', 'x')`, id, fmt.Sprintf("u%d", id), fmt.Sprintf("u%d@example.com", id), role)
}

// Migration 011 rebuilds two_factor_challenges. The failed-code limit and
// challenges in progress depend on its rows, so none may change.
func TestMigration011KeepsChallenges(t *testing.T) {
	conn := openAtVersion(t, "010")
	addUser(t, conn, 1, "user")
	addUser(t, conn, 2, "user")
	mustExec(t, conn, `INSERT INTO two_factor_challenges
		(id, user_id, token_hash, purpose, email_code_hash, email_code_expires_at, email_sent_at, attempts,
		 pending_password_hash, pending_display_name, expires_at, used_at, created_at)
		VALUES
		(3, 1, 'a', 'login', 'code', 'e1', 's1', 4, NULL, NULL, 'x1', NULL, 'c1'),
		(7, 2, 'b', 'reset', NULL, NULL, NULL, 2, 'pw', 'Name', 'x2', 'u2', 'c2'),
		(9, 1, 'c', 'email_enroll', NULL, NULL, NULL, 0, NULL, NULL, 'x3', NULL, 'c3')`)
	const cols = `PRAGMA table_info(two_factor_challenges)`
	const idx = `SELECT name, sql FROM sqlite_master WHERE type = 'index' AND tbl_name = 'two_factor_challenges' AND sql IS NOT NULL ORDER BY name`
	const all = `SELECT * FROM two_factor_challenges ORDER BY id`
	rows, columns, indexes := dump(t, conn, all), dump(t, conn, cols), dump(t, conn, idx)
	if len(rows) != 3 || len(indexes) != 2 {
		t.Fatalf("bad setup: %v %v", rows, indexes)
	}

	if err := Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	for name, c := range map[string][2][]string{
		"rows":    {rows, dump(t, conn, all)},
		"columns": {columns, dump(t, conn, cols)},
		"indexes": {indexes, dump(t, conn, idx)},
	} {
		if !reflect.DeepEqual(c[0], c[1]) {
			t.Errorf("%s changed:\nbefore %v\nafter  %v", name, c[0], c[1])
		}
	}

	insert := `INSERT INTO two_factor_challenges (user_id, token_hash, purpose, expires_at, created_at) VALUES (?, ?, ?, 'x', 'x')`
	mustExec(t, conn, insert, 1, "d", "step_up")
	if got := dump(t, conn, `SELECT id > 9, attempts FROM two_factor_challenges WHERE token_hash = 'd'`); len(got) != 1 || got[0] != dump(t, conn, `SELECT 1, 0`)[0] {
		t.Errorf("new row: %v", got)
	}
	for name, args := range map[string][]any{
		"unknown purpose": {1, "e", "bogus"},
		"duplicate token": {1, "a", "login"},
		"unknown user":    {99, "f", "login"},
	} {
		if _, err := conn.Exec(insert, args...); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	mustExec(t, conn, `DELETE FROM users WHERE id = 1`)
	if got := dump(t, conn, `SELECT id FROM two_factor_challenges`); len(got) != 1 {
		t.Errorf("challenges after user delete: %v, want only user 2's", got)
	}
}

// Migration 012 signs out only admins who have no second factor on.
func TestMigration012SignsOutAdminsWithoutSecondFactor(t *testing.T) {
	conn := openAtVersion(t, "011")
	for id, role := range map[int]string{1: "admin", 2: "admin", 3: "admin", 4: "admin", 5: "user"} {
		addUser(t, conn, id, role)
		mustExec(t, conn, `INSERT INTO sessions (id, user_id, token_hash, expires_at, last_seen_at, created_at) VALUES (?, ?, ?, 'x', 'x', 'x')`,
			id, id, fmt.Sprintf("s%d", id))
	}
	mustExec(t, conn, `INSERT INTO user_two_factor (user_id, totp_enabled_at, email_enabled_at, totp_pending_secret, updated_at) VALUES
		(2, 'x', NULL, NULL, 'x'), (3, NULL, 'x', NULL, 'x'), (4, NULL, NULL, x'01', 'x')`)

	if err := Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	got := dump(t, conn, `SELECT id, confirmed_until FROM sessions ORDER BY id`)
	want := dump(t, conn, `SELECT 2, NULL UNION ALL SELECT 3, NULL UNION ALL SELECT 5, NULL`)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sessions left = %v, want users 2 (TOTP), 3 (email), and 5 (not an admin)", got)
	}
}

func TestRecordedMigrations(t *testing.T) {
	ctx := context.Background()
	conn := openAtVersion(t, "003")
	known, unknown, err := RecordedMigrations(ctx, conn)
	if err != nil || len(known) != 3 || known[0] != "001_initial.sql" || len(unknown) != 0 {
		t.Fatalf("old database: %v, %v, %v", known, unknown, err)
	}
	mustExec(t, conn, `INSERT INTO schema_migrations VALUES ('999_future.sql', 'x')`)
	known, unknown, err = RecordedMigrations(ctx, conn)
	if err != nil || len(known) != 3 || !reflect.DeepEqual(unknown, []string{"999_future.sql"}) {
		t.Fatalf("newer database: %v, %v, %v", known, unknown, err)
	}

	// Reading must not create the table.
	mustExec(t, conn, `DROP TABLE schema_migrations`)
	for range 2 {
		if known, unknown, err = RecordedMigrations(ctx, conn); err != nil || len(known)+len(unknown) != 0 {
			t.Fatalf("no table: %v, %v, %v", known, unknown, err)
		}
	}
}
