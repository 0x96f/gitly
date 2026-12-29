package api

import (
	"net/http"
	"strings"

	"gitly/internal/api/types"
	"gitly/internal/protect"
	"gitly/internal/store"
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

// branchProtectionOptionsRequest is the options part of a create or update
// body. Nil fields were not sent.
type branchProtectionOptionsRequest struct {
	RestrictCreations    *bool `json:"restrict_creations"`
	RestrictUpdates      *bool `json:"restrict_updates"`
	RestrictDeletions    *bool `json:"restrict_deletions"`
	RequireLinearHistory *bool `json:"require_linear_history"`
	BlockForcePushes     *bool `json:"block_force_pushes"`
	RequirePullRequest   *bool `json:"require_pull_request"`
}

func (o branchProtectionOptionsRequest) storeOptions() store.BranchProtectionOptions {
	return store.BranchProtectionOptions{
		RestrictCreations:    o.RestrictCreations,
		RestrictUpdates:      o.RestrictUpdates,
		RestrictDeletions:    o.RestrictDeletions,
		RequireLinearHistory: o.RequireLinearHistory,
		BlockForcePushes:     o.BlockForcePushes,
		RequirePullRequest:   o.RequirePullRequest,
	}
}

// handleCreateBranchProtection protects one existing branch. Options the
// body leaves out get the defaults: restrict_deletions, block_force_pushes,
// and require_pull_request on, the rest off.
func (s *Server) handleCreateBranchProtection(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}
	var req struct {
		Branch string `json:"branch"`
		branchProtectionOptionsRequest
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	defaults := protect.Rule{
		Branch:             req.Branch,
		RestrictDeletions:  true,
		BlockForcePushes:   true,
		RequirePullRequest: true,
	}
	rule := req.storeOptions().Apply(defaults)
	// The name is not trimmed: surrounding whitespace is invalid.
	if err := protect.ValidateBranch(rule.Branch); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !rule.Any() {
		writeError(w, http.StatusBadRequest, "select at least one rule")
		return
	}
	ctx := r.Context()
	exists, err := s.git.BranchExists(ctx, repo.ID, rule.Branch)
	if err != nil {
		writeGitError(w, err)
		return
	}
	if !exists {
		writeError(w, http.StatusUnprocessableEntity, "branch does not exist")
		return
	}
	created, err := s.store.CreateBranchProtection(ctx, repo.ID, rule)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, types.BranchProtectionResponse{BranchProtection: created})
}

// handleUpdateBranchProtection changes the options that the body sends.
// The branch of a rule cannot change; decodeJSON ignores unknown fields, so
// a branch field in the body is ignored.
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
	var req branchProtectionOptionsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	rule, err := s.store.UpdateBranchProtection(r.Context(), repo.ID, id, req.storeOptions())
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
