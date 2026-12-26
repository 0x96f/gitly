package api_test

import (
	"fmt"
	"net/http"
	"testing"
)

const (
	assigneeRuleMsg = "user cannot be assigned: assignees must be active users who are the repository owner, a collaborator, the author, or a commenter"
	assigneeCapMsg  = "at most 10 assignees are allowed"
	reviewerRuleMsg = "user cannot be requested as a reviewer: reviewers must be active users who are the repository owner or a write collaborator, and not the pull request author"
	writeNeededMsg  = "repository write permission required"
)

// idsOf maps fixture usernames to user IDs.
func (f *approvalFixture) idsOf(names ...string) []int64 {
	ids := []int64{}
	for _, n := range names {
		ids = append(ids, f.ids[n])
	}
	return ids
}

// Uses the public approval fixture: olivia owns olivia/proj, wanda and wes
// write, rita and alice read, eve has no role but can read the public repo,
// and boss is a site admin with no role.
func TestAssigneeRulesOnIssues(t *testing.T) {
	f := newApprovalFixture(t, false, 0)
	issues := "/api/v1/repos/olivia/proj/issues"

	// A reader who is not a collaborator cannot assign anyone, and no issue
	// is created.
	resp, data := f.clients["eve"].do(http.MethodPost, issues, map[string]any{"title": "Spam", "assignee_ids": f.idsOf("boss")}, nil)
	expectStatus(t, "reader creates issue with assignee", resp, data, http.StatusForbidden, "only users with write access can set assignees")
	resp, data = f.clients["olivia"].do(http.MethodGet, issues+"?q=", nil, nil)
	expectStatus(t, "list issues", resp, data, http.StatusOK, "")
	if total := decodeMap(t, data)["total"]; total != float64(0) {
		t.Fatalf("refused create left an issue behind: %s", data)
	}

	// Without assignees the reader may still open the issue.
	resp, data = f.clients["eve"].do(http.MethodPost, issues, map[string]any{"title": "Bug"}, nil)
	expectStatus(t, "reader creates plain issue", resp, data, http.StatusCreated, "")
	number := int(decodeMap(t, data)["issue"].(map[string]any)["number"].(float64))
	path := fmt.Sprintf("%s/%d/assignees", issues, number)

	// The issue author cannot set assignees without write access.
	resp, data = f.clients["eve"].do(http.MethodPut, path, map[string]any{"user_ids": f.idsOf("eve")}, nil)
	expectStatus(t, "reader author sets assignees", resp, data, http.StatusForbidden, writeNeededMsg)
	resp, data = f.clients["alice"].do(http.MethodPut, path, map[string]any{"user_ids": []int64{}}, nil)
	expectStatus(t, "read collaborator clears assignees", resp, data, http.StatusForbidden, writeNeededMsg)

	// Writers may assign only eligible users.
	resp, data = f.clients["wanda"].do(http.MethodPut, path, map[string]any{"user_ids": f.idsOf("boss")}, nil)
	expectStatus(t, "non-participant", resp, data, http.StatusBadRequest, assigneeRuleMsg)
	resp, data = f.clients["boss"].do(http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", f.ids["wes"]), map[string]any{"is_active": false}, nil)
	expectStatus(t, "disable wes", resp, data, http.StatusOK, "")
	resp, data = f.clients["wanda"].do(http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wes")}, nil)
	expectStatus(t, "inactive collaborator", resp, data, http.StatusBadRequest, assigneeRuleMsg)

	resp, data = f.clients["boss"].do(http.MethodPost, fmt.Sprintf("%s/%d/comments", issues, number), map[string]any{"body": "me too"}, nil)
	expectStatus(t, "boss comments", resp, data, http.StatusCreated, "")
	resp, data = f.clients["wanda"].do(http.MethodPut, path, map[string]any{"user_ids": f.idsOf("boss", "eve", "rita", "olivia")}, nil)
	expectStatus(t, "commenter, author, collaborator, owner", resp, data, http.StatusOK, "")
	if got := decodeMap(t, data)["assignees"].([]any); len(got) != 4 {
		t.Fatalf("assignees = %s", data)
	}

	// More than 10 assignees is refused.
	many := []int64{}
	for i := int64(1); i <= 11; i++ {
		many = append(many, 1000+i)
	}
	resp, data = f.clients["wanda"].do(http.MethodPut, path, map[string]any{"user_ids": many}, nil)
	expectStatus(t, "11 assignees", resp, data, http.StatusBadRequest, assigneeCapMsg)

	// A writer may create an issue with eligible assignees but not others.
	resp, data = f.clients["wanda"].do(http.MethodPost, issues, map[string]any{"title": "T", "assignee_ids": f.idsOf("eve")}, nil)
	expectStatus(t, "writer creates with outsider", resp, data, http.StatusBadRequest, assigneeRuleMsg)
	resp, data = f.clients["wanda"].do(http.MethodPost, issues, map[string]any{"title": "T", "assignee_ids": f.idsOf("wanda", "rita")}, nil)
	expectStatus(t, "writer creates with collaborators", resp, data, http.StatusCreated, "")
}

func TestAssigneeRulesOnPulls(t *testing.T) {
	f := newApprovalFixture(t, false, 2)
	pulls := "/api/v1/repos/olivia/proj/pulls"

	resp, data := f.clients["eve"].do(http.MethodPost, pulls, map[string]any{
		"title": "T", "base_branch": "main", "head_branch": "feat1", "assignee_ids": f.idsOf("wanda"),
	}, nil)
	expectStatus(t, "reader opens PR with assignee", resp, data, http.StatusForbidden, "only users with write access can set assignees")

	pr := f.openPR(t, "alice", "feat1", "Work")
	path := fmt.Sprintf("%s/%d/assignees", pulls, pr)
	resp, data = f.clients["alice"].do(http.MethodPut, path, map[string]any{"user_ids": f.idsOf("alice")}, nil)
	expectStatus(t, "reader author sets assignees", resp, data, http.StatusForbidden, writeNeededMsg)
	resp, data = f.clients["olivia"].do(http.MethodPut, path, map[string]any{"user_ids": f.idsOf("eve")}, nil)
	expectStatus(t, "non-participant", resp, data, http.StatusBadRequest, assigneeRuleMsg)
	resp, data = f.clients["olivia"].do(http.MethodPut, path, map[string]any{"user_ids": f.idsOf("alice", "wes")}, nil)
	expectStatus(t, "author and collaborator", resp, data, http.StatusOK, "")

	resp, data = f.clients["wanda"].do(http.MethodPost, pulls, map[string]any{
		"title": "T2", "base_branch": "main", "head_branch": "feat2", "assignee_ids": f.idsOf("wanda", "olivia"),
	}, nil)
	expectStatus(t, "writer opens PR with assignees", resp, data, http.StatusCreated, "")
}

func TestReviewerRequestRules(t *testing.T) {
	f := newApprovalFixture(t, false, 1)
	pr := f.openPR(t, "alice", "feat1", "Work")

	// The PR author without write access can no longer request reviewers.
	resp, data := f.setReviewers(t, "alice", pr, "wanda")
	expectStatus(t, "reader author requests", resp, data, http.StatusForbidden, writeNeededMsg)
	resp, data = f.setReviewers(t, "eve", pr, "wanda")
	expectStatus(t, "reader requests", resp, data, http.StatusForbidden, writeNeededMsg)

	// Writers may request only the owner or write collaborators, never the author.
	resp, data = f.setReviewers(t, "olivia", pr, "alice")
	expectStatus(t, "request author", resp, data, http.StatusBadRequest, reviewerRuleMsg)
	resp, data = f.setReviewers(t, "olivia", pr, "eve")
	expectStatus(t, "request non-collaborator", resp, data, http.StatusBadRequest, reviewerRuleMsg)
	resp, data = f.setReviewers(t, "olivia", pr, "wanda")
	expectStatus(t, "request collaborator", resp, data, http.StatusOK, "")

	// Leaving a review stays open to readers.
	resp, data = f.review(t, "eve", pr, "commented")
	expectStatus(t, "reader reviews", resp, data, http.StatusCreated, "")
	resp, data = f.review(t, "rita", pr, "approved")
	expectStatus(t, "read collaborator approves", resp, data, http.StatusCreated, "")
}
