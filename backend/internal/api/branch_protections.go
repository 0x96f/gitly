package api

import (
	"net/http"
	"strings"

	"gitly/internal/api/types"
)

// Branch protection endpoints. All of them are owner-only: resolveRepo gives
// 404 to users who cannot read a private repo, 401 to anonymous users, and
// 403 to readers who are not the owner or whose token lacks repo:write.

func (s *Server) handleListBranchProtections(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}
	rules, err := s.store.ListBranchProtections(r.Context(), repo.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.BranchProtectionsResponse{BranchProtections: rules})
}

func (s *Server) handleCreateBranchProtection(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}
	var req struct {
		Pattern            string `json:"pattern"`
		RequirePullRequest bool   `json:"require_pull_request"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	// The pattern is not trimmed: the store rejects surrounding whitespace.
	rule, err := s.store.CreateBranchProtection(r.Context(), repo.ID, req.Pattern, req.RequirePullRequest)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, types.BranchProtectionResponse{BranchProtection: rule})
}

func (s *Server) handleUpdateBranchProtection(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}
	id, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var req struct {
		Pattern            *string `json:"pattern"`
		RequirePullRequest *bool   `json:"require_pull_request"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	rule, err := s.store.UpdateBranchProtection(r.Context(), repo.ID, id, req.Pattern, req.RequirePullRequest)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.BranchProtectionResponse{BranchProtection: rule})
}

func (s *Server) handleDeleteBranchProtection(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}
	id, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err := s.store.DeleteBranchProtection(r.Context(), repo.ID, id); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

// handleAddBranchProtectionBypass lets a user skip a rule. The user must
// exist and must have write access now, so the list never holds users who
// could not push anyway.
func (s *Server) handleAddBranchProtectionBypass(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}
	id, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var req struct {
		Username string `json:"username"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" {
		writeError(w, http.StatusBadRequest, "username is required")
		return
	}
	ctx := r.Context()
	// Check the rule belongs to this repo before looking at users.
	if _, err := s.store.GetBranchProtection(ctx, repo.ID, id); err != nil {
		writeStoreError(w, err)
		return
	}
	target, err := s.store.GetUserByUsername(ctx, req.Username, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	canWrite := false
	if target.IsActive {
		canWrite, err = s.store.CanWriteRepo(ctx, repo.ID, target.ID)
		if err != nil {
			writeStoreError(w, err)
			return
		}
	}
	if !canWrite {
		writeError(w, http.StatusUnprocessableEntity, "user must have write access to this repository")
		return
	}
	rule, err := s.store.AddBranchProtectionBypass(ctx, repo.ID, id, target.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.BranchProtectionResponse{BranchProtection: rule})
}

func (s *Server) handleRemoveBranchProtectionBypass(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}
	id, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	target, err := s.store.GetUserByUsername(r.Context(), strings.TrimSpace(r.PathValue("username")), false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	rule, err := s.store.RemoveBranchProtectionBypass(r.Context(), repo.ID, id, target.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.BranchProtectionResponse{BranchProtection: rule})
}
