package api

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg" // registers the JPEG decoder for image.DecodeConfig
	_ "image/png"  // registers the PNG decoder for image.DecodeConfig
	"io"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"

	"gitly/internal/api/types"
	"gitly/internal/storage"
)

const (
	maxAvatarSize = 1 << 20 // 1 MiB
	// maxAvatarBody leaves room for multipart headers and boundaries.
	maxAvatarBody = maxAvatarSize + 64<<10
	// maxAvatarDimension caps width and height in pixels.
	maxAvatarDimension = 4096
)

// avatarKeyPattern matches only keys made by handleUploadAvatar. Avatars share
// object storage with attachments, so this keeps the avatar endpoint from
// serving any other object.
var avatarKeyPattern = regexp.MustCompile(`^avatar-[0-9a-f-]{36}\.(png|jpg)$`)

// avatarFormats maps a filename extension to the sniffed MIME type, the
// image.DecodeConfig format name, and the extension used in the storage key.
var avatarFormats = map[string]struct {
	mime, format, keyExt string
}{
	".png":  {"image/png", "png", ".png"},
	".jpg":  {"image/jpeg", "jpeg", ".jpg"},
	".jpeg": {"image/jpeg", "jpeg", ".jpg"},
}

func (s *Server) handleUploadAvatar(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxAvatarBody)
	if err := r.ParseMultipartForm(maxAvatarBody); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "avatar exceeds 1MB limit")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid multipart upload")
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file field is required")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxAvatarSize+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read uploaded file")
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "uploaded file is empty")
		return
	}
	if len(data) > maxAvatarSize {
		writeError(w, http.StatusRequestEntityTooLarge, "avatar exceeds 1MB limit")
		return
	}

	// The extension, the sniffed type, and the decoded format must all agree.
	ext := strings.ToLower(filepath.Ext(sanitizeUploadFilename(header.Filename)))
	want, ok := avatarFormats[ext]
	if !ok {
		writeError(w, http.StatusBadRequest, "avatar must be a PNG or JPEG image")
		return
	}
	detected := strings.TrimSpace(strings.ToLower(strings.Split(http.DetectContentType(data), ";")[0]))
	if detected != want.mime {
		writeError(w, http.StatusBadRequest, "file content does not match extension")
		return
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != want.format {
		writeError(w, http.StatusBadRequest, "avatar is not a valid PNG or JPEG image")
		return
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxAvatarDimension || cfg.Height > maxAvatarDimension {
		writeError(w, http.StatusBadRequest, "avatar must be at most 4096x4096 pixels")
		return
	}

	id, err := newUUIDv4()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate avatar id")
		return
	}
	key := "avatar-" + id + want.keyExt

	if err := s.storage.Put(r.Context(), key, data, want.mime); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store avatar")
		return
	}

	oldKey, err := s.store.SetUserAvatarKey(r.Context(), user.ID, key)
	if err != nil {
		// Best effort: do not leave an object that no row points to.
		if delErr := s.storage.Delete(context.WithoutCancel(r.Context()), key); delErr != nil {
			log.Printf("avatar: delete orphan %s: %v", key, delErr)
		}
		writeStoreError(w, err)
		return
	}
	s.deleteOldAvatar(r.Context(), oldKey)
	s.writeAvatarUser(w, r, user.ID)
}

func (s *Server) handleDeleteAvatar(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	oldKey, err := s.store.SetUserAvatarKey(r.Context(), user.ID, "")
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.deleteOldAvatar(r.Context(), oldKey)
	s.writeAvatarUser(w, r, user.ID)
}

// deleteOldAvatar removes a replaced avatar object. The database already
// points elsewhere, so a failure is logged and the request still succeeds.
func (s *Server) deleteOldAvatar(ctx context.Context, oldKey string) {
	if oldKey == "" {
		return
	}
	if err := storage.ValidateKey(oldKey); err != nil {
		log.Printf("avatar: refusing to delete invalid key %q", oldKey)
		return
	}
	if err := s.storage.Delete(context.WithoutCancel(ctx), oldKey); err != nil && !errors.Is(err, storage.ErrNotFound) {
		log.Printf("avatar: delete old object %s: %v", oldKey, err)
	}
}

// writeAvatarUser responds with the user in the same shape as
// handleUpdateProfile.
func (s *Server) writeAvatarUser(w http.ResponseWriter, r *http.Request, userID int64) {
	updated, err := s.store.GetUserByID(r.Context(), userID, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.UserResponse{User: updated})
}

func (s *Server) handleGetAvatar(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !avatarKeyPattern.MatchString(key) || storage.ValidateKey(key) != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	// Only serve keys that a user row points to, so a guessed or reused key
	// can never reach an attachment object.
	exists, err := s.store.UserAvatarExists(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	f, err := s.storage.Open(r.Context(), key)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to read avatar")
		return
	}
	defer f.Close()

	contentType := "image/png"
	if strings.HasSuffix(key, ".jpg") {
		contentType = "image/jpeg"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}
