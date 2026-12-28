package types

import "gitly/internal/store"

// LabelsResponse lists labels. It is also the reply when an issue's or pull request's labels are replaced.
type LabelsResponse struct {
	Labels []store.Label `json:"labels"`
}

// LabelResponse wraps a single label.
type LabelResponse struct {
	Label *store.Label `json:"label"`
}

// AssigneesResponse lists the assignees of an issue or pull request.
type AssigneesResponse struct {
	Assignees []store.User `json:"assignees"`
}

// IssueCounts holds the open and closed issue totals under the non-state filters.
type IssueCounts struct {
	Open   int `json:"open"`
	Closed int `json:"closed"`
}

// IssuesListResponse is one page of issues with the state counts.
type IssuesListResponse struct {
	Issues []store.Issue `json:"issues"`
	Counts IssueCounts   `json:"counts"`
	Total  int           `json:"total"`
}

// IssueCreatedResponse wraps a newly created issue.
type IssueCreatedResponse struct {
	Issue *store.Issue `json:"issue"`
}

// IssueDetailResponse is an issue with its comments and the users mentioned in them.
type IssueDetailResponse struct {
	Issue          *store.Issue         `json:"issue"`
	Comments       []store.IssueComment `json:"comments"`
	MentionedUsers []string             `json:"mentioned_users"`
}

// IssueUpdatedResponse is an updated issue with the users mentioned in its body.
type IssueUpdatedResponse struct {
	Issue          *store.Issue `json:"issue"`
	MentionedUsers []string     `json:"mentioned_users"`
}

// IssueCommentResponse is an issue comment with the users mentioned in it.
type IssueCommentResponse struct {
	Comment        *store.IssueComment `json:"comment"`
	MentionedUsers []string            `json:"mentioned_users"`
}
