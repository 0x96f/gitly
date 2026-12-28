package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Sentinel errors returned by Store methods.
var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrForbidden    = errors.New("forbidden")
	ErrInvalidInput = errors.New("invalid input")
)

// defaultSessionIdleTimeout is the session idle timeout a new Store uses
// until SetSessionIdleTimeout changes it.
const defaultSessionIdleTimeout = 24 * time.Hour

// Store wraps a SQLite database connection and provides Gitly's data access layer.
type Store struct {
	db *sql.DB
	// sessionIdleTimeout is how long a web session may go without a
	// request before GetSessionUser rejects it and cleanup deletes it.
	sessionIdleTimeout time.Duration
}

// New constructs a Store backed by db.
func New(db *sql.DB) *Store {
	return &Store{db: db, sessionIdleTimeout: defaultSessionIdleTimeout}
}

// SetSessionIdleTimeout sets how long a web session may go without a
// request before it is signed out. A value of zero or less keeps the
// current setting. Call it once at startup, before the Store is shared
// between goroutines: the field is not guarded by a lock.
func (s *Store) SetSessionIdleTimeout(d time.Duration) {
	if d > 0 {
		s.sessionIdleTimeout = d
	}
}

// DB returns the underlying *sql.DB handle.
func (s *Store) DB() *sql.DB {
	return s.db
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func formatTimeUTC(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func intToBool(v int) bool {
	return v != 0
}

func nullStringPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func nullInt64Ptr(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	v := ni.Int64
	return &v
}

func nullIntPtr(ni sql.NullInt64) *int {
	if !ni.Valid {
		return nil
	}
	v := int(ni.Int64)
	return &v
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "PRIMARY KEY constraint failed")
}

func isForeignKeyErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "FOREIGN KEY constraint failed")
}

func isCheckConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "CHECK constraint failed")
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.ToLower(s)) + "%"
}

func dedupInt64(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func sqlPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimRight(strings.Repeat("?,", n), ",")
}

func normalizePagination(page, perPage int) (int, int, int) {
	if page < 1 {
		page = 1
	}
	if perPage <= 0 {
		perPage = 30
	}
	if perPage > 100 {
		perPage = 100
	}
	offset := (page - 1) * perPage
	return page, perPage, offset
}
