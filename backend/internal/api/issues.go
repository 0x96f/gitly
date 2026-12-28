package api

import (
	"net/http"

	"gitly/internal/api/types"
	"gitly/internal/mail"
	"gitly/internal/store"
)

// Labels

func (s *Server) handleListLabels(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	labels, err := s.store.ListLabels(r.Context(), repo.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.LabelsResponse{Labels: labels})
}

func (s *Server) handleCreateLabel(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, true, false)
	if !ok {
		return
	}

	var req struct {
		Name        string `json:"name"`
		Color       string `json:"color"`
		Description string `json:"description"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	label, err := s.store.CreateLabel(r.Context(), repo.ID, req.Name, req.Color, req.Description)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, types.LabelResponse{Label: label})
}

func (s *Server) handleUpdateLabel(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, true, false)
	if !ok {
		return
	}

	labelID, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid label id")
		return
	}

	var req struct {
		Name        *string `json:"name"`
		Color       *string `json:"color"`
		Description *string `json:"description"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	label, err := s.store.UpdateLabel(r.Context(), repo.ID, labelID, req.Name, req.Color, req.Description)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.LabelResponse{Label: label})
}

func (s *Server) handleDeleteLabel(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, true, false)
	if !ok {
		return
	}

	labelID, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid label id")
		return
	}

	if err := s.store.DeleteLabel(r.Context(), repo.ID, labelID); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

// Issues

func (s *Server) handleListIssues(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	filter := store.IssueFilterFromQuery(r.URL.Query().Get("q"))
	page := parseQueryInt(r, "page", 1)
	perPage := parseQueryInt(r, "per_page", 30)

	issues, openCount, closedCount, total, err := s.store.ListIssues(r.Context(), repo.ID, filter, page, perPage)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, types.IssuesListResponse{
		Issues: issues,
		Counts: types.IssueCounts{Open: openCount, Closed: closedCount},
		Total:  total,
	})
}

func (s *Server) handleCreateIssue(w http.ResponseWriter, r *http.Request) {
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
		LabelIDs    []int64 `json:"label_ids"`
		AssigneeIDs []int64 `json:"assignee_ids"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	if len(req.AssigneeIDs) > 0 && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, errAssigneesNeedWrite)
		return
	}

	issue, err := s.store.CreateIssue(r.Context(), repo.ID, user.ID, req.Title, req.Body, req.LabelIDs, req.AssigneeIDs)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.notifier.issueEvent(r.Context(), repo, issue, user, mail.IssueOpened, issue.Body)
	writeJSON(w, http.StatusCreated, types.IssueCreatedResponse{Issue: issue})
}

func (s *Server) handleGetIssue(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	number, ok := parsePathInt(r, "number")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid issue number")
		return
	}

	issue, comments, err := s.store.GetIssue(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	bodies := []string{issue.Body}
	for _, c := range comments {
		bodies = append(bodies, c.Body)
	}
	writeJSON(w, http.StatusOK, types.IssueDetailResponse{
		Issue:          issue,
		Comments:       comments,
		MentionedUsers: s.mentionedUsers(r.Context(), bodies...),
	})
}

func (s *Server) handleUpdateIssue(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, http.StatusBadRequest, "invalid issue number")
		return
	}

	issue, _, err := s.store.GetIssue(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if user.ID != issue.AuthorID && !repo.ViewerCanWrite {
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

	updated, err := s.store.UpdateIssue(r.Context(), repo.ID, number, req.Title, req.Body, req.State, user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// Only state changes send email: closing, or reopening. Title and body
	// edits do not, except that a body edit emails users it newly mentions.
	if updated.State != issue.State {
		kind := mail.IssueReopened
		if updated.State == "closed" {
			kind = mail.IssueClosed
		}
		s.notifier.issueEvent(r.Context(), repo, updated, user, kind, "")
	}
	if req.Body != nil {
		s.notifier.issueMentionsAdded(r.Context(), repo, updated, user, issue.Body, updated.Body)
	}
	writeJSON(w, http.StatusOK, types.IssueUpdatedResponse{Issue: updated, MentionedUsers: s.mentionedUsers(r.Context(), updated.Body)})
}

func (s *Server) handleCreateIssueComment(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, http.StatusBadRequest, "invalid issue number")
		return
	}

	issue, _, err := s.store.GetIssue(r.Context(), repo.ID, number)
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

	comment, err := s.store.CreateIssueComment(r.Context(), issue.ID, user.ID, req.Body)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.notifier.issueEvent(r.Context(), repo, issue, user, mail.IssueCommented, comment.Body)
	writeJSON(w, http.StatusCreated, types.IssueCommentResponse{Comment: comment, MentionedUsers: s.mentionedUsers(r.Context(), comment.Body)})
}

func (s *Server) handleUpdateIssueComment(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, http.StatusBadRequest, "invalid issue number")
		return
	}
	commentID, ok := parsePathInt64(r, "commentId")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid comment id")
		return
	}

	issue, _, err := s.store.GetIssue(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	comment, err := s.store.GetIssueComment(r.Context(), commentID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if comment.IssueID != issue.ID {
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

	updated, err := s.store.UpdateIssueComment(r.Context(), commentID, req.Body)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.notifier.issueMentionsAdded(r.Context(), repo, issue, user, comment.Body, updated.Body)
	writeJSON(w, http.StatusOK, types.IssueCommentResponse{Comment: updated, MentionedUsers: s.mentionedUsers(r.Context(), updated.Body)})
}

func (s *Server) handleDeleteIssueComment(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, http.StatusBadRequest, "invalid issue number")
		return
	}
	commentID, ok := parsePathInt64(r, "commentId")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid comment id")
		return
	}

	issue, _, err := s.store.GetIssue(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	comment, err := s.store.GetIssueComment(r.Context(), commentID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if comment.IssueID != issue.ID {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if user.ID != comment.AuthorID && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	if err := s.store.DeleteIssueComment(r.Context(), commentID); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

func (s *Server) handleSetIssueLabels(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, http.StatusBadRequest, "invalid issue number")
		return
	}

	issue, _, err := s.store.GetIssue(r.Context(), repo.ID, number)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if user.ID != issue.AuthorID && !repo.ViewerCanWrite {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	var req struct {
		LabelIDs []int64 `json:"label_ids"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	labels, err := s.store.SetIssueLabels(r.Context(), repo.ID, issue.ID, req.LabelIDs)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.LabelsResponse{Labels: labels})
}

// errAssigneesNeedWrite is the 403 message when a reader without write
// access sends assignees while creating an issue or pull request.
const errAssigneesNeedWrite = "only users with write access can set assignees"

// handleSetIssueAssignees replaces an issue's assignees. Only users with write
// access may call it. The store checks that each new assignee is eligible.
func (s *Server) handleSetIssueAssignees(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, http.StatusBadRequest, "invalid issue number")
		return
	}

	issue, _, err := s.store.GetIssue(r.Context(), repo.ID, number)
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

	assignees, added, err := s.store.SetIssueAssignees(r.Context(), issue.ID, req.UserIDs)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// Only users newly assigned here get an email.
	s.notifier.issueAssigned(repo, issue, actor, added)
	writeJSON(w, http.StatusOK, types.AssigneesResponse{Assignees: assignees})
}
