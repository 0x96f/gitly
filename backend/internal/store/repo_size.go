package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SetRepoDiskSize records a repository's measured size on disk, in bytes.
// A negative size is stored as 0. It returns ErrNotFound when the repo does
// not exist.
func (s *Store) SetRepoDiskSize(ctx context.Context, repoID, size int64) error {
	if size < 0 {
		size = 0
	}
	res, err := s.db.ExecContext(ctx, `UPDATE repositories SET disk_size = ? WHERE id = ?`, size, repoID)
	if err != nil {
		return fmt.Errorf("set repo disk size: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set repo disk size: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// RepoDiskSize returns a repository's recorded size on disk, in bytes. It
// returns ErrNotFound when the repo does not exist.
func (s *Store) RepoDiskSize(ctx context.Context, repoID int64) (int64, error) {
	var size int64
	err := s.db.QueryRowContext(ctx, `SELECT disk_size FROM repositories WHERE id = ?`, repoID).Scan(&size)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("get repo disk size: %w", err)
	}
	return size, nil
}

// OwnerRepoDiskUsage returns the total recorded size on disk, in bytes, of
// the repositories ownerID owns, leaving out excludeRepoID. Pass the repo
// being pushed to as excludeRepoID, so its own size can be measured fresh.
// Pass 0 to count every repo.
func (s *Store) OwnerRepoDiskUsage(ctx context.Context, ownerID, excludeRepoID int64) (int64, error) {
	var total int64
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(disk_size), 0) FROM repositories
		WHERE owner_id = ? AND id != ?`,
		ownerID, excludeRepoID,
	).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("sum owner repo disk usage: %w", err)
	}
	return total, nil
}

// ListRepoIDs returns the IDs of all repositories in ascending order. The
// server uses it at startup to measure repo sizes.
func (s *Store) ListRepoIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM repositories ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list repo ids: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan repo id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list repo ids: %w", err)
	}
	return ids, nil
}

// RepoExists reports whether a repository row with repoID exists. The trash
// sweep uses it to tell a deleted repository from a live one.
func (s *Store) RepoExists(ctx context.Context, repoID int64) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM repositories WHERE id = ?`, repoID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check repo exists: %w", err)
	}
	return true, nil
}
