package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"gitly/internal/api/types"
	"gitly/internal/storage"
	"gitly/internal/store"
)

var allowedAttachmentTypes = map[string]bool{
	"image/png":       true,
	"image/jpeg":      true,
	"image/gif":       true,
	"image/webp":      true,
	"application/pdf": true,
	"text/plain":      true,
}

var inlineAttachmentTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
}

var blockedAttachmentExts = map[string]bool{
	".svg":   true,
	".svgz":  true,
	".html":  true,
	".htm":   true,
	".xhtml": true,
	".xml":   true,
	".js":    true,
	".mjs":   true,
	".cjs":   true,
	".swf":   true,
}

var requiredMIMEByExt = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".pdf":  "application/pdf",
}

var allowedPlainTextExts = map[string]bool{
	"":       true,
	".txt":   true,
	".log":   true,
	".md":    true,
	".csv":   true,
	".json":  true,
	".yaml":  true,
	".yml":   true,
	".patch": true,
	".diff":  true,
}

func looksLikeActiveMarkup(data []byte) bool {
	sample := data
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	// Strip UTF-8 BOM if present.
	s := strings.TrimPrefix(string(sample), "\xef\xbb\xbf")
	lower := strings.ToLower(strings.TrimSpace(s))
	for _, needle := range []string{
		"<svg", "<?xml", "<!doctype", "<html", "<head", "<body",
		"<script", "<iframe", "<object", "<embed", "<meta", "<link",
		"<style", "<form", "<img", "onload=", "onerror=", "javascript:",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func (s *Server) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBody)
	if err := r.ParseMultipartForm(maxAttachmentSize); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "upload exceeds maximum size")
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

	data, err := io.ReadAll(io.LimitReader(file, maxAttachmentSize+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read uploaded file")
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "uploaded file is empty")
		return
	}
	if int64(len(data)) > maxAttachmentSize {
		writeError(w, http.StatusRequestEntityTooLarge, "file exceeds 10MB limit")
		return
	}

	origName := sanitizeUploadFilename(header.Filename)
	ext := strings.ToLower(filepath.Ext(origName))
	if blockedAttachmentExts[ext] {
		writeError(w, http.StatusBadRequest, "unsupported file type")
		return
	}

	detected := http.DetectContentType(data)
	mimeType := strings.TrimSpace(strings.ToLower(strings.Split(detected, ";")[0]))
	if !allowedAttachmentTypes[mimeType] {
		writeError(w, http.StatusBadRequest, "unsupported file type: "+mimeType)
		return
	}
	if wantMIME, ok := requiredMIMEByExt[ext]; ok && mimeType != wantMIME {
		writeError(w, http.StatusBadRequest, "file content does not match extension")
		return
	}
	if mimeType == "text/plain" {
		if !allowedPlainTextExts[ext] || looksLikeActiveMarkup(data) {
			writeError(w, http.StatusBadRequest, "unsupported file type")
			return
		}
	}

	// Per-user quota, checked twice. This first check refuses an upload that
	// is clearly over the quota before anything is stored. It can race with
	// parallel uploads by the same user, so CreateAttachmentWithinQuota checks
	// again atomically with the insert, and the object is deleted if that
	// second check refuses it.
	quota := s.cfg.AttachmentQuota
	size := int64(len(data))
	if quota > 0 {
		used, err := s.store.AttachmentBytesByUploader(r.Context(), user.ID)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		if used+size > quota {
			writeError(w, http.StatusRequestEntityTooLarge, attachmentQuotaMessage(quota))
			return
		}
	}

	id, err := newUUIDv4()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate attachment id")
		return
	}

	if err := s.storage.Put(r.Context(), id, data, mimeType); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store attachment")
		return
	}

	att, err := s.store.CreateAttachmentWithinQuota(r.Context(), id, repo.ID, user.ID, origName, mimeType, size, id, quota)
	if err != nil {
		// Best effort: do not leave an object that no row points to.
		_ = s.storage.Delete(context.WithoutCancel(r.Context()), id)
		if errors.Is(err, store.ErrQuotaExceeded) {
			writeError(w, http.StatusRequestEntityTooLarge, attachmentQuotaMessage(quota))
			return
		}
		writeStoreError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, types.UploadedAttachment{
		ID:          att.ID,
		Filename:    att.Filename,
		URL:         "/api/v1/attachments/" + att.ID,
		ContentType: att.ContentType,
		SizeBytes:   att.SizeBytes,
	})
}

// attachmentQuotaMessage is the 413 error text for an upload that would take
// the uploader over their attachment quota.
func attachmentQuotaMessage(quota int64) string {
	return fmt.Sprintf("attachment quota exceeded: each user may store at most %d bytes of attachments", quota)
}

// deleteRepoAttachmentObjects deletes stored attachment objects by key. It is
// best effort: failures and invalid keys are logged and skipped.
func (s *Server) deleteRepoAttachmentObjects(ctx context.Context, repoID int64, keys []string) {
	for _, key := range keys {
		if err := storage.ValidateKey(key); err != nil {
			log.Printf("delete repo %d: refusing to delete invalid attachment key %q", repoID, key)
			continue
		}
		if err := s.storage.Delete(ctx, key); err != nil {
			log.Printf("delete repo %d: delete attachment object %s: %v", repoID, key, err)
		}
	}
}

func (s *Server) handleGetAttachment(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	att, err := s.store.GetAttachment(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	viewer := currentUser(r)
	canRead, err := s.store.CanReadRepo(r.Context(), att.RepoID, viewerIDPtr(viewer))
	if err != nil || !canRead {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if scopes, isPAT := currentPATScopes(r); isPAT {
		repo, rErr := s.store.GetRepoByID(r.Context(), att.RepoID, viewerIDPtr(viewer))
		if rErr != nil || (repo.IsPrivate && !hasPATScope(scopes, "repo:read", "repo:write")) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
	}

	// The key comes from the database. Reject anything that is not a flat key
	// before the storage backend sees it.
	if err := storage.ValidateKey(att.StoragePath); err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	f, err := s.storage.Open(r.Context(), att.StoragePath)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to read attachment")
		return
	}
	defer f.Close()

	disposition := "attachment"
	if inlineAttachmentTypes[att.ContentType] {
		disposition = "inline"
	}
	safeName := sanitizeUploadFilename(att.Filename)

	w.Header().Set("Content-Type", att.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, safeName))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Length", strconv.FormatInt(att.SizeBytes, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func newUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func sanitizeUploadFilename(name string) string {
	base := filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for i := 0; i < len(base); i++ {
		c := base[i]
		if c < 0x20 || c == 0x7f || c == '"' || c == '/' || c == '\\' {
			continue
		}
		b.WriteByte(c)
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == ".." {
		return "attachment"
	}
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}
