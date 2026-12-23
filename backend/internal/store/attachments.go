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

// CreateAttachment records metadata for an uploaded repository attachment.
func (s *Store) CreateAttachment(
	ctx context.Context,
	id string,
	repoID, uploaderID int64,
	filename, contentType string,
	sizeBytes int64,
	storagePath string,
) (*Attachment, error) {
	id = strings.TrimSpace(id)
	filename = strings.TrimSpace(filename)
	contentType = strings.TrimSpace(contentType)
	storagePath = strings.TrimSpace(storagePath)

	if id == "" || filename == "" || contentType == "" || storagePath == "" || sizeBytes < 0 {
		return nil, fmt.Errorf("%w: invalid attachment metadata", ErrInvalidInput)
	}

	now := nowUTC()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO attachments (id, repo_id, uploader_id, filename, content_type, size_bytes, storage_path, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, repoID, uploaderID, filename, contentType, sizeBytes, storagePath, now,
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
