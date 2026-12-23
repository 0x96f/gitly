package api

import (
	"net/http"
	"strings"
	"time"

	"gitly/internal/auth"
)

func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		DisplayName string `json:"display_name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	updated, err := s.store.UpdateUserProfile(r.Context(), user.ID, req.DisplayName)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}

func (s *Server) handleUserDashboard(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	repos, err := s.store.ListAccessibleRepos(r.Context(), user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.populateReposCloneURLs(repos)

	starred, err := s.store.ListStarredRepos(r.Context(), user.ID, &user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.populateReposCloneURLs(starred)

	recentIssues, err := s.store.ListRecentUserIssues(r.Context(), user.ID, 15)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	recentPRs, err := s.store.ListRecentUserPRs(r.Context(), user.ID, 15)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"repos":         repos,
		"starred":       starred,
		"recent_issues": recentIssues,
		"recent_prs":    recentPRs,
	})
}

func (s *Server) handleListSSHKeys(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	keys, err := s.store.ListSSHKeys(r.Context(), user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	for i := range keys {
		keys[i].PublicKey = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (s *Server) handleCreateSSHKey(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		Title     string `json:"title"`
		PublicKey string `json:"public_key"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}

	normalized, fingerprint, err := auth.ParseAndFingerprintSSHKey(req.PublicKey)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	key, err := s.store.CreateSSHKey(r.Context(), user.ID, req.Title, normalized, fingerprint)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	key.PublicKey = ""
	writeJSON(w, http.StatusCreated, map[string]any{"key": key})
}

func (s *Server) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	keyID, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid key id")
		return
	}

	if err := s.store.DeleteSSHKey(r.Context(), user.ID, keyID); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	tokens, err := s.store.ListPATs(r.Context(), user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		Name          string   `json:"name"`
		Scopes        []string `json:"scopes"`
		ExpiresInDays *int     `json:"expires_in_days"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "token name is required")
		return
	}
	if len(req.Scopes) == 0 {
		writeError(w, http.StatusBadRequest, "at least one scope is required")
		return
	}
	for _, sc := range req.Scopes {
		if sc != "repo:read" && sc != "repo:write" {
			writeError(w, http.StatusBadRequest, "invalid scope: must be 'repo:read' or 'repo:write'")
			return
		}
	}

	var expiresAt *time.Time
	if req.ExpiresInDays != nil {
		if *req.ExpiresInDays <= 0 || *req.ExpiresInDays > 3650 {
			writeError(w, http.StatusBadRequest, "expires_in_days must be between 1 and 3650")
			return
		}
		t := time.Now().UTC().Add(time.Duration(*req.ExpiresInDays) * 24 * time.Hour)
		expiresAt = &t
	}

	plaintext, hash, err := auth.GenerateToken("glp_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}
	prefix := plaintext
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}

	tok, err := s.store.CreatePAT(r.Context(), user.ID, req.Name, prefix, hash, req.Scopes, expiresAt)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"token":           tok,
		"plaintext_token": plaintext,
	})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	tokenID, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid token id")
		return
	}

	if err := s.store.DeletePAT(r.Context(), user.ID, tokenID); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSearchUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireUser(w, r); !ok {
		return
	}

	q := r.URL.Query().Get("q")
	users, err := s.store.SearchUsers(r.Context(), q, 20)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleGetUserProfile(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	viewer := currentUser(r)

	isSelf := viewer != nil && strings.EqualFold(viewer.Username, username)
	includePrivateUser := isSelf || (viewer != nil && viewer.Role == "admin")

	target, err := s.store.GetUserByUsername(r.Context(), username, includePrivateUser)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	repos, err := s.store.ListUserRepos(r.Context(), target.ID, isSelf, viewerIDPtr(viewer))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.populateReposCloneURLs(repos)

	writeJSON(w, http.StatusOK, map[string]any{
		"user":  target,
		"repos": repos,
	})
}
