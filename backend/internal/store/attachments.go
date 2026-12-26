package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Attachment represents an uploaded file associated with a repository.
type Attachment struct {
	ID          string `json:"id"`
	RepoID      int64  `json:"-"`
	UploaderID  int64  `json:"-"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	StoragePath string `json:"-"`
	CreatedAt   string `json:"created_at"`
}

// ErrQuotaExceeded is returned by CreateAttachmentWithinQuota when the new
// attachment would take the uploader over their attachment quota.
var ErrQuotaExceeded = errors.New("attachment quota exceeded")

// CreateAttachment records metadata for an uploaded repository attachment,
// without a quota check.
func (s *Store) CreateAttachment(
	ctx context.Context,
	id string,
	repoID, uploaderID int64,
	filename, contentType string,
	sizeBytes int64,
	storagePath string,
) (*Attachment, error) {
	return s.CreateAttachmentWithinQuota(ctx, id, repoID, uploaderID, filename, contentType, sizeBytes, storagePath, 0)
}

// CreateAttachmentWithinQuota records metadata for an uploaded attachment
// only if the uploader's total attachment size, including this one, stays
// within quota bytes. A quota of 0 or less means no limit. Over the quota it
// returns ErrQuotaExceeded and inserts nothing.
//
// The check and the insert are one INSERT ... SELECT ... WHERE statement.
// SQLite runs a statement atomically, so parallel uploads by the same user
// cannot both pass the check and together go over the quota.
func (s *Store) CreateAttachmentWithinQuota(
	ctx context.Context,
	id string,
	repoID, uploaderID int64,
	filename, contentType string,
	sizeBytes int64,
	storagePath string,
	quota int64,
) (*Attachment, error) {
	id = strings.TrimSpace(id)
	filename = strings.TrimSpace(filename)
	contentType = strings.TrimSpace(contentType)
	storagePath = strings.TrimSpace(storagePath)

	if id == "" || filename == "" || contentType == "" || storagePath == "" || sizeBytes < 0 {
		return nil, fmt.Errorf("%w: invalid attachment metadata", ErrInvalidInput)
	}

	now := nowUTC()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO attachments (id, repo_id, uploader_id, filename, content_type, size_bytes, storage_path, created_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?
		WHERE ? <= 0
		   OR (SELECT COALESCE(SUM(size_bytes), 0) FROM attachments WHERE uploader_id = ?) + ? <= ?`,
		id, repoID, uploaderID, filename, contentType, sizeBytes, storagePath, now,
		quota, uploaderID, sizeBytes, quota,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: attachment already exists", ErrConflict)
		}
		if isForeignKeyErr(err) {
			return nil, fmt.Errorf("%w: invalid repository or uploader", ErrInvalidInput)
		}
		return nil, fmt.Errorf("create attachment: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("create attachment: %w", err)
	}
	if n == 0 {
		return nil, ErrQuotaExceeded
	}

	return &Attachment{
		ID:          id,
		RepoID:      repoID,
		UploaderID:  uploaderID,
		Filename:    filename,
		ContentType: contentType,
		SizeBytes:   sizeBytes,
		StoragePath: storagePath,
		CreatedAt:   now,
	}, nil
}

// GetAttachment fetches an attachment by ID.
func (s *Store) GetAttachment(ctx context.Context, id string) (*Attachment, error) {
	var a Attachment
	err := s.db.QueryRowContext(ctx, `
		SELECT id, repo_id, uploader_id, filename, content_type, size_bytes, storage_path, created_at
		FROM attachments
		WHERE id = ?`,
		id,
	).Scan(
		&a.ID, &a.RepoID, &a.UploaderID, &a.Filename, &a.ContentType, &a.SizeBytes, &a.StoragePath, &a.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get attachment: %w", err)
	}
	return &a, nil
}

// AttachmentBytesByUploader returns the total size in bytes of all
// attachments the user has uploaded, across all repos.
func (s *Store) AttachmentBytesByUploader(ctx context.Context, uploaderID int64) (int64, error) {
	var total int64
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(size_bytes), 0) FROM attachments WHERE uploader_id = ?`,
		uploaderID,
	).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("sum attachment sizes: %w", err)
	}
	return total, nil
}

// ListRepoAttachmentKeys returns the storage keys of all attachments in a
// repo. Deleting the repo row deletes these rows by cascade, so callers read
// the keys first and delete the stored objects afterwards.
func (s *Store) ListRepoAttachmentKeys(ctx context.Context, repoID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT storage_path FROM attachments WHERE repo_id = ?`, repoID)
	if err != nil {
		return nil, fmt.Errorf("list repo attachment keys: %w", err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan attachment key: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list repo attachment keys: %w", err)
	}
	return keys, nil
}
