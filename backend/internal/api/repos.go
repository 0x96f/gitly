package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"gitly/internal/api/types"
	"gitly/internal/auth"
	"gitly/internal/git"
	"gitly/internal/store"
)

func (s *Server) handleCreateRepo(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Website     string `json:"website"`
		IsPrivate   bool   `json:"is_private"`
		InitReadme  bool   `json:"init_readme"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	repo, err := s.store.CreateRepo(r.Context(), user.ID, req.Name, req.Description, req.Website, req.IsPrivate, "main", nil)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	var initErr error
	if req.InitReadme {
		initErr = s.git.InitWithReadme(
			r.Context(),
			repo.ID,
			repo.DefaultBranch,
			repo.Name,
			repo.Description,
			s.userDisplayOrUsername(user),
			user.Email,
		)
	} else {
		initErr = s.git.InitBare(r.Context(), repo.ID, repo.DefaultBranch)
	}
	if initErr != nil {
		_ = s.store.DeleteRepo(r.Context(), repo.ID)
		_ = s.git.DeleteRepo(repo.ID)
		writeError(w, http.StatusInternalServerError, "failed to initialize git repository")
		return
	}
	// A new repo is small, so a failure here only leaves its recorded size
	// at 0 until the first push.
	if err := s.transport.recordRepoSize(r.Context(), repo.ID); err != nil {
		log.Printf("create repo: repo %d: %v", repo.ID, err)
	}

	s.populateRepoCloneURLs(repo)
	writeJSON(w, http.StatusCreated, types.RepoResponse{Repo: repo})
}

func (s *Server) handleGetRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, types.RepoResponse{Repo: repo})
}

func (s *Server) handleUpdateRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}

	var req struct {
		Name          *string `json:"name"`
		Description   *string `json:"description"`
		Website       *string `json:"website"`
		IsPrivate     *bool   `json:"is_private"`
		DefaultBranch *string `json:"default_branch"`

		RequireApprovals     *bool `json:"require_approvals"`
		RequiredApprovalPct  *int  `json:"required_approval_pct"`
		AllowAuthorReview    *bool `json:"allow_author_review"`
		RecordApprovalBypass *bool `json:"record_approval_bypass"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.RequiredApprovalPct != nil && (*req.RequiredApprovalPct < 1 || *req.RequiredApprovalPct > 100) {
		writeError(w, http.StatusBadRequest, "required approval percentage must be between 1 and 100")
		return
	}

	if req.Name != nil {
		n := strings.TrimSpace(strings.ToLower(*req.Name))
		if err := auth.ValidateRepoName(n); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		req.Name = &n
	}

	if req.DefaultBranch != nil {
		b := strings.TrimSpace(*req.DefaultBranch)
		if err := git.ValidateRef(b); err != nil {
			writeError(w, http.StatusBadRequest, "invalid default branch name")
			return
		}
		empty, err := s.git.IsEmpty(r.Context(), repo.ID)
		if err == nil && !empty {
			if _, err := s.git.ResolveRef(r.Context(), repo.ID, "refs/heads/"+b); err != nil {
				writeError(w, http.StatusBadRequest, "default branch does not exist in repository")
				return
			}
		}
		req.DefaultBranch = &b
	}

	// When the default branch changes, point Git HEAD at it inside the
	// database transaction, right before the commit, so both change together.
	// A client disconnect must not cancel this part halfway.
	txCtx := context.WithoutCancel(r.Context())
	var apply func() error
	var headErr error
	prevHead := repo.DefaultBranch
	if req.DefaultBranch != nil && *req.DefaultBranch != repo.DefaultBranch {
		newHead := *req.DefaultBranch
		apply = func() error {
			if cur, err := s.git.DefaultBranch(txCtx, repo.ID); err == nil && cur != "" {
				prevHead = cur
			}
			headErr = s.git.SetDefaultBranch(txCtx, repo.ID, newHead)
			return headErr
		}
	}

	updated, err := s.store.UpdateRepoThen(txCtx, repo.ID, req.Name, req.Description, req.Website, req.IsPrivate, req.DefaultBranch, store.ApprovalSettingsUpdate{
		RequireApprovals:     req.RequireApprovals,
		RequiredApprovalPct:  req.RequiredApprovalPct,
		AllowAuthorReview:    req.AllowAuthorReview,
		RecordApprovalBypass: req.RecordApprovalBypass,
	}, apply)
	if err != nil {
		switch {
		case headErr != nil:
			writeError(w, http.StatusInternalServerError, "failed to update git HEAD")
		case errors.Is(err, store.ErrCommitFailed):
			// HEAD moved but the database still has the old default branch. Move HEAD back.
			undoCtx, cancel := context.WithTimeout(txCtx, 30*time.Second)
			if undoErr := s.git.SetDefaultBranch(undoCtx, repo.ID, prevHead); undoErr != nil {
				log.Printf("update repo: %s/%s: database commit failed and HEAD could not be moved back to %q: %v",
					repo.Owner.Username, repo.Name, prevHead, undoErr)
			}
			cancel()
			writeStoreError(w, err)
		default:
			writeStoreError(w, err)
		}
		return
	}

	s.populateRepoCloneURLs(updated)
	writeJSON(w, http.StatusOK, types.RepoResponse{Repo: updated})
}

func (s *Server) handleDeleteRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}

	// Read the attachment keys first: deleting the repo row deletes the
	// attachment rows by cascade. A failure here only leaves objects behind,
	// so it does not stop the delete.
	attachmentKeys, err := s.store.ListRepoAttachmentKeys(r.Context(), repo.ID)
	if err != nil {
		log.Printf("delete repo %d: list attachment keys: %v", repo.ID, err)
	}

	// Move the Git directory aside first. The rename is atomic, so on failure
	// nothing has changed yet.
	trashPath, err := s.git.TrashRepo(repo.ID)
	if err != nil {
		log.Printf("delete repo: %s/%s: move to trash: %v", repo.Owner.Username, repo.Name, err)
		writeError(w, http.StatusInternalServerError, "failed to delete repository")
		return
	}

	// A client disconnect must not leave the repository half deleted.
	ctx := context.WithoutCancel(r.Context())
	if err := s.store.DeleteRepo(ctx, repo.ID); err != nil {
		if restoreErr := s.git.RestoreRepo(repo.ID, trashPath); restoreErr != nil {
			log.Printf("delete repo: %s/%s: database delete failed and %s could not be restored: %v",
				repo.Owner.Username, repo.Name, trashPath, restoreErr)
		}
		writeStoreError(w, err)
		return
	}

	// The repository is deleted. If removing the files fails, the trash
	// janitor (SweepTrash) removes them later.
	if err := s.git.PurgeTrash(trashPath); err != nil {
		log.Printf("delete repo: %s/%s: purge %s: %v", repo.Owner.Username, repo.Name, trashPath, err)
	}
	s.deleteRepoAttachmentObjects(ctx, repo.ID, attachmentKeys)
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

func (s *Server) handleListCollaborators(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	if _, ok := requireUser(w, r); !ok {
		return
	}

	collabs, err := s.store.ListCollaborators(r.Context(), repo.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.CollaboratorsResponse{Collaborators: collabs})
}

func (s *Server) handleAddCollaborator(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}
	actor, ok := requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		Username   string `json:"username"`
		Permission string `json:"permission"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" {
		writeError(w, http.StatusBadRequest, "username is required")
		return
	}
	if req.Permission == "" {
		req.Permission = "read"
	}

	// Private fields are loaded for the email address. target is never written
	// to the response: only collab is.
	target, err := s.store.GetUserByUsername(r.Context(), req.Username, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	collab, created, err := s.store.UpsertCollaborator(r.Context(), repo.ID, target.ID, req.Permission)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// Only a new collaborator gets an email, not a permission change.
	if created {
		s.notifier.collaboratorAdded(repo, actor, target, string(collab.Permission))
	}
	writeJSON(w, http.StatusOK, types.CollaboratorResponse{Collaborator: collab})
}

func (s *Server) handleRemoveCollaborator(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, true)
	if !ok {
		return
	}

	username := strings.TrimSpace(r.PathValue("username"))
	target, err := s.store.GetUserByUsername(r.Context(), username, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	if err := s.store.RemoveCollaborator(r.Context(), repo.ID, target.ID); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

// handleWatchRepo makes the viewer watch the repo, so they get email about
// its issues and pull requests. resolveRepo returns 404 for a private repo
// the viewer cannot read.
func (s *Server) handleWatchRepo(w http.ResponseWriter, r *http.Request) {
	s.setWatch(w, r, true)
}

// handleUnwatchRepo stops the viewer watching the repo.
func (s *Server) handleUnwatchRepo(w http.ResponseWriter, r *http.Request) {
	s.setWatch(w, r, false)
}

func (s *Server) setWatch(w http.ResponseWriter, r *http.Request, watch bool) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	var err error
	if watch {
		err = s.store.WatchRepo(r.Context(), user.ID, repo.ID)
	} else {
		err = s.store.UnwatchRepo(r.Context(), user.ID, repo.ID)
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.WatchResponse{Watching: watch})
}

func (s *Server) handleStarRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	count, err := s.store.StarRepo(r.Context(), user.ID, repo.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.StarResponse{Starred: true, StarsCount: count})
}

func (s *Server) handleUnstarRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	count, err := s.store.UnstarRepo(r.Context(), user.ID, repo.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.StarResponse{Starred: false, StarsCount: count})
}

func (s *Server) handleListStargazers(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	users, err := s.store.ListStargazers(r.Context(), repo.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.UsersResponse{Users: users})
}

func (s *Server) handleForkRepo(w http.ResponseWriter, r *http.Request) {
	srcRepo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		Name string `json:"name"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	if !s.checkForkSize(w, r, srcRepo.ID, user.ID) {
		return
	}

	explicitName := strings.TrimSpace(strings.ToLower(req.Name))
	forkedFromID := srcRepo.ID

	var (
		forked *store.Repo
		err    error
	)

	if explicitName != "" {
		forked, err = s.store.CreateRepo(
			r.Context(),
			user.ID,
			explicitName,
			srcRepo.Description,
			srcRepo.Website,
			srcRepo.IsPrivate,
			srcRepo.DefaultBranch,
			&forkedFromID,
		)
	} else {
		candidates := []string{srcRepo.Name, srcRepo.Name + "-fork"}
		for i := 2; i <= 20; i++ {
			candidates = append(candidates, fmt.Sprintf("%s-fork-%d", srcRepo.Name, i))
		}
		for _, cand := range candidates {
			forked, err = s.store.CreateRepo(
				r.Context(),
				user.ID,
				cand,
				srcRepo.Description,
				srcRepo.Website,
				srcRepo.IsPrivate,
				srcRepo.DefaultBranch,
				&forkedFromID,
			)
			if err == nil || !errors.Is(err, store.ErrConflict) {
				break
			}
		}
	}

	if err != nil {
		writeStoreError(w, err)
		return
	}

	if err := s.git.CloneBare(r.Context(), srcRepo.ID, forked.ID); err != nil {
		_ = s.store.DeleteRepo(r.Context(), forked.ID)
		_ = s.git.DeleteRepo(forked.ID)
		writeError(w, http.StatusInternalServerError, "failed to fork git repository")
		return
	}
	if err := s.transport.recordRepoSize(r.Context(), forked.ID); err != nil {
		log.Printf("fork repo: repo %d: %v", forked.ID, err)
	}

	s.populateRepoCloneURLs(forked)
	writeJSON(w, http.StatusCreated, types.RepoResponse{Repo: forked})
}

// checkForkSize refuses, with 413, a fork that would break the size limits:
// a source repo larger than MaxRepoSize, or a fork that would take the
// forking user's repositories over RepoQuota. It reports whether the fork may
// go ahead. Two forks at the same time may both pass; later pushes are still
// limited.
func (s *Server) checkForkSize(w http.ResponseWriter, r *http.Request, srcRepoID, forkerID int64) bool {
	maxSize, quota := s.cfg.MaxRepoSize, s.cfg.RepoQuota
	if maxSize <= 0 && quota <= 0 {
		return true
	}
	size, err := s.transport.currentRepoSize(r.Context(), srcRepoID)
	if err != nil {
		log.Printf("fork repo: repo %d: %v", srcRepoID, err)
		writeError(w, http.StatusInternalServerError, "failed to fork git repository")
		return false
	}
	if maxSize > 0 && size > maxSize {
		writeError(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("repository too large to fork: each repository may be at most %d bytes", maxSize))
		return false
	}
	if quota > 0 {
		used, err := s.store.OwnerRepoDiskUsage(r.Context(), forkerID, 0)
		if err != nil {
			writeStoreError(w, err)
			return false
		}
		if used+size > quota {
			writeError(w, http.StatusRequestEntityTooLarge, repoQuotaMessage(quota))
			return false
		}
	}
	return true
}

// repoQuotaMessage is the 413 error text for a fork that would take the user
// over their repository quota.
func repoQuotaMessage(quota int64) string {
	return fmt.Sprintf("repository quota exceeded: each user may own at most %d bytes of repositories", quota)
}

func (s *Server) handleListForks(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	viewer := currentUser(r)

	forks, err := s.store.ListForks(r.Context(), repo.ID, viewerIDPtr(viewer))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.populateReposCloneURLs(forks)
	writeJSON(w, http.StatusOK, types.ForksResponse{Forks: forks})
}
