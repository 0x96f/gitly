package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"gitly/internal/api/types"
	"gitly/internal/auth"
	"gitly/internal/store"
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
	writeJSON(w, http.StatusOK, types.UserResponse{User: updated})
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

	writeJSON(w, http.StatusOK, types.UserDashboardResponse{
		Repos:        repos,
		Starred:      starred,
		RecentIssues: recentIssues,
		RecentPRs:    recentPRs,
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
	writeJSON(w, http.StatusOK, types.SSHKeysResponse{Keys: keys})
}

func (s *Server) handleCreateSSHKey(w http.ResponseWriter, r *http.Request) {
	// Session only: a token must not mint or remove credentials.
	user, ok := requireSession(w, r)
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
	writeJSON(w, http.StatusCreated, types.SSHKeyResponse{Key: key})
}

func (s *Server) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	// Session only: a token must not mint or remove credentials.
	user, ok := requireSession(w, r)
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
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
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
	writeJSON(w, http.StatusOK, types.TokensResponse{Tokens: tokens})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	// Session only: a token must not mint or remove credentials.
	user, ok := requireSession(w, r)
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

	writeJSON(w, http.StatusCreated, types.TokenCreatedResponse{
		Token:          tok,
		PlaintextToken: plaintext,
	})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	// Session only: a token must not mint or remove credentials.
	user, ok := requireSession(w, r)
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
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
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
	writeJSON(w, http.StatusOK, types.UsersResponse{Users: users})
}

// maxProfileReadmeChars caps a profile README. It counts characters (runes), not bytes.
const maxProfileReadmeChars = 4000

func (s *Server) handleGetUserProfile(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	viewer := currentUser(r)

	isSelf := viewer != nil && strings.EqualFold(viewer.Username, username)
	// Admins see private fields only with a session, like the admin routes,
	// so a leaked admin token cannot read other users' emails.
	_, isPAT := currentPATScopes(r)
	includePrivateUser := isSelf || (viewer != nil && viewer.Role == "admin" && !isPAT)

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

	pinned, err := s.store.ListPinnedRepos(r.Context(), target.ID, isSelf, viewerIDPtr(viewer))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.populateReposCloneURLs(pinned)

	readme, err := s.store.GetProfileReadme(r.Context(), target.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, types.UserProfileResponse{
		User:                 target,
		Repos:                repos,
		PinnedRepos:          pinned,
		Readme:               readme,
		ReadmeMentionedUsers: s.mentionedUsers(r.Context(), readme),
	})
}

// handleSetPinnedRepos replaces the signed-in user's pinned repositories.
// The order of repo_ids is the order shown on the profile. An empty or missing
// list removes all pins. Repos the user does not own get 404, so other users'
// private repos stay hidden.
func (s *Server) handleSetPinnedRepos(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		RepoIDs []int64 `json:"repo_ids"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.RepoIDs) > store.MaxPinnedRepos {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("you can pin at most %d repositories", store.MaxPinnedRepos))
		return
	}
	seen := make(map[int64]bool, len(req.RepoIDs))
	for _, id := range req.RepoIDs {
		if seen[id] {
			writeError(w, http.StatusBadRequest, "duplicate repository in pinned list")
			return
		}
		seen[id] = true
	}

	if err := s.store.SetPinnedRepos(r.Context(), user.ID, req.RepoIDs); err != nil {
		writeStoreError(w, err)
		return
	}

	pinned, err := s.store.ListPinnedRepos(r.Context(), user.ID, true, &user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.populateReposCloneURLs(pinned)
	writeJSON(w, http.StatusOK, types.PinnedReposResponse{PinnedRepos: pinned})
}

// handleSetProfileReadme saves the signed-in user's profile README.
// The text is stored verbatim: it is not trimmed or sanitized, because the
// web renderer sanitizes HTML. The length limit counts characters, not bytes.
// NUL bytes are rejected. The JSON decoder already replaces invalid UTF-8 with
// U+FFFD, so the UTF-8 check is only a backstop.
func (s *Server) handleSetProfileReadme(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		Readme string `json:"readme"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !utf8.ValidString(req.Readme) {
		writeError(w, http.StatusBadRequest, "readme must be valid UTF-8")
		return
	}
	if strings.ContainsRune(req.Readme, 0) {
		writeError(w, http.StatusBadRequest, "readme must not contain NUL characters")
		return
	}
	if utf8.RuneCountInString(req.Readme) > maxProfileReadmeChars {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("readme must be at most %d characters", maxProfileReadmeChars))
		return
	}

	if err := s.store.SetProfileReadme(r.Context(), user.ID, req.Readme); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.ProfileReadmeResponse{
		Readme:         req.Readme,
		MentionedUsers: s.mentionedUsers(r.Context(), req.Readme),
	})
}
