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
	"gitly/internal/git"
	"gitly/internal/mail"
	"gitly/internal/protect"
	"gitly/internal/store"
)

func (s *Server) handleListPulls(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	filter := store.PRFilterFromQuery(r.URL.Query().Get("q"))
	page := parseQueryInt(r, "page", 1)
	perPage := parseQueryInt(r, "per_page", 30)

	pulls, openCount, mergedCount, closedCount, total, err := s.store.ListPullRequests(r.Context(), repo.ID, filter, page, perPage)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, types.PullsListResponse{
		Pulls:  pulls,
		Counts: types.PullCounts{Open: openCount, Merged: mergedCount, Closed: closedCount},
		Total:  total,
	})
}

func (s *Server) handleCreatePull(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		Title       string  `json:"title"`
		Body        string  `json:"body"`
		BaseBranch  string  `json:"base_branch"`
		HeadBranch  string  `json:"head_branch"`
		HeadRepo    string  `json:"head_repo"`
		LabelIDs    []int64 `json:"label_ids"`
		AssigneeIDs []int64 `json:"assignee_ids"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	req.Title = strings.TrimSpace(req.Title)
	req.BaseBranch = strings.TrimSpace(req.BaseBranch)
	req.HeadBranch = strings.TrimSpace(req.HeadBranch)
	req.HeadRepo = strings.TrimSpace(req.HeadRepo)

	if req.Title == "" || req.BaseBranch == "" || req.HeadBranch == "" {
		writeError(w, http.StatusBadRequest, "title, base_branch, and head_branch are required")
		return
	}
	if len(req.AssigneeIDs) > 0 && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, errAssigneesNeedWrite)
		return
	}
	if err := git.ValidateRef(req.BaseBranch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid base_branch")
		return
	}
	if err := git.ValidateRef(req.HeadBranch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid head_branch")
		return
	}

	headRepoID := repo.ID
	if req.HeadRepo != "" {
		headRepo, ok := s.resolveHeadRepoParam(w, r, req.HeadRepo)
		if !ok {
			return
		}
		headRepoID = headRepo.ID
	}

	if headRepoID == repo.ID && req.BaseBranch == req.HeadBranch {
		writeError(w, http.StatusBadRequest, "base_branch and head_branch must differ")
		return
	}

	ctx := r.Context()
	baseSHA, err := s.git.ResolveRef(ctx, repo.ID, "refs/heads/"+req.BaseBranch)
	if err != nil {
		writeError(w, http.StatusBadRequest, "base branch not found")
		return
	}
	headSHA, err := s.git.ResolveRef(ctx, headRepoID, "refs/heads/"+req.HeadBranch)
	if err != nil {
		writeError(w, http.StatusBadRequest, "head branch not found")
		return
	}

	pr, err := s.store.CreatePullRequest(
		ctx,
		repo.ID,
		user.ID,
		req.Title,
		req.Body,
		req.BaseBranch,
		headRepoID,
		req.HeadBranch,
		baseSHA,
		headSHA,
		req.LabelIDs,
		req.AssigneeIDs,
	)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	if syncedSHA, err := s.git.SyncPRHead(ctx, repo.ID, headRepoID, pr.Number, req.HeadBranch); err == nil && syncedSHA != "" {
		if syncedSHA != pr.HeadSHA {
			_ = s.store.UpdatePRSHAs(ctx, pr.ID, baseSHA, syncedSHA)
			pr.HeadSHA = syncedSHA
		}
	}

	prRef := fmt.Sprintf("refs/pull/%d/head", pr.Number)
	if mergeable, _, err := s.git.CheckMergeable(ctx, repo.ID, baseSHA, prRef); err == nil {
		pr.Mergeable = mergeable
	}

	s.notifier.prEvent(ctx, repo, pr, user, mail.PROpened, pr.Body, "")
	writeJSON(w, http.StatusCreated, types.PullResponse{Pull: pr})
}

// computePRDiff compares a pull request's base and head. authorAccessLost is
// true when the PR is open and its head is no longer accessible to the author.
func (s *Server) computePRDiff(ctx context.Context, pr *store.PullRequest, opts ...git.DiffOption) (result *git.CompareResult, authorAccessLost bool, err error) {
	prRef := fmt.Sprintf("refs/pull/%d/head", pr.Number)

	if pr.State == "open" {
		// When the author can no longer read the head repo, never fetch from it.
		// The PR shows the last synced refs/pull/<n>/head (or head_sha) instead.
		headAccessible := s.transport.prHeadAccessible(ctx, pr)

		// Ensure refs/pull/<n>/head is up to date when the head branch still exists.
		if _, err := s.git.ResolveRef(ctx, pr.RepoID, prRef); err != nil && headAccessible {
			if syncedSHA, sErr := s.git.SyncPRHead(ctx, pr.RepoID, pr.HeadRepoID, pr.Number, pr.HeadBranch); sErr == nil && syncedSHA != "" {
				pr.HeadSHA = syncedSHA
			}
		}

		baseRef := "refs/heads/" + pr.BaseBranch
		if _, err := s.git.ResolveRef(ctx, pr.RepoID, baseRef); err != nil {
			baseRef = pr.BaseSHA
		}
		headRef := prRef
		if _, err := s.git.ResolveRef(ctx, pr.RepoID, headRef); err != nil {
			headRef = pr.HeadSHA
		}
		cmp, err := s.git.Compare(ctx, pr.RepoID, baseRef, pr.RepoID, headRef, opts...)
		if err == nil && cmp != nil && !headAccessible {
			// handleMergePull refuses such a PR, so do not report it as mergeable.
			cmp.Mergeable = false
		}
		return cmp, !headAccessible, err
	}

	// Merged or closed PR: compare stored snapshot SHAs (prefer refs/pull/<n>/head if HeadSHA isn't found directly).
	headRef := pr.HeadSHA
	if _, err := s.git.ResolveRef(ctx, pr.RepoID, headRef); err != nil {
		headRef = prRef
	}
	result, err = s.git.Compare(ctx, pr.RepoID, pr.BaseSHA, pr.RepoID, headRef, opts...)
	return result, false, err
}

func (s *Server) handleGetPull(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	pr, comments, reviews, inlineComments, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	commits := []git.CommitSummary{}
	// Only the commits and mergeability are used here. A 1 byte patch cap
	// stops git early, so it does not build a patch that is thrown away.
	if cmp, _, err := s.computePRDiff(r.Context(), pr, git.WithPatchLimit(1)); err == nil && cmp != nil {
		if cmp.Commits != nil {
			commits = cmp.Commits
		}
		if pr.State == "open" {
			pr.Mergeable = cmp.Mergeable
		} else {
			pr.Mergeable = false
		}
	}

	// Inline comments are shown as plain text, so their mentions are not
	// linked and not looked up.
	bodies := []string{pr.Body}
	for _, c := range comments {
		bodies = append(bodies, c.Body)
	}
	for _, rv := range reviews {
		bodies = append(bodies, rv.Body)
	}
	resp := types.PullDetailResponse{
		Pull:           pr,
		Comments:       comments,
		Reviews:        reviews,
		InlineComments: inlineComments,
		Commits:        commits,
		MentionedUsers: s.mentionedUsers(r.Context(), bodies...),
	}
	// Writers see which base branch rules limit their merge, so the UI can
	// offer only the allowed strategies. Readers cannot merge.
	if user := currentUser(r); user != nil && repo.ViewerCanWrite {
		rules, err := s.store.PushRulesForUser(r.Context(), repo.ID, user.ID)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		resp.BaseBranchRules = baseBranchRules(rules, pr.BaseBranch)
	}
	writeJSON(w, http.StatusOK, resp)
}

// baseBranchRules sums up the rules for branch that limit a pull request
// merge. rules are the viewer's rules, so bypassed rules are left out.
func baseBranchRules(rules []protect.Rule, branch string) *types.BaseBranchRules {
	out := &types.BaseBranchRules{}
	for _, r := range rules {
		if r.Branch != branch {
			continue
		}
		out.RestrictUpdates = out.RestrictUpdates || r.RestrictUpdates
		out.RequireLinearHistory = out.RequireLinearHistory || r.RequireLinearHistory
	}
	return out
}

func (s *Server) handleGetPullDiff(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	pr, _, _, inlineComments, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	cmp, authorAccessLost, err := s.computePRDiff(r.Context(), pr, requestedPatchLimit(r))
	if err != nil {
		writeDiffError(w, err)
		return
	}

	mergeable := false
	conflictFiles := []string{}
	if pr.State == "open" {
		mergeable = cmp.Mergeable
		if cmp.ConflictFiles != nil {
			conflictFiles = cmp.ConflictFiles
		}
	}
	files := cmp.Files
	if files == nil {
		files = []git.DiffFile{}
	}
	// Only writers learn why a merge is blocked. Other readers should not
	// learn about the author's repo access.
	blockedReason := ""
	if authorAccessLost && currentUser(r) != nil && repo.ViewerCanWrite {
		blockedReason = types.MergeBlockedAuthorAccessLost
	}

	writeJSON(w, http.StatusOK, types.PRDiffResponse{
		BaseSHA:        cmp.BaseSHA,
		HeadSHA:        cmp.HeadSHA,
		Mergeable:      mergeable,
		ConflictFiles:  conflictFiles,
		Patch:          cmp.Patch,
		PatchTruncated: cmp.PatchTruncated,
		FilesTruncated: cmp.FilesTruncated,
		Files:          files,
		InlineComments: inlineComments,

		MergeBlockedReason: blockedReason,
	})
}

func (s *Server) handleUpdatePull(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if user.ID != pr.AuthorID && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	var req struct {
		Title *string `json:"title"`
		Body  *string `json:"body"`
		State *string `json:"state"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	updated, err := s.store.UpdatePullRequest(r.Context(), repo.ID, number, req.Title, req.Body, req.State)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// Closing sends email. Title and body edits do not; a PR counts as
	// updated only when a push moves its head (see TransportAdapter.OnPush).
	// The one exception: a body edit emails users it newly mentions.
	if pr.State == "open" && updated.State == "closed" {
		s.notifier.prEvent(r.Context(), repo, updated, user, mail.PRClosed, "", "")
	}
	if req.Body != nil {
		s.notifier.prMentionsAdded(r.Context(), repo, updated, user, pr.Body, updated.Body)
	}

	if updated.State == "open" {
		// Only mergeability is used here, so stop git early instead of
		// building a patch that is thrown away.
		if cmp, _, err := s.computePRDiff(r.Context(), updated, git.WithPatchLimit(1)); err == nil && cmp != nil {
			updated.Mergeable = cmp.Mergeable
		}
	}
	writeJSON(w, http.StatusOK, types.PullUpdatedResponse{Pull: updated, MentionedUsers: s.mentionedUsers(r.Context(), updated.Body)})
}

func (s *Server) handleCreatePRComment(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	var req struct {
		Body string `json:"body"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	comment, err := s.store.CreatePRComment(r.Context(), pr.ID, user.ID, req.Body)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.notifier.prEvent(r.Context(), repo, pr, user, mail.PRCommented, comment.Body, "")
	writeJSON(w, http.StatusCreated, types.PRCommentResponse{Comment: comment, MentionedUsers: s.mentionedUsers(r.Context(), comment.Body)})
}

func (s *Server) handleUpdatePRComment(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}
	commentID, ok := parsePathInt64(r, "commentId")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid comment id")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	comment, err := s.store.GetPRComment(r.Context(), commentID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if comment.PRID != pr.ID {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if user.ID != comment.AuthorID && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	var req struct {
		Body string `json:"body"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	updated, err := s.store.UpdatePRComment(r.Context(), commentID, req.Body)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.notifier.prMentionsAdded(r.Context(), repo, pr, user, comment.Body, updated.Body)
	writeJSON(w, http.StatusOK, types.PRCommentResponse{Comment: updated, MentionedUsers: s.mentionedUsers(r.Context(), updated.Body)})
}

func (s *Server) handleDeletePRComment(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}
	commentID, ok := parsePathInt64(r, "commentId")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid comment id")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	comment, err := s.store.GetPRComment(r.Context(), commentID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if comment.PRID != pr.ID {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if user.ID != comment.AuthorID && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	if err := s.store.DeletePRComment(r.Context(), commentID); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

func (s *Server) handleCreatePRReview(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	var req struct {
		State          string `json:"state"`
		Body           string `json:"body"`
		InlineComments []struct {
			Path      string `json:"path"`
			Side      string `json:"side"`
			Line      int    `json:"line"`
			StartLine *int   `json:"start_line"`
			Body      string `json:"body"`
			ReplyToID *int64 `json:"reply_to_id"`
		} `json:"inline_comments"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	// With required approvals on, only eligible reviewers may approve or
	// request changes, so the merge gate cannot be met by outsiders.
	// Comment-only reviews stay open to every reader.
	if repo.RequireApprovals {
		verdict := strings.ToLower(strings.TrimSpace(req.State))
		if verdict == "approved" || verdict == "changes_requested" {
			eligible, err := s.store.IsEligibleReviewer(r.Context(), repo.ID, pr.AuthorID, user.ID)
			if err != nil {
				writeStoreError(w, err)
				return
			}
			if !eligible {
				writeError(w, http.StatusForbidden, "you are not an eligible reviewer for this pull request")
				return
			}
		}
	}

	inlineInputs := make([]store.PRInlineCommentInput, 0, len(req.InlineComments))
	for _, ic := range req.InlineComments {
		inlineInputs = append(inlineInputs, store.PRInlineCommentInput{
			Path:      ic.Path,
			Side:      ic.Side,
			Line:      ic.Line,
			StartLine: ic.StartLine,
			CommitSHA: pr.HeadSHA,
			Body:      ic.Body,
			ReplyToID: ic.ReplyToID,
		})
	}

	review, inlineComments, err := s.store.CreatePRReview(r.Context(), pr.ID, user.ID, req.State, req.Body, pr.HeadSHA, inlineInputs)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// One email per review, however many inline comments it carries.
	// Mentions in the inline comments count as mentions in the review.
	inlineBodies := make([]string, 0, len(inlineComments))
	for _, ic := range inlineComments {
		inlineBodies = append(inlineBodies, ic.Body)
	}
	s.notifier.prEvent(r.Context(), repo, pr, user, mail.PRReviewed, review.Body, review.State, inlineBodies...)

	writeJSON(w, http.StatusCreated, types.PRReviewResponse{
		Review:         review,
		InlineComments: inlineComments,
		MentionedUsers: s.mentionedUsers(r.Context(), review.Body),
	})
}

func (s *Server) handleCreatePRInlineComment(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	var req struct {
		Path      string `json:"path"`
		Side      string `json:"side"`
		Line      int    `json:"line"`
		StartLine *int   `json:"start_line"`
		CommitSHA string `json:"commit_sha"`
		Body      string `json:"body"`
		ReplyToID *int64 `json:"reply_to_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	commitSHA := strings.TrimSpace(req.CommitSHA)
	if commitSHA == "" {
		commitSHA = pr.HeadSHA
	}

	ic, err := s.store.CreatePRInlineComment(r.Context(), pr.ID, user.ID, store.PRInlineCommentInput{
		Path:      req.Path,
		Side:      req.Side,
		Line:      req.Line,
		StartLine: req.StartLine,
		CommitSHA: commitSHA,
		Body:      req.Body,
		ReplyToID: req.ReplyToID,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}

	s.notifier.prEvent(r.Context(), repo, pr, user, mail.PRCommented, ic.Body, "")
	writeJSON(w, http.StatusCreated, types.InlineCommentResponse{InlineComment: ic})
}

func (s *Server) handleUpdatePRInlineComment(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}
	commentID, ok := parsePathInt64(r, "commentId")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid comment id")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	ic, err := s.store.GetPRInlineComment(r.Context(), commentID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if ic.PRID != pr.ID {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	var req struct {
		Body     *string `json:"body"`
		Resolved *bool   `json:"resolved"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.Body != nil && user.ID != ic.AuthorID && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if req.Resolved != nil && user.ID != ic.AuthorID && user.ID != pr.AuthorID && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	updated, err := s.store.UpdatePRInlineComment(r.Context(), commentID, req.Body, req.Resolved)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if req.Body != nil {
		s.notifier.prMentionsAdded(r.Context(), repo, pr, user, ic.Body, updated.Body)
	}
	writeJSON(w, http.StatusOK, types.InlineCommentResponse{InlineComment: updated})
}

func (s *Server) handleDeletePRInlineComment(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}
	commentID, ok := parsePathInt64(r, "commentId")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid comment id")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	ic, err := s.store.GetPRInlineComment(r.Context(), commentID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if ic.PRID != pr.ID {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if user.ID != ic.AuthorID && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	if err := s.store.DeletePRInlineComment(r.Context(), commentID); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

func (s *Server) handleMergePull(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, true, false)
	if !ok {
		return
	}
	user := currentUser(r)

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	ctx := r.Context()
	pr, _, _, _, err := s.store.GetPullRequest(ctx, repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if pr.State != "open" {
		writeError(w, http.StatusConflict, "pull request is not open")
		return
	}

	var req struct {
		Strategy      string `json:"strategy"`
		CommitTitle   string `json:"commit_title"`
		CommitMessage string `json:"commit_message"`
		DeleteBranch  bool   `json:"delete_branch"`
		// BypassApprovals lets the repo owner merge without enough approvals.
		// It is ignored when the approvals are already met.
		BypassApprovals bool `json:"bypass_approvals"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	strategy := strings.TrimSpace(strings.ToLower(req.Strategy))
	if strategy == "" {
		strategy = "merge"
	}
	if strategy != "merge" && strategy != "squash" && strategy != "rebase" {
		writeError(w, http.StatusBadRequest, "strategy must be 'merge', 'squash', or 'rebase'")
		return
	}

	// Protected branch gate for the base branch. It runs before any Git
	// work. Rules the merger bypasses are not loaded.
	rules, err := s.store.PushRulesForUser(ctx, repo.ID, user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if err := protect.CheckMerge(rules, pr.BaseBranch, strategy); err != nil {
		var v *protect.Violation
		if errors.As(err, &v) {
			writeError(w, http.StatusForbidden, v.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	// Refuse before any sync or fetch when the author can no longer read the
	// head repo, so merging cannot copy commits the author may not share.
	if !s.transport.prHeadAccessible(ctx, pr) {
		writeError(w, http.StatusConflict, "the pull request author can no longer read the head repository or the base repository")
		return
	}

	// Best-effort sync of refs/pull/<n>/head to capture the latest commits on
	// the head branch. headSHA is the exact commit this merge uses. The
	// approval gate and PrepareMerge both use it, so a push that lands after
	// this point cannot get into the merge without review.
	prRef := fmt.Sprintf("refs/pull/%d/head", pr.Number)
	headSHA := ""
	if syncedSHA, sErr := s.git.SyncPRHead(ctx, repo.ID, pr.HeadRepoID, pr.Number, pr.HeadBranch); sErr == nil && syncedSHA != "" {
		headSHA = syncedSHA
		baseSHA := pr.BaseSHA
		if resolved, bErr := s.git.ResolveRef(ctx, repo.ID, "refs/heads/"+pr.BaseBranch); bErr == nil && resolved != "" {
			baseSHA = resolved
		}
		_ = s.store.UpdatePRSHAs(ctx, pr.ID, baseSHA, syncedSHA)
		pr.BaseSHA = baseSHA
		pr.HeadSHA = syncedSHA
	} else if resolved, rErr := s.git.ResolveRef(ctx, repo.ID, prRef); rErr == nil && resolved != "" {
		headSHA = resolved
	} else {
		headSHA = pr.HeadSHA
	}

	// Fast-fail approval check for headSHA before running PrepareMerge, so
	// blocked merges avoid Git work. Only the repo owner may bypass required
	// approvals; site admins get no special treatment.
	// MarkPullRequestMergedThen re-checks approvals inside the merge
	// transaction and decides whether a bypass occurred.
	approval, err := s.store.PRApprovalStatusAt(ctx, repo.ID, pr.ID, headSHA)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !approval.Satisfied {
		if !req.BypassApprovals {
			writeError(w, http.StatusConflict, approval.Reason)
			return
		}
		if !repo.ViewerIsOwner {
			writeError(w, http.StatusForbidden, "only the repository owner can bypass required approvals")
			return
		}
	}

	// Only delete the head branch if the merger has write permission on the head repository.
	allowDeleteBranch := false
	if req.DeleteBranch {
		if pr.HeadRepoID == repo.ID {
			allowDeleteBranch = true
		} else if canWriteHead, err := s.store.CanWriteRepo(ctx, pr.HeadRepoID, user.ID); err == nil && canWriteHead {
			allowDeleteBranch = true
		}
	}

	title := strings.TrimSpace(req.CommitTitle)
	if title == "" {
		title = fmt.Sprintf("Merge pull request #%d: %s", pr.Number, pr.Title)
	}

	// Build the merge commit first. This moves no branch. It merges the
	// pinned headSHA. No head repo or branch is passed, so PrepareMerge
	// never falls back to fetching the head branch tip, which could hold
	// commits the approval gate did not see.
	mergeSHA, baseSHA, err := s.git.PrepareMerge(
		ctx,
		repo.ID,
		pr.BaseBranch,
		headSHA,
		strategy,
		title,
		req.CommitMessage,
		s.userDisplayOrUsername(user),
		user.Email,
		0,
		"",
	)
	if errors.Is(err, git.ErrMergeTooLarge) {
		// No branch has moved, and the pull request stays open.
		writeError(w, http.StatusUnprocessableEntity, "this pull request has too many changed files to merge here; merge it locally and push the result")
		return
	}
	if err != nil {
		writeGitError(w, err)
		return
	}

	if s.mergeHook != nil {
		s.mergeHook()
	}

	// Mark the PR merged and move the base branch together: the branch moves
	// inside the database transaction, right before the commit. A client
	// disconnect must not cancel this part halfway.
	txCtx := context.WithoutCancel(ctx)
	var moveErr error
	mergedPR, bypassReason, err := s.store.MarkPullRequestMergedThen(txCtx, pr.ID, user.ID, store.PRMergeInput{
		HeadSHA:         headSHA,
		MergeSHA:        mergeSHA,
		Strategy:        strategy,
		BypassApprovals: req.BypassApprovals,
	}, func() error {
		moveErr = s.git.UpdateBranch(txCtx, repo.ID, pr.BaseBranch, mergeSHA, baseSHA)
		return moveErr
	})
	if err != nil {
		switch {
		case moveErr != nil:
			writeGitError(w, moveErr)
		case errors.Is(err, store.ErrCommitFailed):
			// The branch moved but the PR is still open. Move it back.
			undoCtx, cancel := context.WithTimeout(txCtx, 30*time.Second)
			if undoErr := s.git.UpdateBranch(undoCtx, repo.ID, pr.BaseBranch, baseSHA, mergeSHA); undoErr != nil {
				log.Printf("merge: %s/%s#%d: database commit failed and branch %q could not be moved back from %s to %s: %v",
					repo.Owner.Username, repo.Name, pr.Number, pr.BaseBranch, mergeSHA, baseSHA, undoErr)
			}
			cancel()
			writeStoreError(w, err)
		default:
			writeStoreError(w, err)
		}
		return
	}
	if bypassReason != "" {
		log.Printf("merge: %s/%s#%d merged by %s without required approvals (%s)",
			repo.Owner.Username, repo.Name, pr.Number, user.Username, bypassReason)
	}

	// Delete the head branch only after the merge is recorded. Best effort.
	// A branch protected for the merger in the head repo is kept.
	if allowDeleteBranch && s.headBranchDeletable(txCtx, pr.HeadRepoID, pr.HeadBranch, user.ID) {
		s.git.DeleteHeadBranch(txCtx, repo.ID, pr.BaseBranch, pr.HeadRepoID, pr.HeadBranch)
	}

	_ = s.store.TouchRepoUpdatedAt(ctx, repo.ID)
	s.notifier.prEvent(ctx, repo, mergedPR, user, mail.PRMerged, "", "")
	s.transport.OnPush(ctx, repo.ID, user.ID)

	writeJSON(w, http.StatusOK, types.PullResponse{Pull: mergedPR})
}

func (s *Server) handleSetPRLabels(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if user.ID != pr.AuthorID && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	var req struct {
		LabelIDs []int64 `json:"label_ids"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	labels, err := s.store.SetPRLabels(r.Context(), repo.ID, pr.ID, req.LabelIDs)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.LabelsResponse{Labels: labels})
}

// handleSetPRAssignees replaces a PR's assignees. Only users with write access
// may call it. The store checks that each new assignee is eligible.
func (s *Server) handleSetPRAssignees(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, true, false)
	if !ok {
		return
	}
	actor, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		UserIDs []int64 `json:"user_ids"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	assignees, added, err := s.store.SetPRAssignees(r.Context(), pr.ID, req.UserIDs)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// Only users newly assigned here get an email.
	s.notifier.prAssigned(repo, pr, actor, added)
	writeJSON(w, http.StatusOK, types.AssigneesResponse{Assignees: assignees})
}

// handleSetPRReviewers replaces a PR's requested reviewers. Only users with
// write access may call it, so a PR author without write access cannot drop a
// reviewer whose verdict counts toward the approval gate. The store checks
// that each new reviewer is requestable.
func (s *Server) handleSetPRReviewers(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, true, false)
	if !ok {
		return
	}
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid pull request number")
		return
	}

	pr, _, _, _, err := s.store.GetPullRequest(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		UserIDs []int64 `json:"user_ids"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	reviewers, added, err := s.store.SetPRReviewers(r.Context(), repo.ID, pr.ID, req.UserIDs, user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// Only users newly requested here get an email. Reviewers who stay on the
	// list, and reviewers the store adds on its own, are not emailed again.
	s.notifier.reviewRequested(repo, pr, user, added)

	writeJSON(w, http.StatusOK, types.ReviewersResponse{Reviewers: reviewers})
}

// headBranchDeletable reports whether userID may delete headBranch of the
// head repo under its protected branch rules. A failure to load the rules
// counts as "no", so the best effort deletion is skipped.
func (s *Server) headBranchDeletable(ctx context.Context, headRepoID int64, headBranch string, userID int64) bool {
	rules, err := s.store.PushRulesForUser(ctx, headRepoID, userID)
	if err != nil {
		log.Printf("merge: load push rules for head repo %d: %v", headRepoID, err)
		return false
	}
	const oldID = "1111111111111111111111111111111111111111"
	zero := strings.Repeat("0", len(oldID))
	err = protect.Check(ctx, rules, protect.RefUpdate{Ref: "refs/heads/" + headBranch, Old: oldID, New: zero}, noHistory{})
	if err != nil {
		log.Printf("merge: keeping head branch %q of repo %d: %v", headBranch, headRepoID, err)
		return false
	}
	return true
}

// noHistory is a protect.History for checks that never need commit
// history, such as a deletion. Every call fails, so a check that did need
// history would fail closed.
type noHistory struct{}

func (noHistory) IsAncestor(context.Context, string, string) (bool, error) {
	return false, errors.New("history is not available for this check")
}

func (noHistory) HasMergeCommits(context.Context, string, string) (bool, error) {
	return false, errors.New("history is not available for this check")
}
